package runner

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestBuildQEMUArgs(t *testing.T) {
	opts := Options{
		OverlayPath:   "overlay with spaces.qcow2",
		SeedISOPath:   "seed.iso",
		CPUs:          2,
		MemoryMB:      2048,
		SerialLogPath: "serial.log",
		ExtraHostForwards: []string{
			"tcp:127.0.0.1:8080-:80",
			"tcp:127.0.0.1:8443-:443",
		},
	}

	got := buildQEMUArgs(opts, 2222, true)
	want := []string{
		"-enable-kvm",
		"-cpu", "host",
		"-m", "2048",
		"-smp", "2",
		"-drive", "file=overlay with spaces.qcow2,if=virtio,format=qcow2",
		"-drive", "file=seed.iso,format=raw,if=virtio",
		"-netdev", "user,id=n0,hostfwd=tcp:127.0.0.1:2222-:22,hostfwd=tcp:127.0.0.1:8080-:80,hostfwd=tcp:127.0.0.1:8443-:443",
		"-device", "virtio-net-pci,netdev=n0",
		"-smbios", "type=1,serial=ds=nocloud",
		"-display", "none",
		"-serial", "file:serial.log",
		"-no-reboot",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("buildQEMUArgs() =\n%q\nwant:\n%q", got, want)
	}
}

func TestBuildQEMUArgsWithoutKVM(t *testing.T) {
	args := buildQEMUArgs(Options{CPUs: 1, MemoryMB: 512}, 2222, false)
	joined := strings.Join(args, " ")
	if strings.Contains(joined, "-enable-kvm") || strings.Contains(joined, "-cpu host") {
		t.Fatalf("emulation args contain KVM-only flags: %q", args)
	}
}

func TestDetectKVM(t *testing.T) {
	tempDir := t.TempDir()
	devicePath := filepath.Join(tempDir, "kvm")
	if err := os.WriteFile(devicePath, nil, 0o600); err != nil {
		t.Fatalf("write fake KVM device: %v", err)
	}
	if !detectKVM(devicePath) {
		t.Errorf("detectKVM(regular read-write file) = false, want true")
	}
	if detectKVM(filepath.Join(tempDir, "missing")) {
		t.Errorf("detectKVM(missing path) = true, want false")
	}
	if detectKVM(tempDir) {
		t.Errorf("detectKVM(directory) = true, want false")
	}
}

func TestFreeTCPPort(t *testing.T) {
	port, err := freeTCPPort()
	if err != nil {
		t.Fatalf("freeTCPPort() error = %v", err)
	}
	if port <= 0 || port > 65535 {
		t.Fatalf("freeTCPPort() = %d, want a valid TCP port", port)
	}
}

func TestVMLifecycle(t *testing.T) {
	tempDir := t.TempDir()
	qemu := filepath.Join(tempDir, "qemu-stub")
	if err := os.WriteFile(qemu, []byte("#!/bin/sh\nexec sleep 60\n"), 0o700); err != nil {
		t.Fatalf("write QEMU stub: %v", err)
	}

	vm, err := Start(context.Background(), Options{
		QEMUBin:       qemu,
		KVMPath:       filepath.Join(tempDir, "no-kvm"),
		OverlayPath:   filepath.Join(tempDir, "overlay.qcow2"),
		SeedISOPath:   filepath.Join(tempDir, "seed.iso"),
		CPUs:          1,
		MemoryMB:      512,
		SSHUser:       "deploy",
		SSHKeyPath:    filepath.Join(tempDir, "id_ed25519"),
		SerialLogPath: filepath.Join(tempDir, "serial.log"),
	})
	if err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	t.Cleanup(func() { _ = vm.Stop() })

	if vm.SSHPort() <= 0 {
		t.Errorf("SSHPort() = %d, want a selected port", vm.SSHPort())
	}
	warnings := vm.Warnings()
	if len(warnings) != 1 || !strings.Contains(warnings[0], "emulation") {
		t.Errorf("Warnings() = %q, want one emulation warning", warnings)
	}
	if err := syscall.Kill(vm.cmd.Process.Pid, 0); err != nil {
		t.Fatalf("QEMU stub is not running: %v", err)
	}

	if err := vm.Stop(); err != nil {
		t.Fatalf("Stop() error = %v", err)
	}
	if err := syscall.Kill(vm.cmd.Process.Pid, 0); !errors.Is(err, syscall.ESRCH) {
		t.Errorf("QEMU stub still exists after Stop(): signal error = %v", err)
	}
	if err := vm.Stop(); err != nil {
		t.Errorf("second Stop() error = %v", err)
	}
}

