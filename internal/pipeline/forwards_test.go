package pipeline

import (
	"fmt"
	"strings"
	"testing"

	"github.com/judainho/vmforge/internal/spec"
)

func TestComputeHostForwards(t *testing.T) {
	input := spec.VMSpec{Firewall: spec.Firewall{Allow: []spec.FirewallRule{
		{Port: 22, Proto: "tcp"},
		{Port: 53, Proto: "udp"},
		{Port: 443, Proto: "tcp"},
	}}}
	forwards, hostForwards, err := computeHostForwards(input)
	if err != nil {
		t.Fatalf("computeHostForwards() error = %v", err)
	}
	if len(forwards) != len(input.Firewall.Allow)+1 {
		t.Fatalf("forward count = %d, want one per allow rule plus deny probe", len(forwards))
	}
	for i, rule := range input.Firewall.Allow {
		hostPort, ok := hostForwards[rule.Port]
		if !ok || hostPort < 1 || hostPort > 65535 {
			t.Errorf("host forward for guest port %d = %d, %v", rule.Port, hostPort, ok)
			continue
		}
		want := fmt.Sprintf("%s:127.0.0.1:%d-:%d", rule.Proto, hostPort, rule.Port)
		if forwards[i] != want {
			t.Errorf("forward[%d] = %q, want %q", i, forwards[i], want)
		}
	}
	denyForward := forwards[len(forwards)-1]
	if !strings.HasPrefix(denyForward, "tcp:127.0.0.1:") || !strings.HasSuffix(denyForward, "-:32768") {
		t.Errorf("deny-probe forward = %q, want TCP guest port 32768", denyForward)
	}
	if hostForwards[32768] == 0 {
		t.Error("deny-probe guest port is missing from host forward map")
	}
}

func TestComputeHostForwardsSkipsDeclaredDenyPortAndSharesDualProtocolPort(t *testing.T) {
	input := spec.VMSpec{Firewall: spec.Firewall{Allow: []spec.FirewallRule{
		{Port: 32768, Proto: "udp"},
		{Port: 8080, Proto: "tcp"},
		{Port: 8080, Proto: "udp"},
	}}}
	forwards, hostForwards, err := computeHostForwards(input)
	if err != nil {
		t.Fatalf("computeHostForwards() error = %v", err)
	}
	if len(forwards) != 4 || !strings.HasSuffix(forwards[3], "-:32769") {
		t.Fatalf("deny probe did not skip declared guest port: %q", forwards)
	}
	if hostForwards[8080] == 0 {
		t.Fatal("dual-protocol guest port has no host forward")
	}
	wantTCP := fmt.Sprintf("tcp:127.0.0.1:%d-:8080", hostForwards[8080])
	wantUDP := fmt.Sprintf("udp:127.0.0.1:%d-:8080", hostForwards[8080])
	if forwards[1] != wantTCP || forwards[2] != wantUDP {
		t.Errorf("dual-protocol forwards = %q, %q; want %q, %q", forwards[1], forwards[2], wantTCP, wantUDP)
	}
}

func TestComputeHostForwardsWithUsedAcrossNodesDoesNotClash(t *testing.T) {
	input := spec.VMSpec{Firewall: spec.Firewall{Allow: []spec.FirewallRule{
		{Port: 22, Proto: "tcp"},
		{Port: 9100, Proto: "tcp"},
		{Port: 53, Proto: "udp"},
	}}}
	used := make(map[string]struct{})
	allHostPorts := make(map[int]int)
	for node := 0; node < 3; node++ {
		forwards, hostForwards, err := computeHostForwardsWithUsed(input, used)
		if err != nil {
			t.Fatalf("node %d computeHostForwardsWithUsed() error = %v", node, err)
		}
		if len(forwards) != 4 || len(hostForwards) != 4 {
			t.Fatalf("node %d forwards/map = %d/%d, want 4/4", node, len(forwards), len(hostForwards))
		}
		reserveForwardPorts(used, hostForwards)
		for guestPort, hostPort := range hostForwards {
			if previous, exists := allHostPorts[hostPort]; exists {
				t.Errorf("node %d guest port %d reused host port %d already allocated to node %d", node, guestPort, hostPort, previous)
				continue
			}
			allHostPorts[hostPort] = node
		}
	}
}

func TestComputeHostForwardsWithoutAllowRules(t *testing.T) {
	forwards, hostForwards, err := computeHostForwards(spec.VMSpec{})
	if err != nil {
		t.Fatal(err)
	}
	if len(forwards) != 1 || hostForwards[32768] == 0 {
		t.Fatalf("forwards = %q, map = %v; want only default-deny probe", forwards, hostForwards)
	}
}
