// Package runner launches and controls headless QEMU build VMs.
package runner

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/crypto/ssh"
)

const (
	defaultQEMUBin          = "qemu-system-x86_64"
	defaultKVMPath          = "/dev/kvm"
	defaultWaitTimeout      = 120 * time.Second
	sshDialTimeout          = 5 * time.Second
	readinessPollEvery      = time.Second
	stopGracePeriod         = 3 * time.Second
	readinessCommand        = "test -f /var/lib/cloud/instance/boot-finished"
	actionsReadinessCommand = `if test -f /var/lib/vmforge/actions.failed; then cat /var/lib/vmforge/actions.failed; exit 3; elif test -f /var/lib/cloud/instance/boot-finished && test -f /var/lib/vmforge/actions.ok; then exit 0; else exit 1; fi`
	emulationWarning        = "KVM is unavailable; falling back to slow software emulation"
)

// ErrActionsFailed marks a VM whose actions interpreter failed closed.
var ErrActionsFailed = errors.New("VM actions failed")

// Options configures a headless QEMU VM and its SSH access.
type Options struct {
	QEMUBin           string
	KVMPath           string // Overrides the KVM device path, primarily for tests.
	OverlayPath       string
	SeedISOPath       string
	CPUs              int
	MemoryMB          int
	SSHUser           string
	SSHKeyPath        string
	SSHPort           int
	SerialLogPath     string
	ExtraHostForwards []string
	WaitTimeout       time.Duration
	// RequireActionsMarker additionally requires /var/lib/vmforge/actions.ok
	// and treats /var/lib/vmforge/actions.failed as a build error.
	RequireActionsMarker bool
}

// VM owns a QEMU process and its reusable SSH client.
type VM struct {
	cmd      *exec.Cmd
	opts     Options
	sshPort  int
	warnings []string
	output   bytes.Buffer
	done     chan struct{}

	mu       sync.Mutex
	client   *ssh.Client
	waitErr  error
	stopOnce sync.Once
	stopErr  error
}

