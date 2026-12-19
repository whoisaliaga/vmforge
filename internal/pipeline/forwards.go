package pipeline

import (
	"fmt"
	"net"
	"strconv"

	"github.com/judainho/vmforge/internal/spec"
)

// ComputeHostForwards allocates localhost forwards for every declared port and
// the unused ephemeral port required by the default-deny probe.
func ComputeHostForwards(input spec.VMSpec) ([]string, map[int]int, error) {
	return computeHostForwards(input)
}

func computeHostForwards(input spec.VMSpec) ([]string, map[int]int, error) {
	return computeHostForwardsWithUsed(input, nil)
}

// computeHostForwardsWithUsed allocates forwards for one node while avoiding
// host ports already present in sharedUsed when provided. The shared map is
// updated with every allocated host port under both protocols so sibling nodes
// in a topology never claim the same localhost port.
func computeHostForwardsWithUsed(input spec.VMSpec, sharedUsed map[string]struct{}) ([]string, map[int]int, error) {
	rules := input.Firewall.Allow
	forwards := make([]string, 0, len(rules)+1)
	hostForwards := make(map[int]int, len(rules)+1)
	usedHostPorts := sharedUsed
	if usedHostPorts == nil {
		usedHostPorts = make(map[string]struct{}, len(rules)+1)
	}
	declaredGuestPorts := make(map[int]struct{}, len(rules))

	for _, rule := range rules {
		declaredGuestPorts[rule.Port] = struct{}{}
		hostPort, exists := hostForwards[rule.Port]
		if !exists {
			var err error
			hostPort, err = allocateHostPort(rule.Proto, usedHostPorts)
			if err != nil {
				return nil, nil, err
			}
			hostForwards[rule.Port] = hostPort
		}
		usedHostPorts[rule.Proto+"/"+strconv.Itoa(hostPort)] = struct{}{}
		forwards = append(forwards, formatHostForward(rule.Proto, hostPort, rule.Port))
	}

	denyPort := 32768
	for {
		if _, used := declaredGuestPorts[denyPort]; !used {
			break
		}
		denyPort++
		if denyPort > 65535 {
			return nil, nil, fmt.Errorf("no unused guest port is available for the default-deny probe")
		}
	}
	hostPort, err := allocateHostPort("tcp", usedHostPorts)
	if err != nil {
		return nil, nil, err
	}
	hostForwards[denyPort] = hostPort
	forwards = append(forwards, formatHostForward("tcp", hostPort, denyPort))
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

func allocateHostPort(proto string, used map[string]struct{}) (int, error) {
	for {
		port, err := freeHostPort(proto)
		if err != nil {
			return 0, err
		}
		id := proto + "/" + strconv.Itoa(port)
		if _, exists := used[id]; exists {
			continue
		}
		used[id] = struct{}{}
		return port, nil
	}
}

func freeHostPort(proto string) (int, error) {
	switch proto {
	case "tcp":
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return 0, fmt.Errorf("select free localhost TCP port: %w", err)
		}
		port := listener.Addr().(*net.TCPAddr).Port
		if err := listener.Close(); err != nil {
			return 0, fmt.Errorf("release selected localhost TCP port: %w", err)
		}
		return port, nil
	case "udp":
		connection, err := net.ListenPacket("udp", "127.0.0.1:0")
		if err != nil {
			return 0, fmt.Errorf("select free localhost UDP port: %w", err)
		}
		port := connection.LocalAddr().(*net.UDPAddr).Port
		if err := connection.Close(); err != nil {
			return 0, fmt.Errorf("release selected localhost UDP port: %w", err)
		}
		return port, nil
	default:
		return 0, fmt.Errorf("unsupported host forward protocol %q", proto)
	}
}

func formatHostForward(proto string, hostPort, guestPort int) string {
	return fmt.Sprintf("%s:127.0.0.1:%d-:%d", proto, hostPort, guestPort)
}