func TestWaitReadyTimeoutIncludesLastError(t *testing.T) {
	tempDir := t.TempDir()
	keyPath := filepath.Join(tempDir, "id_rsa")
	writeTestPrivateKey(t, keyPath)
	closedPort, err := freeTCPPort()
	if err != nil {
		t.Fatalf("reserve closed port: %v", err)
	}
	vm := &VM{
		opts: Options{
			SSHUser:     "deploy",
			SSHKeyPath:  keyPath,
			WaitTimeout: 40 * time.Millisecond,
		},
		sshPort: closedPort,
	}

	started := time.Now()
	err = vm.WaitReady(context.Background())
	elapsed := time.Since(started)
	if err == nil {
		t.Fatal("WaitReady() error = nil, want timeout")
	}
	if !strings.Contains(err.Error(), "last") {
		t.Errorf("WaitReady() error = %q, want the last poll error", err)
	}
	if elapsed > time.Second {
		t.Errorf("WaitReady() took %v with a 40ms timeout", elapsed)
	}
}

func writeTestPrivateKey(t *testing.T, path string) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate test SSH key: %v", err)
	}
	block := &pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}
	if err := os.WriteFile(path, pem.EncodeToMemory(block), 0o600); err != nil {
		t.Fatalf("write test SSH key: %v", err)
	}
}

type fakeExitStatusError struct {
	status  int
	message string
}

func (e fakeExitStatusError) Error() string   { return e.message }
func (e fakeExitStatusError) ExitStatus() int { return e.status }

func TestWaitReadyRequireActionsMarkerSuccess(t *testing.T) {
	vm := &VM{opts: Options{RequireActionsMarker: true, WaitTimeout: time.Second}}
	var commands []string
	err := vm.waitReady(context.Background(), func(_ context.Context, command string) (string, error) {
		commands = append(commands, command)
		return "", nil
	})
	if err != nil {
		t.Fatalf("waitReady() error = %v, want nil", err)
	}
	if len(commands) != 1 || commands[0] != actionsReadinessCommand {
		t.Fatalf("readiness commands = %q, want [%q]", commands, actionsReadinessCommand)
	}
}

func TestWaitReadyRequireActionsMarkerFailedIsImmediate(t *testing.T) {
	vm := &VM{opts: Options{RequireActionsMarker: true, WaitTimeout: time.Minute}}
	calls := 0
	reason := "ActionError: sha256 mismatch: expected aaa got bbb\n"
	started := time.Now()
	err := vm.waitReady(context.Background(), func(_ context.Context, command string) (string, error) {
		if command != actionsReadinessCommand {
			t.Errorf("readiness command = %q, want fixed actions command", command)
		}
		calls++
		return reason, fakeExitStatusError{status: 3, message: "exit status 3"}
	})
	if time.Since(started) > time.Second {
		t.Errorf("waitReady() took %v, want immediate failure", time.Since(started))
	}
	if calls != 1 {
		t.Errorf("readiness polls = %d, want 1", calls)
	}
	if err == nil {
		t.Fatal("waitReady() error = nil, want actions failure")
	}
	if !errors.Is(err, ErrActionsFailed) {
		t.Errorf("waitReady() error = %v, want errors.Is(ErrActionsFailed)", err)
	}
	if !strings.Contains(err.Error(), "sha256 mismatch: expected aaa got bbb") {
		t.Errorf("waitReady() error = %q, want marker reason text", err)
	}
}

func TestWaitReadyRequireActionsMarkerPollsUntilTimeout(t *testing.T) {
	vm := &VM{opts: Options{RequireActionsMarker: true, WaitTimeout: 40 * time.Millisecond}}
	calls := 0
	err := vm.waitReady(context.Background(), func(_ context.Context, command string) (string, error) {
		if command != actionsReadinessCommand {
			t.Errorf("readiness command = %q, want fixed actions command", command)
		}
		calls++
		return "", fakeExitStatusError{status: 1, message: "exit status 1"}
	})
	if err == nil {
		t.Fatal("waitReady() error = nil, want timeout")
	}
	if calls < 1 {
		t.Errorf("readiness polls = %d, want at least 1", calls)
	}
	if !strings.Contains(err.Error(), "last readiness check") || !strings.Contains(err.Error(), "exit status 1") {
		t.Errorf("waitReady() error = %q, want timeout with last poll error", err)
	}
	if errors.Is(err, ErrActionsFailed) {
		t.Errorf("waitReady() error = %v, must not classify pending as actions failure", err)
	}
}

func TestWaitReadyDefaultKeepsOldReadinessCommand(t *testing.T) {
	vm := &VM{opts: Options{WaitTimeout: 30 * time.Millisecond}}
	calls := 0
	err := vm.waitReady(context.Background(), func(_ context.Context, command string) (string, error) {
		if command != readinessCommand {
			t.Errorf("readiness command = %q, want %q", command, readinessCommand)
		}
		calls++
		return "", fakeExitStatusError{status: 3, message: "exit status 3"}
	})
	if err == nil || !strings.Contains(err.Error(), "wait for VM readiness") {
		t.Fatalf("waitReady() error = %v, want timeout rather than actions failure", err)
	}
	if errors.Is(err, ErrActionsFailed) {
		t.Errorf("default readiness treated exit 3 as actions failure: %v", err)
	}
	if calls < 1 {
		t.Errorf("readiness polls = %d, want at least 1", calls)
	}
}