// Start launches QEMU directly, without a shell, and selects an SSH host port
// when opts.SSHPort is zero.
func Start(ctx context.Context, opts Options) (*VM, error) {
	if opts.QEMUBin == "" {
		opts.QEMUBin = defaultQEMUBin
	}
	if opts.KVMPath == "" {
		opts.KVMPath = defaultKVMPath
	}
	if opts.WaitTimeout <= 0 {
		opts.WaitTimeout = defaultWaitTimeout
	}
	if opts.SSHPort < 0 || opts.SSHPort > 65535 {
		return nil, fmt.Errorf("invalid SSH host port %d", opts.SSHPort)
	}
	if opts.SSHPort == 0 {
		port, err := freeTCPPort()
		if err != nil {
			return nil, err
		}
		opts.SSHPort = port
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	hasKVM := detectKVM(opts.KVMPath)
	vm := &VM{
		opts:    opts,
		sshPort: opts.SSHPort,
		done:    make(chan struct{}),
	}
	if !hasKVM {
		vm.warnings = []string{emulationWarning}
	}
	vm.cmd = exec.CommandContext(ctx, opts.QEMUBin, buildQEMUArgs(opts, opts.SSHPort, hasKVM)...)
	vm.cmd.Stdout = &vm.output
	vm.cmd.Stderr = &vm.output
	if err := vm.cmd.Start(); err != nil {
		return nil, fmt.Errorf("start QEMU: %w", err)
	}
	go vm.wait()
	return vm, nil
}

// WaitReady waits until cloud-init has written its boot-finished sentinel.
// When RequireActionsMarker is set it also waits for the actions success marker
// and fails immediately with the marker's reason if actions.failed exists.
func (vm *VM) WaitReady(ctx context.Context) error {
	return vm.waitReady(ctx, vm.Run)
}

func (vm *VM) waitReady(ctx context.Context, run func(context.Context, string) (string, error)) error {
	timeout := vm.opts.WaitTimeout
	if timeout <= 0 {
		timeout = defaultWaitTimeout
	}
	waitCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	command := readinessCommand
	if vm.opts.RequireActionsMarker {
		command = actionsReadinessCommand
	}

	ticker := time.NewTicker(readinessPollEvery)
	defer ticker.Stop()
	for {
		output, lastErr := run(waitCtx, command)
		if lastErr == nil {
			return nil
		}
		if vm.opts.RequireActionsMarker {
			if status, ok := commandExitStatus(lastErr); ok && status == 3 {
				reason := strings.TrimSpace(output)
				if reason == "" {
					reason = "actions.failed marker is present"
				}
				return fmt.Errorf("%w: %s", ErrActionsFailed, reason)
			}
		}
		select {
		case <-waitCtx.Done():
			return fmt.Errorf("wait for VM readiness: %w; last readiness check: %v", waitCtx.Err(), lastErr)
		case <-vm.done:
			vm.mu.Lock()
			waitErr := vm.waitErr
			vm.mu.Unlock()
			detail := strings.TrimSpace(vm.output.String())
			if detail != "" {
				return fmt.Errorf("QEMU exited before readiness: %v: %s; last readiness check: %v", waitErr, detail, lastErr)
			}
			return fmt.Errorf("QEMU exited before readiness: %v; last readiness check: %v", waitErr, lastErr)
		case <-ticker.C:
		}
	}
}

func commandExitStatus(err error) (int, bool) {
	var statusErr interface{ ExitStatus() int }
	if errors.As(err, &statusErr) {
		return statusErr.ExitStatus(), true
	}
	return 0, false
}

// Dial returns the VM's SSH client, establishing it on the first call.
func (vm *VM) Dial(ctx context.Context) (*ssh.Client, error) {
	vm.mu.Lock()
	defer vm.mu.Unlock()
	if vm.client != nil {
		return vm.client, nil
	}

	key, err := os.ReadFile(vm.opts.SSHKeyPath)
	if err != nil {
		return nil, fmt.Errorf("read SSH private key: %w", err)
	}
	signer, err := ssh.ParsePrivateKey(key)
	if err != nil {
		return nil, fmt.Errorf("parse SSH private key: %w", err)
	}
	config := &ssh.ClientConfig{
		User:            vm.opts.SSHUser,
		Auth:            []ssh.AuthMethod{ssh.PublicKeys(signer)},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(), // Local, ephemeral build VM.
	}
	address := net.JoinHostPort("127.0.0.1", strconv.Itoa(vm.sshPort))
	dialCtx, cancel := context.WithTimeout(ctx, sshDialTimeout)
	defer cancel()
	netConn, err := (&net.Dialer{}).DialContext(dialCtx, "tcp", address)
	if err != nil {
		return nil, fmt.Errorf("dial VM SSH at %s: %w", address, err)
	}

	closeOnCancel := context.AfterFunc(dialCtx, func() { _ = netConn.Close() })
	sshConn, channels, requests, err := ssh.NewClientConn(netConn, address, config)
	if err != nil {
		closeOnCancel()
		_ = netConn.Close()
		return nil, fmt.Errorf("establish VM SSH connection at %s: %w", address, err)
	}
	client := ssh.NewClient(sshConn, channels, requests)
	if !closeOnCancel() {
		_ = client.Close()
		return nil, fmt.Errorf("establish VM SSH connection at %s: %w", address, dialCtx.Err())
	}
	vm.client = client
	return client, nil
}

// Run executes a command over the VM's SSH connection and returns stdout.
func (vm *VM) Run(ctx context.Context, command string) (string, error) {
	return vm.run(ctx, command, nil)
}

// RunStdin executes a command with stdin over the VM's SSH connection. Closing
// the context closes the session, which bounds scripts that stop responding.
func (vm *VM) RunStdin(ctx context.Context, command string, stdin io.Reader) (string, error) {
	return vm.run(ctx, command, stdin)
}

func (vm *VM) run(ctx context.Context, command string, stdin io.Reader) (string, error) {
	client, err := vm.Dial(ctx)
	if err != nil {
		return "", err
	}
	session, err := client.NewSession()
	if err != nil {
		return "", fmt.Errorf("open SSH session: %w", err)
	}
	defer session.Close()
	closeOnCancel := context.AfterFunc(ctx, func() { _ = session.Close() })
	defer closeOnCancel()

	var stdout bytes.Buffer
	var stderr bytes.Buffer
	session.Stdout = &stdout
	session.Stderr = &stderr
	session.Stdin = stdin
	if err := session.Run(command); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return stdout.String(), fmt.Errorf("run SSH command: %w", ctxErr)
		}
		message := strings.TrimSpace(stderr.String())
		if message != "" {
			return stdout.String(), fmt.Errorf("run SSH command %q: %w: %s", command, err, message)
		}
		return stdout.String(), fmt.Errorf("run SSH command %q: %w", command, err)
	}
	return stdout.String(), nil
}

