package runner

import (
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
)

const maxSSHPortPickAttempts = 128

// hostForwardEntry is one parsed hostfwd rule in the form
// proto:127.0.0.1:hostPort-:guestPort.
type hostForwardEntry struct {
	proto     string
	hostPort  int
	guestPort int
}

func parseHostForward(forward string) (hostForwardEntry, error) {
	proto, rest, ok := strings.Cut(forward, ":")
	if !ok || (proto != "tcp" && proto != "udp") {
		return hostForwardEntry{}, fmt.Errorf("invalid host forward %q", forward)
	}
	rest, ok = strings.CutPrefix(rest, "127.0.0.1:")
	if !ok {
		return hostForwardEntry{}, fmt.Errorf("invalid host forward %q", forward)
	}
	hostText, guestText, ok := strings.Cut(rest, "-:")
	if !ok {
		return hostForwardEntry{}, fmt.Errorf("invalid host forward %q", forward)
	}
	hostPort, err := strconv.Atoi(hostText)
	if err != nil || hostPort < 1 || hostPort > 65535 {
		return hostForwardEntry{}, fmt.Errorf("invalid host forward %q", forward)
	}
	guestPort, err := strconv.Atoi(guestText)
	if err != nil || guestPort < 1 || guestPort > 65535 {
		return hostForwardEntry{}, fmt.Errorf("invalid host forward %q", forward)
	}
	return hostForwardEntry{proto: proto, hostPort: hostPort, guestPort: guestPort}, nil
}

// ValidateHostForwardPorts asserts that QEMU will never receive a netdev with
// a repeated host port. The SSH forward and every extra forward must use
// distinct localhost port numbers. The only permitted repeat is the declared
// dual-protocol guest port, where tcp and udp of the same guest port share one
// host port by design.
func ValidateHostForwardPorts(sshPort int, forwards []string) error {
	if sshPort < 0 || sshPort > 65535 {
		return fmt.Errorf("invalid SSH host port %d", sshPort)
	}
	type usage struct {
		proto string
		guest int
	}
	byHostPort := make(map[int]usage, len(forwards)+1)
	if sshPort != 0 {
		byHostPort[sshPort] = usage{proto: "tcp", guest: 22}
	}
	seenRules := make(map[string]struct{}, len(forwards))
	for _, forward := range forwards {
		entry, err := parseHostForward(forward)
		if err != nil {
			return err
		}
		ruleKey := entry.proto + ":" + strconv.Itoa(entry.hostPort) + "->" + strconv.Itoa(entry.guestPort)
		if _, duplicate := seenRules[ruleKey]; duplicate {
			return fmt.Errorf("duplicate host forward rule %q", forward)
		}
		seenRules[ruleKey] = struct{}{}
		if existing, used := byHostPort[entry.hostPort]; used {
			if existing.guest == entry.guestPort && existing.proto != entry.proto {
				continue
			}
			return fmt.Errorf("duplicate host port %d in host forwards %v", entry.hostPort, forwards)
		}
		byHostPort[entry.hostPort] = usage{proto: entry.proto, guest: entry.guestPort}
	}
	return nil
}

// tcpPortPicker returns a free localhost TCP port with a listener still open
// on it, so the kernel cannot hand the same port to another pick until the
// listener is closed.
type tcpPortPicker func() (int, io.Closer, error)

var tcpPortPickerFn tcpPortPicker = listenFreeTCPPort

func listenFreeTCPPort() (int, io.Closer, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, nil, fmt.Errorf("select free localhost TCP port: %w", err)
	}
	return listener.Addr().(*net.TCPAddr).Port, listener, nil
}

// allocateSSHPort selects an SSH host port that does not collide with any host
// port already used by extra forwards, retrying discarded picks. The returned
// listener must stay open until QEMU starts.
func allocateSSHPort(extraForwards []string) (int, io.Closer, error) {
	used := make(map[int]struct{}, len(extraForwards))
	for _, forward := range extraForwards {
		entry, err := parseHostForward(forward)
		if err != nil {
			return 0, nil, err
		}
		used[entry.hostPort] = struct{}{}
	}
	for attempt := 0; attempt < maxSSHPortPickAttempts; attempt++ {
		port, closer, err := tcpPortPickerFn()
		if err != nil {
			return 0, nil, err
		}
		if port < 1 || port > 65535 {
			if closer != nil {
				_ = closer.Close()
			}
			return 0, nil, fmt.Errorf("TCP port picker returned invalid port %d", port)
		}
		if _, taken := used[port]; taken {
			if closer != nil {
				_ = closer.Close()
			}
			continue
		}
		return port, closer, nil
	}
	return 0, nil, fmt.Errorf("select free localhost TCP port: no unused port after %d attempts", maxSSHPortPickAttempts)
}
