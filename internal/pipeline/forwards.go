package pipeline

import (
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"

	"github.com/whoisaliaga/vmforge/internal/runner"
	"github.com/whoisaliaga/vmforge/internal/spec"
	"github.com/whoisaliaga/vmforge/internal/verify"
)

const maxHostPortPickAttempts = 128

// ComputeHostForwards allocates localhost forwards for every declared port and
// the unused non-ephemeral candidate ports required by the default-deny probe.
func ComputeHostForwards(input spec.VMSpec) ([]string, map[int]int, error) {
	return computeHostForwards(input)
}

func computeHostForwards(input spec.VMSpec) ([]string, map[int]int, error) {
	return computeHostForwardsWithUsed(input, nil)
}

// hostPortPicker returns a free localhost port with its probe listener still
// open, so the kernel cannot hand the same number to another allocation until
// that listener is released.
type hostPortPicker func(proto string) (int, io.Closer, error)

var hostPortPickerFn hostPortPicker = listenHostPort

func listenHostPort(proto string) (int, io.Closer, error) {
	switch proto {
	case "tcp":
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return 0, nil, fmt.Errorf("select free localhost TCP port: %w", err)
		}
		return listener.Addr().(*net.TCPAddr).Port, listener, nil
	case "udp":
		connection, err := net.ListenPacket("udp", "127.0.0.1:0")
		if err != nil {
			return 0, nil, fmt.Errorf("select free localhost UDP port: %w", err)
		}
		return connection.LocalAddr().(*net.UDPAddr).Port, connection, nil
	default:
		return 0, nil, fmt.Errorf("unsupported host forward protocol %q", proto)
	}
}

// hostPortAllocator selects host ports for one build while holding every probe
// listener open until release. Every allocated number is recorded under both
// tcp and udp, so no number is handed out twice across nodes or protocols; a
// pick that repeats an already used number is discarded and retried.
type hostPortAllocator struct {
	used map[string]struct{}
	held []io.Closer
	pick hostPortPicker
}

func newHostPortAllocator() *hostPortAllocator {
	return newHostPortAllocatorWithUsed(nil)
}

func newHostPortAllocatorWithUsed(used map[string]struct{}) *hostPortAllocator {
	if used == nil {
		used = make(map[string]struct{})
	}
	return &hostPortAllocator{used: used, pick: hostPortPickerFn}
}

