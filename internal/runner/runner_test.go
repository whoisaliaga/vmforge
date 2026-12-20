package runner

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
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
		"-device", "virtio-net-pci,netdev=n0,mac=52:54:00:12:34:56",
		"-smbios", "type=1,serial=ds=nocloud",
		"-display", "none",
		"-serial", "file:serial.log",
		"-no-reboot",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("buildQEMUArgs() =\n%q\nwant:\n%q", got, want)
	}
}

func TestBuildQEMUArgsV1OnlyAddsExplicitManagementMAC(t *testing.T) {
	opts := Options{
		OverlayPath:   "overlay.qcow2",
		SeedISOPath:   "seed.iso",
		CPUs:          1,
		MemoryMB:      1024,
		SerialLogPath: "serial.log",
	}
	got := buildQEMUArgs(opts, 2222, true)
	want := []string{
		"-enable-kvm",
		"-cpu", "host",
		"-m", "1024",
		"-smp", "1",
		"-drive", "file=overlay.qcow2,if=virtio,format=qcow2",
		"-drive", "file=seed.iso,format=raw,if=virtio",
		"-netdev", "user,id=n0,hostfwd=tcp:127.0.0.1:2222-:22",
		"-device", "virtio-net-pci,netdev=n0,mac=52:54:00:12:34:56",
		"-smbios", "type=1,serial=ds=nocloud",
		"-display", "none",
		"-serial", "file:serial.log",
		"-no-reboot",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("v1 buildQEMUArgs() =\n%q\nwant:\n%q", got, want)
	}
}

func TestBuildQEMUArgsWithExtraNICs(t *testing.T) {
	netdev1 := "dgram,local.type=inet,local.host=127.0.0.1,local.port=40001,remote.type=inet,remote.host=127.0.0.1,remote.port=40000"
	netdev2 := "dgram,local.type=inet,local.host=127.0.0.1,local.port=40002,remote.type=inet,remote.host=127.0.0.1,remote.port=40000"
	opts := Options{
		OverlayPath:   "overlay.qcow2",
		SeedISOPath:   "seed.iso",
		CPUs:          1,
		MemoryMB:      1024,
		SerialLogPath: "serial.log",
		ExtraNICs: []NIC{
			{MAC: "52:54:00:aa:00:00", Netdev: netdev1},
			{MAC: "52:54:00:aa:00:01", Netdev: netdev2},
		},
	}
	got := buildQEMUArgs(opts, 2222, true)
	want := []string{
		"-enable-kvm",
		"-cpu", "host",
		"-m", "1024",
		"-smp", "1",
		"-drive", "file=overlay.qcow2,if=virtio,format=qcow2",
		"-drive", "file=seed.iso,format=raw,if=virtio",
		"-netdev", "user,id=n0,hostfwd=tcp:127.0.0.1:2222-:22",
		"-device", "virtio-net-pci,netdev=n0,mac=52:54:00:12:34:56",
		"-netdev", netdev1 + ",id=nic1",
		"-device", "virtio-net-pci,netdev=nic1,mac=52:54:00:aa:00:00",
		"-netdev", netdev2 + ",id=nic2",
		"-device", "virtio-net-pci,netdev=nic2,mac=52:54:00:aa:00:01",
		"-smbios", "type=1,serial=ds=nocloud",
		"-display", "none",
		"-serial", "file:serial.log",
		"-no-reboot",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("buildQEMUArgs() =\n%q\nwant:\n%q", got, want)
	}
}

