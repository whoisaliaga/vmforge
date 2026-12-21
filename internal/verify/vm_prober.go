package verify

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/whoisaliaga/vmforge/internal/runner"
	"github.com/whoisaliaga/vmforge/internal/spec"
	"golang.org/x/crypto/ssh"
)

const (
	probeDialTimeout    = 5 * time.Second
	probeStartTimeout   = 5 * time.Second
	probeCleanupTimeout = 5 * time.Second
	defaultDenyBanner   = "vmforge-default-deny"
)

// DefaultDenyProbePorts is the ordered list of guest TCP ports the
// default-deny firewall probe tries. Every candidate is above the registered
// port range and below the Linux ephemeral range (32768-60999 measured on the
// supported Ubuntu image), so an outgoing guest connection cannot hold the
// probe port as its local port. The port is also checked against guest
// listening and established sockets before use, and a bind failure retries the
// next candidate.
var DefaultDenyProbePorts = []int{32767, 32766, 32765, 32764}

// VMProber observes a running runner.VM through SSH and QEMU host forwards.
// HostForwards maps guest ports to ports on the SSH address's host. It must
// include every declared port and the candidate guest ports for default-deny.
type VMProber struct {
	vm           *runner.VM
	signer       ssh.Signer
	sshAddress   string
	sshHost      string
	hostForwards map[int]int
	runFn        func(context.Context, string) (string, error)
}

// NewVMProber constructs a concrete prober using the ephemeral build private key.
func NewVMProber(vm *runner.VM, buildKeyPath, sshAddress string, hostForwards map[int]int) (*VMProber, error) {
	if vm == nil {
		return nil, fmt.Errorf("runner VM is required")
	}
	if sshAddress == "" {
		sshAddress = net.JoinHostPort("127.0.0.1", strconv.Itoa(vm.SSHPort()))
	}
	sshHost, _, err := net.SplitHostPort(sshAddress)
	if err != nil {
		return nil, fmt.Errorf("parse SSH address %q: %w", sshAddress, err)
	}
	if sshHost == "" {
		sshHost = "127.0.0.1"
	}
	privateKey, err := os.ReadFile(buildKeyPath)
	if err != nil {
		return nil, fmt.Errorf("read build SSH private key: %w", err)
	}
	signer, err := ssh.ParsePrivateKey(privateKey)
	if err != nil {
		return nil, fmt.Errorf("parse build SSH private key: %w", err)
	}
	forwards := make(map[int]int, len(hostForwards))
	for guestPort, hostPort := range hostForwards {
		forwards[guestPort] = hostPort
	}
	return &VMProber{
		vm: vm, signer: signer, sshAddress: sshAddress, sshHost: sshHost, hostForwards: forwards,
	}, nil
}

// Run executes an in-guest observation command through the runner's SSH client.
func (p *VMProber) Run(ctx context.Context, command string) (string, error) {
	if p.runFn != nil {
		return p.runFn(ctx, command)
	}
	return p.vm.Run(ctx, command)
}

// PasswordAuthAccepted attempts password authentication as user.
func (p *VMProber) PasswordAuthAccepted(ctx context.Context, user string) (bool, error) {
	return p.dialSSH(ctx, user, []ssh.AuthMethod{ssh.Password("vmforge-invalid-probe-password")})
}

// RootLoginAccepted attempts to authenticate as root with the build key.
func (p *VMProber) RootLoginAccepted(ctx context.Context) (bool, error) {
	return p.dialSSH(ctx, "root", []ssh.AuthMethod{ssh.PublicKeys(p.signer)})
}

// KeyLoginAccepted attempts to authenticate as user with the build key.
func (p *VMProber) KeyLoginAccepted(ctx context.Context, user string) (bool, error) {
	return p.dialSSH(ctx, user, []ssh.AuthMethod{ssh.PublicKeys(p.signer)})
}

func (p *VMProber) dialSSH(ctx context.Context, user string, auth []ssh.AuthMethod) (bool, error) {
	config := &ssh.ClientConfig{
		User:            user,
		Auth:            auth,
		HostKeyCallback: ssh.InsecureIgnoreHostKey(), // Local, ephemeral build VM.
		Timeout:         probeDialTimeout,
	}
	dialCtx, cancel := context.WithTimeout(ctx, probeDialTimeout)
	defer cancel()
	netConn, err := (&net.Dialer{}).DialContext(dialCtx, "tcp", p.sshAddress)
	if err != nil {
		return false, fmt.Errorf("dial SSH probe at %s: %w", p.sshAddress, err)
	}
	closeOnCancel := context.AfterFunc(dialCtx, func() { _ = netConn.Close() })
	sshConn, channels, requests, err := ssh.NewClientConn(netConn, p.sshAddress, config)
	if err != nil {
		closeOnCancel()
		_ = netConn.Close()
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		if isSSHAuthenticationFailure(err) {
			return false, nil
		}
		return false, fmt.Errorf("SSH login probe as %s: %w", user, err)
	}
	client := ssh.NewClient(sshConn, channels, requests)
	if !closeOnCancel() {
		_ = client.Close()
		return false, fmt.Errorf("SSH login probe as %s: %w", user, dialCtx.Err())
	}
	if err := client.Close(); err != nil {
		return false, fmt.Errorf("close SSH login probe as %s: %w", user, err)
	}
	return true, nil
}

