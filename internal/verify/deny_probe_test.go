package verify

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/whoisaliaga/vmforge/internal/spec"
)

type denyProbeFake struct {
	prober           *VMProber
	commands         []string
	startedCommands  []string
	busy             map[int]bool
	bindErrors       map[int]string
	alwaysPending    bool
	chosenPort       int
	cleanupCommands  []string
	unexpectedResult bool
}

func newDenyProbeFake(t *testing.T) *denyProbeFake {
	t.Helper()
	fake := &denyProbeFake{
		busy:       map[int]bool{},
		bindErrors: map[int]string{},
	}
	forwards := make(map[int]int, len(DefaultDenyProbePorts))
	for i, port := range DefaultDenyProbePorts {
		forwards[port] = 41000 + i
	}
	fake.prober = &VMProber{
		hostForwards: forwards,
		sshHost:      "127.0.0.1",
		runFn: func(_ context.Context, command string) (string, error) {
			fake.commands = append(fake.commands, command)
			switch {
			case command == "ss -tan":
				var b strings.Builder
				b.WriteString("State Recv-Q Send-Q Local Address:Port Peer Address:Port Process\n")
				for _, port := range DefaultDenyProbePorts {
					if fake.busy[port] {
						fmt.Fprintf(&b, "ESTAB 0 0 10.0.2.15:%d 192.0.2.1:443 0.0.0.0:*\n", port)
					}
				}
				return b.String(), nil
			case strings.Contains(command, "nohup python3 -c"):
				fake.startedCommands = append(fake.startedCommands, command)
				return "", nil
			case strings.Contains(command, "printf started"):
				for _, port := range DefaultDenyProbePorts {
					if !strings.Contains(command, fmt.Sprintf("vmforge-default-deny-%d.pid", port)) {
						continue
					}
					if bindErr, ok := fake.bindErrors[port]; ok {
						return "failed\n" + bindErr, nil
					}
					if fake.alwaysPending {
						return "pending", nil
					}
					fake.chosenPort = port
					return "started", nil
				}
				fake.unexpectedResult = true
				return "pending", nil
			case strings.Contains(command, "rm -f") && strings.Contains(command, "vmforge-default-deny-"):
				fake.cleanupCommands = append(fake.cleanupCommands, command)
				return "", nil
			default:
				return "", fmt.Errorf("unexpected guest command: %s", command)
			}
		},
	}
	return fake
}

func TestStartDefaultDenyListenerUsesNextCandidateWhenFirstIsBusy(t *testing.T) {
	fake := newDenyProbeFake(t)
	first := DefaultDenyProbePorts[0]
	second := DefaultDenyProbePorts[1]
	fake.busy[first] = true

	port, cleanup, err := fake.prober.startDefaultDenyListener(context.Background(), nil)
	if err != nil {
		t.Fatalf("startDefaultDenyListener() error = %v", err)
	}
	if port != second {
		t.Fatalf("selected port = %d, want second candidate %d", port, second)
	}
	if fake.chosenPort != second {
		t.Fatalf("fake started port = %d, want %d", fake.chosenPort, second)
	}
	for _, command := range fake.startedCommands {
		if strings.Contains(command, fmt.Sprintf("%d", first)) {
			t.Errorf("listener start command used busy first candidate %d: %s", first, command)
		}
	}
	if err := cleanup(); err != nil {
		t.Fatalf("cleanup() error = %v", err)
	}
	if len(fake.cleanupCommands) == 0 {
		t.Error("cleanup did not issue a guest cleanup command")
	}
}

func TestStartDefaultDenyListenerRetriesAfterBindFailure(t *testing.T) {
	fake := newDenyProbeFake(t)
	first := DefaultDenyProbePorts[0]
	second := DefaultDenyProbePorts[1]
	fake.bindErrors[first] = "[Errno 98] Address already in use"

	port, cleanup, err := fake.prober.startDefaultDenyListener(context.Background(), nil)
	if err != nil {
		t.Fatalf("startDefaultDenyListener() error = %v", err)
	}
	defer func() {
		if err := cleanup(); err != nil {
			t.Fatalf("cleanup() error = %v", err)
		}
	}()
	if port != second {
		t.Fatalf("selected port = %d, want second candidate %d after bind failure", port, second)
	}
	if len(fake.cleanupCommands) == 0 {
		t.Error("failed bind candidate was not cleaned up")
	}
}