func TestStartRejectsInvalidExtraNICs(t *testing.T) {
	validMAC := "52:54:00:aa:00:00"
	validNetdev := "dgram,local.type=inet,local.host=127.0.0.1,local.port=40001,remote.type=inet,remote.host=127.0.0.1,remote.port=40000"
	tests := []struct {
		name      string
		nics      []NIC
		wantError string
	}{
		{name: "uppercase MAC", nics: []NIC{{MAC: "52:54:00:AA:00:00", Netdev: validNetdev}}, wantError: "extraNICs[0].mac"},
		{name: "short MAC", nics: []NIC{{MAC: "52:54:00:aa:00", Netdev: validNetdev}}, wantError: "extraNICs[0].mac"},
		{name: "invalid MAC", nics: []NIC{{MAC: "not-a-mac", Netdev: validNetdev}}, wantError: "extraNICs[0].mac"},
		{name: "empty netdev", nics: []NIC{{MAC: validMAC, Netdev: ""}}, wantError: "extraNICs[0].netdev"},
		{name: "netdev with whitespace", nics: []NIC{{MAC: validMAC, Netdev: "dgram, local.port=1"}}, wantError: "extraNICs[0].netdev"},
		{name: "netdev with shell metacharacters", nics: []NIC{{MAC: validMAC, Netdev: "dgram;rm -rf /"}}, wantError: "extraNICs[0].netdev"},
		{name: "second NIC invalid", nics: []NIC{{MAC: validMAC, Netdev: validNetdev}, {MAC: "bad", Netdev: validNetdev}}, wantError: "extraNICs[1].mac"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Start(context.Background(), Options{
				QEMUBin:     filepath.Join(t.TempDir(), "missing-qemu"),
				ExtraNICs:   tt.nics,
				MemoryMB:    512,
				CPUs:        1,
				WaitTimeout: time.Second,
			})
			if err == nil || !strings.Contains(err.Error(), tt.wantError) {
				t.Fatalf("Start() error = %v, want error containing %q", err, tt.wantError)
			}
		})
	}
}