func isSSHAuthenticationFailure(err error) bool {
	message := err.Error()
	return strings.Contains(message, "unable to authenticate") ||
		strings.Contains(message, "no supported methods remain")
}

// Reachable tests a host-forwarded guest port. A dial failure is an ordinary
// unreachable observation; cancellation and missing forward configuration are errors.
func (p *VMProber) Reachable(ctx context.Context, proto string, port int) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	hostPort, ok := p.hostForwards[port]
	if !ok {
		return false, fmt.Errorf("no host forward for guest port %d", port)
	}
	address := net.JoinHostPort(p.sshHost, strconv.Itoa(hostPort))
	dialCtx, cancel := context.WithTimeout(ctx, probeDialTimeout)
	defer cancel()
	conn, err := (&net.Dialer{}).DialContext(dialCtx, proto, address)
	if err != nil {
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		return false, nil
	}
	if err := conn.Close(); err != nil {
		return false, fmt.Errorf("close reachability probe for %s: %w", portID(proto, port), err)
	}
	return true, nil
}

func probeTCPBanner(ctx context.Context, address, expected string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	dialCtx, cancel := context.WithTimeout(ctx, probeDialTimeout)
	defer cancel()
	conn, err := (&net.Dialer{}).DialContext(dialCtx, "tcp", address)
	if err != nil {
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		return false, nil
	}
	defer conn.Close()
	closeOnCancel := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer closeOnCancel()
	if err := conn.SetReadDeadline(time.Now().Add(probeDialTimeout)); err != nil {
		return false, fmt.Errorf("set banner probe deadline: %w", err)
	}

	banner := make([]byte, len(expected))
	if _, err := io.ReadFull(conn, banner); err != nil {
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		return false, nil
	}
	return string(banner) == expected, nil
}

// DefaultDenyReachable starts a temporary non-loopback TCP listener on an
// undeclared non-ephemeral forwarded port, probes it from the host, and cleans it up.
func (p *VMProber) DefaultDenyReachable(ctx context.Context, declared []spec.FirewallRule) (reachable bool, returnErr error) {
	port, cleanup, err := p.startDefaultDenyListener(ctx, declared)
	if err != nil {
		return false, err
	}
	defer func() {
		if err := cleanup(); err != nil {
			returnErr = errors.Join(returnErr, err)
		}
	}()
	hostPort, ok := p.hostForwards[port]
	if !ok {
		return false, fmt.Errorf("no host forward for guest port %d", port)
	}
	address := net.JoinHostPort(p.sshHost, strconv.Itoa(hostPort))
	return probeTCPBanner(ctx, address, defaultDenyBanner)
}

func (p *VMProber) defaultDenyCandidates(declared []spec.FirewallRule) []int {
	declaredPorts := make(map[int]struct{}, len(declared))
	for _, rule := range declared {
		declaredPorts[rule.Port] = struct{}{}
	}
	candidates := make([]int, 0, len(DefaultDenyProbePorts))
	for _, port := range DefaultDenyProbePorts {
		if _, forwarded := p.hostForwards[port]; !forwarded {
			continue
		}
		if _, used := declaredPorts[port]; used {
			continue
		}
		candidates = append(candidates, port)
	}
	return candidates
}

func (p *VMProber) startDefaultDenyListener(ctx context.Context, declared []spec.FirewallRule) (int, func() error, error) {
	candidates := p.defaultDenyCandidates(declared)
	if len(candidates) == 0 {
		return 0, nil, fmt.Errorf("default-deny probe requires an undeclared forwarded TCP guest port from the non-ephemeral candidate list %v", DefaultDenyProbePorts)
	}
	busy, err := p.busyGuestTCPPorts(ctx)
	if err != nil {
		return 0, nil, err
	}
	var reasons []string
	for _, port := range candidates {
		if busy[port] {
			reasons = append(reasons, fmt.Sprintf("tcp/%d busy (guest socket present)", port))
			continue
		}
		pidPath := fmt.Sprintf("/tmp/vmforge-default-deny-%d.pid", port)
		errPath := fmt.Sprintf("/tmp/vmforge-default-deny-%d.err", port)
		script := defaultDenyListenerScript(port, pidPath, errPath)
		startCommand := "nohup python3 -c " + shellQuote(script) + " </dev/null >/dev/null 2>&1 &"
		if _, err := p.Run(ctx, startCommand); err != nil {
			return 0, nil, fmt.Errorf("start default-deny listener on tcp/%d: %w", port, err)
		}
		bindErr, err := p.waitDefaultDenyStart(ctx, port, pidPath, errPath)
		if err != nil {
			return 0, nil, err
		}
		if bindErr != "" {
			reasons = append(reasons, fmt.Sprintf("tcp/%d bind failed: %s", port, bindErr))
			if cleanupErr := p.cleanupDefaultDenyPaths(port, pidPath, errPath); cleanupErr != nil {
				reasons = append(reasons, fmt.Sprintf("tcp/%d cleanup failed: %v", port, cleanupErr))
			}
			continue
		}
		cleanup := func() error {
			return p.cleanupDefaultDenyPaths(port, pidPath, errPath)
		}
		return port, cleanup, nil
	}
	return 0, nil, fmt.Errorf("default-deny probe found no usable guest TCP port: %s", strings.Join(reasons, "; "))
}