func TestStartDefaultDenyListenerAllBusyReportsClearError(t *testing.T) {
	t.Run("sockets busy", func(t *testing.T) {
		fake := newDenyProbeFake(t)
		for _, port := range DefaultDenyProbePorts {
			fake.busy[port] = true
		}
		_, _, err := fake.prober.startDefaultDenyListener(context.Background(), nil)
		if err == nil {
			t.Fatal("startDefaultDenyListener() error = nil, want clear all-busy error")
		}
		message := err.Error()
		if !strings.Contains(message, "no usable guest TCP port") {
			t.Errorf("error = %q, want no usable guest TCP port", message)
		}
		if !strings.Contains(message, "busy") {
			t.Errorf("error = %q, want busy reason", message)
		}
		if len(fake.startedCommands) != 0 {
			t.Errorf("started %d listeners while all candidates were busy", len(fake.startedCommands))
		}
	})

	t.Run("all binds fail", func(t *testing.T) {
		fake := newDenyProbeFake(t)
		for _, port := range DefaultDenyProbePorts {
			fake.bindErrors[port] = "[Errno 98] Address already in use"
		}
		_, _, err := fake.prober.startDefaultDenyListener(context.Background(), nil)
		if err == nil {
			t.Fatal("startDefaultDenyListener() error = nil, want clear bind failure error")
		}
		message := err.Error()
		if !strings.Contains(message, "no usable guest TCP port") || !strings.Contains(message, "bind failed") {
			t.Errorf("error = %q, want explicit bind failure reason", message)
		}
		if !strings.Contains(message, "Address already in use") {
			t.Errorf("error = %q, want preserved bind error detail", message)
		}
		if strings.Contains(message, "timeout") {
			t.Errorf("bind failure was reported as a timeout: %q", message)
		}
	})
}

func TestStartDefaultDenyListenerTimeoutIsNotBindFailure(t *testing.T) {
	fake := newDenyProbeFake(t)
	fake.alwaysPending = true
	ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
	defer cancel()

	_, _, err := fake.prober.startDefaultDenyListener(ctx, nil)
	if err == nil {
		t.Fatal("startDefaultDenyListener() error = nil, want timeout error")
	}
	message := err.Error()
	if !strings.Contains(message, "timeout") || !strings.Contains(message, "did not start") {
		t.Errorf("error = %q, want explicit timeout explanation", message)
	}
	if strings.Contains(message, "bind failed") {
		t.Errorf("timeout was reported as a bind failure: %q", message)
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("error = %v, want context.DeadlineExceeded wrapped", err)
	}
}

func TestDefaultDenyCandidatePortsAreNonEphemeralAndUndeclared(t *testing.T) {
	if len(DefaultDenyProbePorts) < 2 {
		t.Fatalf("DefaultDenyProbePorts = %v, want at least two candidates", DefaultDenyProbePorts)
	}
	for _, port := range DefaultDenyProbePorts {
		if port < 1024 || port >= 32768 {
			t.Errorf("candidate port %d is inside the registered range or Linux ephemeral range 32768-60999", port)
		}
	}
	declared := []spec.FirewallRule{{Port: DefaultDenyProbePorts[0], Proto: "tcp"}}
	fake := newDenyProbeFake(t)
	port, cleanup, err := fake.prober.startDefaultDenyListener(context.Background(), declared)
	if err != nil {
		t.Fatalf("startDefaultDenyListener() error = %v", err)
	}
	defer func() { _ = cleanup() }()
	if port == DefaultDenyProbePorts[0] {
		t.Fatalf("declared candidate %d was selected for the probe", port)
	}
}