func TestWaitReadySurfacesQEMUBindFailure(t *testing.T) {
	tempDir := t.TempDir()
	qemu := filepath.Join(tempDir, "qemu-bind-fail")
	script := "#!/bin/sh\necho 'qemu-system-x86_64: -netdev dgram,id=nic1: Failed to bind socket: Address already in use' >&2\nexit 1\n"
	if err := os.WriteFile(qemu, []byte(script), 0o700); err != nil {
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
		WaitTimeout:   2 * time.Second,
	})
	if err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	t.Cleanup(func() { _ = vm.Stop() })
	err = vm.WaitReady(context.Background())
	if err == nil {
		t.Fatal("WaitReady() error = nil, want early QEMU exit")
	}
	if !strings.Contains(err.Error(), "QEMU exited before readiness") || !strings.Contains(err.Error(), "Failed to bind socket") {
		t.Fatalf("WaitReady() error = %q, want QEMU exit with bind failure output", err)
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

func TestWaitReadyDefaultTimeoutIsBoundedWithMeasurementMargin(t *testing.T) {
	if defaultWaitTimeout < 3*time.Minute {
		t.Fatalf("defaultWaitTimeout = %s, want at least 3m after the observed 120s timeout under k3s lab load", defaultWaitTimeout)
	}
	vm := &VM{opts: Options{}}
	var deadline time.Time
	now := time.Now()
	err := vm.waitReady(context.Background(), func(ctx context.Context, _ string) (string, error) {
		deadline, _ = ctx.Deadline()
		return "", nil
	})
	if err != nil {
		t.Fatalf("waitReady() error = %v", err)
	}
	if deadline.IsZero() {
		t.Fatal("waitReady() did not bound the readiness context with a deadline")
	}
	remaining := deadline.Sub(now)
	if remaining < defaultWaitTimeout-time.Second || remaining > defaultWaitTimeout+time.Second {
		t.Errorf("waitReady() deadline is %s away, want about %s", remaining, defaultWaitTimeout)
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

func writeQEMUStub(t *testing.T, dir string) string {
	t.Helper()
	qemu := filepath.Join(dir, "qemu-stub")
	if err := os.WriteFile(qemu, []byte("#!/bin/sh\nexec sleep 60\n"), 0o700); err != nil {
		t.Fatalf("write QEMU stub: %v", err)
	}
	return qemu
}

func fleetTestNodeOptions(dir, qemu, name string) Options {
	return Options{
		QEMUBin:       qemu,
		KVMPath:       filepath.Join(dir, "no-kvm"),
		OverlayPath:   filepath.Join(dir, name+".qcow2"),
		SeedISOPath:   filepath.Join(dir, name+".iso"),
		CPUs:          1,
		MemoryMB:      512,
		SerialLogPath: filepath.Join(dir, name+".serial"),
		WaitTimeout:   5 * time.Second,
	}
}

func fleetTestNodeName(vm *VM) string {
	return strings.TrimSuffix(filepath.Base(vm.opts.SerialLogPath), ".serial")
}

func overrideFleetWaitReady(t *testing.T, fn func(context.Context, *VM) error) {
	t.Helper()
	original := fleetWaitReady
	fleetWaitReady = fn
	t.Cleanup(func() { fleetWaitReady = original })
}

func TestFleetWaveOrdering(t *testing.T) {
	dir := t.TempDir()
	qemu := writeQEMUStub(t, dir)
	opts := func(name string) Options { return fleetTestNodeOptions(dir, qemu, name) }
	waves := [][]FleetNode{
		{{Name: "a", Options: opts("a")}, {Name: "b", Options: opts("b")}},
		{{Name: "c", Options: opts("c")}},
	}
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseAll := func() { releaseOnce.Do(func() { close(release) }) }
	defer releaseAll()

	entered := make(chan string, 3)
	var mu sync.Mutex
	started := make(map[string]bool)
	overrideFleetWaitReady(t, func(_ context.Context, vm *VM) error {
		name := fleetTestNodeName(vm)
		mu.Lock()
		started[name] = true
		mu.Unlock()
		entered <- name
		<-release
		return nil
	})

	done := make(chan struct {
		fleet *Fleet
		err   error
	}, 1)
	go func() {
		fleet, err := StartFleet(context.Background(), waves, 2)
		done <- struct {
			fleet *Fleet
			err   error
		}{fleet: fleet, err: err}
	}()

	for i := 0; i < 2; i++ {
		select {
		case <-entered:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for wave 1 to start")
		}
	}
	time.Sleep(50 * time.Millisecond)
	mu.Lock()
	cStarted := started["c"]
	startedCount := len(started)
	mu.Unlock()
	if cStarted || startedCount != 2 {
		t.Fatalf("before wave 1 was ready: cStarted=%v startedCount=%d, want c not started and 2 wave-1 nodes", cStarted, startedCount)
	}

	releaseAll()
	result := <-done
	if result.err != nil {
		t.Fatalf("StartFleet() error = %v", result.err)
	}
	if result.fleet == nil {
		t.Fatal("StartFleet() fleet = nil, want fleet")
	}
	t.Cleanup(func() { _ = result.fleet.Stop() })

	if got, want := result.fleet.Names(), []string{"a", "b", "c"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("Names() = %v, want %v", got, want)
	}
	for _, name := range []string{"a", "b", "c"} {
		if result.fleet.VM(name) == nil {
			t.Errorf("VM(%q) = nil, want running VM", name)
		}
	}
	if result.fleet.VM("missing") != nil {
		t.Error("VM(missing) != nil, want nil")
	}
}

func TestFleetParallelCap(t *testing.T) {
	dir := t.TempDir()
	qemu := writeQEMUStub(t, dir)
	opts := func(name string) Options { return fleetTestNodeOptions(dir, qemu, name) }
	waves := [][]FleetNode{{
		{Name: "a", Options: opts("a")},
		{Name: "b", Options: opts("b")},
		{Name: "c", Options: opts("c")},
		{Name: "d", Options: opts("d")},
	}}
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseAll := func() { releaseOnce.Do(func() { close(release) }) }
	defer releaseAll()

	startedCh := make(chan string, 4)
	var mu sync.Mutex
	current, maxSeen := 0, 0
	overrideFleetWaitReady(t, func(_ context.Context, vm *VM) error {
		name := fleetTestNodeName(vm)
		mu.Lock()
		current++
		if current > maxSeen {
			maxSeen = current
		}
		mu.Unlock()
		startedCh <- name
		<-release
		mu.Lock()
		current--
		mu.Unlock()
		return nil
	})

	done := make(chan struct {
		fleet *Fleet
		err   error
	}, 1)
	go func() {
		fleet, err := StartFleet(context.Background(), waves, 2)
		done <- struct {
			fleet *Fleet
			err   error
		}{fleet: fleet, err: err}
	}()

	for i := 0; i < 2; i++ {
		select {
		case <-startedCh:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for parallel starts")
		}
	}
	time.Sleep(50 * time.Millisecond)
	mu.Lock()
	gotCurrent, gotMax := current, maxSeen
	mu.Unlock()
	if gotCurrent != 2 || gotMax != 2 {
		t.Fatalf("while blocked: current=%d maxSeen=%d, want 2 and 2", gotCurrent, gotMax)
	}
	select {
	case name := <-startedCh:
		t.Fatalf("node %s started beyond maxParallel=2", name)
	default:
	}

	releaseAll()
	result := <-done
	if result.err != nil {
		t.Fatalf("StartFleet() error = %v", result.err)
	}
	t.Cleanup(func() { _ = result.fleet.Stop() })
	if names := result.fleet.Names(); len(names) != 4 {
		t.Fatalf("Names() = %v, want 4 nodes", names)
	}
	mu.Lock()
	defer mu.Unlock()
	if maxSeen > 2 {
		t.Fatalf("max concurrent VMs = %d, want <= 2", maxSeen)
	}
}

func TestFleetFailureStopsEarlierWaves(t *testing.T) {
	dir := t.TempDir()
	qemu := writeQEMUStub(t, dir)
	opts := func(name string) Options { return fleetTestNodeOptions(dir, qemu, name) }
	waves := [][]FleetNode{
		{{Name: "ok1", Options: opts("ok1")}, {Name: "ok2", Options: opts("ok2")}},
		{{Name: "bad", Options: opts("bad")}},
	}
	var mu sync.Mutex
	pids := make(map[string]int)
	overrideFleetWaitReady(t, func(_ context.Context, vm *VM) error {
		name := fleetTestNodeName(vm)
		mu.Lock()
		pids[name] = vm.cmd.Process.Pid
		mu.Unlock()
		if name == "bad" {
			return fmt.Errorf("%w: sha256 mismatch", ErrActionsFailed)
		}
		return nil
	})

	fleet, err := StartFleet(context.Background(), waves, 2)
	if err == nil {
		t.Fatal("StartFleet() error = nil, want failure")
	}
	if fleet != nil {
		t.Errorf("StartFleet() fleet = %#v, want nil on failure", fleet)
	}
	if !errors.Is(err, ErrActionsFailed) {
		t.Errorf("StartFleet() error = %v, want errors.Is(ErrActionsFailed)", err)
	}
	if !strings.Contains(err.Error(), "bad") {
		t.Errorf("StartFleet() error = %q, want failing node name", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(pids) != 3 {
		t.Fatalf("started PIDs = %v, want all 3 nodes started", pids)
	}
	for name, pid := range pids {
		if killErr := syscall.Kill(pid, 0); !errors.Is(killErr, syscall.ESRCH) {
			t.Errorf("node %s PID %d still exists after failed StartFleet: signal error = %v", name, pid, killErr)
		}
	}
}

func TestFleetStopIdempotent(t *testing.T) {
	dir := t.TempDir()
	qemu := writeQEMUStub(t, dir)
	waves := [][]FleetNode{{{Name: "solo", Options: fleetTestNodeOptions(dir, qemu, "solo")}}}
	overrideFleetWaitReady(t, func(_ context.Context, _ *VM) error { return nil })

	fleet, err := StartFleet(context.Background(), waves, 1)
	if err != nil {
		t.Fatalf("StartFleet() error = %v", err)
	}
	vm := fleet.VM("solo")
	if vm == nil {
		t.Fatal("VM(solo) = nil, want VM")
	}
	pid := vm.cmd.Process.Pid

	if err := fleet.Stop(); err != nil {
		t.Fatalf("Stop() error = %v", err)
	}
	if killErr := syscall.Kill(pid, 0); !errors.Is(killErr, syscall.ESRCH) {
		t.Errorf("PID %d still exists after Stop(): signal error = %v", pid, killErr)
	}
	if err := fleet.Stop(); err != nil {
		t.Fatalf("second Stop() error = %v", err)
	}
	if got, want := fleet.Names(), []string{"solo"}; !reflect.DeepEqual(got, want) {
		t.Errorf("Names() = %v, want %v", got, want)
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

func TestValidateHostForwardPorts(t *testing.T) {
	valid := []string{
		"tcp:127.0.0.1:41000-:22",
		"tcp:127.0.0.1:41001-:6443",
		"udp:127.0.0.1:41002-:8472",
	}
	tests := []struct {
		name      string
		sshPort   int
		forwards  []string
		wantError string
	}{
		{name: "unique forwards and ssh", sshPort: 41010, forwards: valid},
		{name: "dual-protocol guest port shares one host port", sshPort: 41010, forwards: []string{
			"tcp:127.0.0.1:41000-:8080",
			"udp:127.0.0.1:41000-:8080",
		}},
		{name: "ssh port collides with a forward", sshPort: 41000, forwards: valid, wantError: "duplicate host port 41000"},
		{name: "two tcp forwards share a host port", sshPort: 41010, forwards: []string{
			"tcp:127.0.0.1:41000-:22",
			"tcp:127.0.0.1:41000-:32765",
		}, wantError: "duplicate host port 41000"},
		{name: "same host port across protocols for different guests", sshPort: 41010, forwards: []string{
			"tcp:127.0.0.1:41000-:9100",
			"udp:127.0.0.1:41000-:8472",
		}, wantError: "duplicate host port 41000"},
		{name: "malformed forward", sshPort: 41010, forwards: []string{"tcp:41000-:22"}, wantError: "invalid host forward"},
		{name: "invalid host port", sshPort: 41010, forwards: []string{"tcp:127.0.0.1:0-:22"}, wantError: "invalid host forward"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateHostForwardPorts(tt.sshPort, tt.forwards)
			if tt.wantError == "" {
				if err != nil {
					t.Fatalf("ValidateHostForwardPorts() error = %v, want nil", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.wantError) {
				t.Fatalf("ValidateHostForwardPorts() error = %v, want containing %q", err, tt.wantError)
			}
		})
	}
}

func TestStartRejectsDuplicateHostForwardBeforeLaunchingQEMU(t *testing.T) {
	tempDir := t.TempDir()
	marker := filepath.Join(tempDir, "qemu-started")
	qemu := filepath.Join(tempDir, "qemu-stub")
	script := "#!/bin/sh\ntouch " + marker + "\nexec sleep 30\n"
	if err := os.WriteFile(qemu, []byte(script), 0o700); err != nil {
		t.Fatalf("write QEMU stub: %v", err)
	}
	_, err := Start(context.Background(), Options{
		QEMUBin:       qemu,
		KVMPath:       filepath.Join(tempDir, "no-kvm"),
		OverlayPath:   filepath.Join(tempDir, "overlay.qcow2"),
		SeedISOPath:   filepath.Join(tempDir, "seed.iso"),
		CPUs:          1,
		MemoryMB:      512,
		SSHUser:       "deploy",
		SSHKeyPath:    filepath.Join(tempDir, "id_ed25519"),
		SSHPort:       41000,
		SerialLogPath: filepath.Join(tempDir, "serial.log"),
		ExtraHostForwards: []string{
			"tcp:127.0.0.1:41000-:80",
		},
	})
	if err == nil || !strings.Contains(err.Error(), "duplicate host port 41000") {
		t.Fatalf("Start() error = %v, want duplicate host port rejection", err)
	}
	if _, statErr := os.Stat(marker); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("QEMU stub ran despite duplicate host forwards: marker stat error = %v", statErr)
	}
}

func TestAllocateSSHPortAvoidsExtraForwardHostPorts(t *testing.T) {
	previousPicker := tcpPortPickerFn
	t.Cleanup(func() { tcpPortPickerFn = previousPicker })
	calls := 0
	tcpPortPickerFn = func() (int, io.Closer, error) {
		port := 41100
		if calls > 0 {
			port = 41100 + calls
		}
		calls++
		return port, io.NopCloser(strings.NewReader("")), nil
	}
	port, closer, err := allocateSSHPort([]string{"tcp:127.0.0.1:41100-:80"})
	if err != nil {
		t.Fatalf("allocateSSHPort() error = %v", err)
	}
	if port != 41101 {
		t.Fatalf("allocateSSHPort() = %d, want 41101 after retrying the colliding pick", port)
	}
	if closer == nil {
		t.Fatal("allocateSSHPort() returned a nil listener")
	}
	if err := closer.Close(); err != nil {
		t.Fatalf("close allocated SSH listener: %v", err)
	}
	if calls < 2 {
		t.Errorf("picker calls = %d, want at least 2 so the collision retry was exercised", calls)
	}
}