// SSHPort returns the localhost port forwarded to guest SSH.
func (vm *VM) SSHPort() int {
	return vm.sshPort
}

// Warnings returns non-fatal launch warnings.
func (vm *VM) Warnings() []string {
	return append([]string(nil), vm.warnings...)
}

// Stop closes SSH, terminates QEMU with SIGTERM, and uses SIGKILL after a
// short grace period. The QEMU process is always reaped by the wait goroutine.
func (vm *VM) Stop() error {
	vm.stopOnce.Do(func() {
		vm.stopErr = vm.stop()
	})
	return vm.stopErr
}

func (vm *VM) stop() error {
	vm.mu.Lock()
	client := vm.client
	vm.client = nil
	vm.mu.Unlock()
	var closeErr error
	if client != nil {
		closeErr = client.Close()
	}
	if vm.cmd == nil || vm.cmd.Process == nil {
		return closeErr
	}

	select {
	case <-vm.done:
		return closeErr
	default:
	}
	if err := vm.cmd.Process.Signal(syscall.SIGTERM); err != nil && !errors.Is(err, os.ErrProcessDone) {
		return errors.Join(closeErr, fmt.Errorf("send SIGTERM to QEMU: %w", err))
	}

	timer := time.NewTimer(stopGracePeriod)
	defer timer.Stop()
	select {
	case <-vm.done:
		return closeErr
	case <-timer.C:
	}
	var killErr error
	if err := vm.cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
		killErr = fmt.Errorf("send SIGKILL to QEMU: %w", err)
	}
	<-vm.done
	return errors.Join(closeErr, killErr)
}

func (vm *VM) wait() {
	err := vm.cmd.Wait()
	vm.mu.Lock()
	vm.waitErr = err
	vm.mu.Unlock()
	close(vm.done)
}

func buildQEMUArgs(opts Options, sshPort int, hasKVM bool) []string {
	args := make([]string, 0, 20)
	if hasKVM {
		args = append(args, "-enable-kvm", "-cpu", "host")
	}
	netdev := fmt.Sprintf("user,id=n0,hostfwd=tcp:127.0.0.1:%d-:22", sshPort)
	for _, forward := range opts.ExtraHostForwards {
		netdev += ",hostfwd=" + forward
	}
	return append(args,
		"-m", strconv.Itoa(opts.MemoryMB),
		"-smp", strconv.Itoa(opts.CPUs),
		"-drive", fmt.Sprintf("file=%s,if=virtio,format=qcow2", opts.OverlayPath),
		"-drive", fmt.Sprintf("file=%s,format=raw,if=virtio", opts.SeedISOPath),
		"-netdev", netdev,
		"-device", "virtio-net-pci,netdev=n0",
		"-smbios", "type=1,serial=ds=nocloud",
		"-display", "none",
		"-serial", "file:"+opts.SerialLogPath,
		"-no-reboot",
	)
}

func detectKVM(path string) bool {
	device, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return false
	}
	_ = device.Close()
	return true
}

func freeTCPPort() (int, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, fmt.Errorf("select free localhost TCP port: %w", err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	if err := listener.Close(); err != nil {
		return 0, fmt.Errorf("release selected localhost TCP port: %w", err)
	}
	return port, nil
}