func (p *VMProber) busyGuestTCPPorts(ctx context.Context) (map[int]bool, error) {
	output, err := p.Run(ctx, "ss -tan")
	if err != nil {
		return nil, fmt.Errorf("observe guest TCP sockets: %w", err)
	}
	listeners, err := parseListeners(output, "tcp")
	if err != nil {
		return nil, fmt.Errorf("observe guest TCP sockets: %w", err)
	}
	busy := make(map[int]bool, len(listeners))
	for _, listener := range listeners {
		busy[listener.Port] = true
	}
	return busy, nil
}

func (p *VMProber) waitDefaultDenyStart(ctx context.Context, port int, pidPath, errPath string) (string, error) {
	startCtx, cancel := context.WithTimeout(ctx, probeStartTimeout)
	defer cancel()
	statusCommand := "if test -s " + shellQuote(pidPath) + "; then printf started; elif test -s " + shellQuote(errPath) +
		"; then printf failed; cat " + shellQuote(errPath) + "; else printf pending; fi"
	var lastRunErr error
	for {
		output, runErr := p.Run(startCtx, statusCommand)
		if runErr == nil {
			switch {
			case strings.HasPrefix(output, "started"):
				return "", nil
			case strings.HasPrefix(output, "failed"):
				detail := strings.TrimSpace(strings.TrimPrefix(output, "failed"))
				if detail == "" {
					detail = "bind failed without detail"
				}
				return detail, nil
			}
		} else {
			lastRunErr = runErr
		}
		select {
		case <-startCtx.Done():
			if ctx.Err() != nil {
				return "", fmt.Errorf("default-deny listener on tcp/%d did not start: %w (timeout waiting for bind status)", port, ctx.Err())
			}
			if lastRunErr != nil {
				return "", fmt.Errorf("default-deny listener on tcp/%d did not start: timeout after %s waiting for bind status; last status check: %v", port, probeStartTimeout, lastRunErr)
			}
			return "", fmt.Errorf("default-deny listener on tcp/%d did not start: timeout after %s waiting for bind status", port, probeStartTimeout)
		case <-time.After(100 * time.Millisecond):
		}
	}
}

func (p *VMProber) cleanupDefaultDenyPaths(port int, pidPath, errPath string) error {
	cleanupCtx, cancel := context.WithTimeout(context.Background(), probeCleanupTimeout)
	defer cancel()
	command := "if test -r " + shellQuote(pidPath) + "; then kill \"$(cat " + shellQuote(pidPath) + ")\" 2>/dev/null || true; fi; rm -f " +
		shellQuote(pidPath) + " " + shellQuote(errPath)
	if _, err := p.Run(cleanupCtx, command); err != nil {
		return fmt.Errorf("clean up default-deny listener on tcp/%d: %w", port, err)
	}
	return nil
}

func defaultDenyListenerScript(port int, pidPath, errPath string) string {
	return "import os,socket\n" +
		"s=socket.socket()\n" +
		"s.setsockopt(socket.SOL_SOCKET,socket.SO_REUSEADDR,1)\n" +
		"try:\n" +
		"    s.bind((\"0.0.0.0\"," + strconv.Itoa(port) + "))\n" +
		"except OSError as e:\n" +
		"    f=open(" + strconv.Quote(errPath) + ",\"w\"); f.write(\"[Errno %d] %s\" % (e.errno,e.strerror)); f.close()\n" +
		"    raise SystemExit(1)\n" +
		"s.listen()\n" +
		"f=open(" + strconv.Quote(pidPath) + ",\"w\"); f.write(str(os.getpid())); f.close()\n" +
		"s.settimeout(30)\n" +
		"try:\n" +
		"    c,_=s.accept(); c.sendall(b\"" + defaultDenyBanner + "\"); c.close()\n" +
		"except Exception:\n" +
		"    pass\n"
}