// release closes every probe listener held by the allocator. It is idempotent.
func (a *hostPortAllocator) release() error {
	var errs []error
	for _, closer := range a.held {
		if err := closer.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	a.held = nil
	return errors.Join(errs...)
}

func (a *hostPortAllocator) allocate(proto string) (int, error) {
	other, hasOther := otherHostProtocol(proto)
	for attempt := 0; attempt < maxHostPortPickAttempts; attempt++ {
		port, closer, err := a.pick(proto)
		if err != nil {
			return 0, err
		}
		if port < 1 || port > 65535 {
			if closer != nil {
				_ = closer.Close()
			}
			return 0, fmt.Errorf("host port picker returned invalid port %d", port)
		}
		if a.isUsed(proto, port) || (hasOther && a.isUsed(other, port)) {
			if closer != nil {
				_ = closer.Close()
			}
			continue
		}
		a.used[hostPortKey(proto, port)] = struct{}{}
		if hasOther {
			a.used[hostPortKey(other, port)] = struct{}{}
		}
		if closer != nil {
			a.held = append(a.held, closer)
		}
		return port, nil
	}
	return 0, fmt.Errorf("select free localhost %s port: no unused port after %d attempts", proto, maxHostPortPickAttempts)
}

func (a *hostPortAllocator) isUsed(proto string, port int) bool {
	_, used := a.used[hostPortKey(proto, port)]
	return used
}

func hostPortKey(proto string, port int) string {
	return proto + "/" + strconv.Itoa(port)
}

func otherHostProtocol(proto string) (string, bool) {
	switch proto {
	case "tcp":
		return "udp", true
	case "udp":
		return "tcp", true
	default:
		return "", false
	}
}

// allocateForwardSet allocates the SSH port and every declared and probe host
// forward of one node from a shared allocator, so all ports of a build stay
// reserved and unique until release.
func allocateForwardSet(input spec.VMSpec, a *hostPortAllocator) (int, []string, map[int]int, error) {
	sshPort, err := a.allocate("tcp")
	if err != nil {
		return 0, nil, nil, err
	}
	forwards, hostForwards, err := computeHostForwardsWithAllocator(input, a, sshPort)
	if err != nil {
		return 0, nil, nil, err
	}
	return sshPort, forwards, hostForwards, nil
}

// computeHostForwardsWithUsed allocates forwards for one node while avoiding
// host ports already present in sharedUsed when provided. The shared map is
// updated with every allocated host port under both protocols so sibling nodes
// in a topology never claim the same localhost port. Probe listeners are held
// until this call returns.
func computeHostForwardsWithUsed(input spec.VMSpec, sharedUsed map[string]struct{}) ([]string, map[int]int, error) {
	allocator := newHostPortAllocatorWithUsed(sharedUsed)
	forwards, hostForwards, err := computeHostForwardsWithAllocator(input, allocator, 0)
	releaseErr := allocator.release()
	if err != nil {
		return nil, nil, err
	}
	if releaseErr != nil {
		return nil, nil, fmt.Errorf("release host port probes: %w", releaseErr)
	}
	return forwards, hostForwards, nil
}

// computeHostForwardsWithAllocator allocates forwards for one node from the
// allocator and fails loudly if the resulting QEMU forwards plus sshPort would
// repeat a host port.
func computeHostForwardsWithAllocator(input spec.VMSpec, allocator *hostPortAllocator, sshPort int) ([]string, map[int]int, error) {
	rules := input.Firewall.Allow
	forwards := make([]string, 0, len(rules)+len(verify.DefaultDenyProbePorts))
	hostForwards := make(map[int]int, len(rules)+len(verify.DefaultDenyProbePorts))
	declaredGuestPorts := make(map[int]struct{}, len(rules))

	for _, rule := range rules {
		declaredGuestPorts[rule.Port] = struct{}{}
		hostPort, exists := hostForwards[rule.Port]
		if !exists {
			var err error
			hostPort, err = allocator.allocate(rule.Proto)
			if err != nil {
				return nil, nil, err
			}
			hostForwards[rule.Port] = hostPort
		}
		forwards = append(forwards, formatHostForward(rule.Proto, hostPort, rule.Port))
	}

	allocatedProbePort := false
	for _, denyPort := range verify.DefaultDenyProbePorts {
		if _, used := declaredGuestPorts[denyPort]; used {
			continue
		}
		hostPort, err := allocator.allocate("tcp")
		if err != nil {
			return nil, nil, err
		}
		hostForwards[denyPort] = hostPort
		forwards = append(forwards, formatHostForward("tcp", hostPort, denyPort))
		allocatedProbePort = true
	}
	if !allocatedProbePort {
		return nil, nil, fmt.Errorf("no unused guest port is available for the default-deny probe")
	}
	if err := runner.ValidateHostForwardPorts(sshPort, forwards); err != nil {
		return nil, nil, fmt.Errorf("duplicate host forward port: %w", err)
	}
	return forwards, hostForwards, nil
}

// reserveForwardPorts records every host port allocated for a node under both
// protocols in the shared map used while preparing sibling topology nodes.
func reserveForwardPorts(used map[string]struct{}, hostForwards map[int]int) {
	for _, hostPort := range hostForwards {
		used["tcp/"+strconv.Itoa(hostPort)] = struct{}{}
		used["udp/"+strconv.Itoa(hostPort)] = struct{}{}
	}
}

func formatHostForward(proto string, hostPort, guestPort int) string {
	return fmt.Sprintf("%s:127.0.0.1:%d-:%d", proto, hostPort, guestPort)
}
