package pipeline

import (
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"testing"

	"github.com/whoisaliaga/vmforge/internal/runner"
	"github.com/whoisaliaga/vmforge/internal/spec"
	"github.com/whoisaliaga/vmforge/internal/verify"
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
	wantCount := len(input.Firewall.Allow) + len(verify.DefaultDenyProbePorts)
	if len(forwards) != wantCount {
		t.Fatalf("forward count = %d, want one per allow rule plus every default-deny candidate (%d)", len(forwards), wantCount)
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
	declared := map[int]bool{22: true, 53: true, 443: true}
	for i, port := range verify.DefaultDenyProbePorts {
		if port == 32768 || port >= 32768 || port < 1024 {
			t.Errorf("deny-probe candidate = %d, want outside registered and ephemeral ranges", port)
		}
		if declared[port] {
			t.Errorf("deny-probe candidate %d collides with a declared port", port)
		}
		forward := forwards[len(input.Firewall.Allow)+i]
		if !strings.HasPrefix(forward, "tcp:127.0.0.1:") || !strings.HasSuffix(forward, fmt.Sprintf("-:%d", port)) {
			t.Errorf("deny-probe forward[%d] = %q, want TCP candidate port %d", i, forward, port)
		}
		if hostForwards[port] == 0 {
			t.Errorf("deny-probe guest port %d is missing from host forward map", port)
		}
	}
}

func TestComputeHostForwardsSkipsDeclaredDenyPortAndSharesDualProtocolPort(t *testing.T) {
	declaredCandidate := verify.DefaultDenyProbePorts[0]
	input := spec.VMSpec{Firewall: spec.Firewall{Allow: []spec.FirewallRule{
		{Port: declaredCandidate, Proto: "udp"},
		{Port: 8080, Proto: "tcp"},
		{Port: 8080, Proto: "udp"},
	}}}
	forwards, hostForwards, err := computeHostForwards(input)
	if err != nil {
		t.Fatalf("computeHostForwards() error = %v", err)
	}
	wantCandidates := len(verify.DefaultDenyProbePorts) - 1
	wantCount := len(input.Firewall.Allow) + wantCandidates
	if len(forwards) != wantCount {
		t.Fatalf("forward count = %d, want %d (probe skips declared candidate %d)", len(forwards), wantCount, declaredCandidate)
	}
	for _, forward := range forwards[len(input.Firewall.Allow):] {
		if strings.HasSuffix(forward, fmt.Sprintf("-:%d", declaredCandidate)) {
			t.Fatalf("deny probe did not skip declared guest port %d: %q", declaredCandidate, forwards)
		}
		if !strings.HasPrefix(forward, "tcp:") {
			t.Fatalf("deny-probe forward %q is not TCP", forward)
		}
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
	wantEntries := len(input.Firewall.Allow) + len(verify.DefaultDenyProbePorts)
	for node := 0; node < 3; node++ {
		forwards, hostForwards, err := computeHostForwardsWithUsed(input, used)
		if err != nil {
			t.Fatalf("node %d computeHostForwardsWithUsed() error = %v", node, err)
		}
		if len(forwards) != wantEntries || len(hostForwards) != wantEntries {
			t.Fatalf("node %d forwards/map = %d/%d, want %d/%d", node, len(forwards), len(hostForwards), wantEntries, wantEntries)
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
	if len(forwards) != len(verify.DefaultDenyProbePorts) || len(hostForwards) != len(verify.DefaultDenyProbePorts) {
		t.Fatalf("forwards = %q, map = %v; want only default-deny candidates", forwards, hostForwards)
	}
	for _, port := range verify.DefaultDenyProbePorts {
		if hostForwards[port] == 0 {
			t.Errorf("deny-probe guest port %d is missing from host forward map", port)
		}
	}
}

// k3sLabForwardSpecs returns the firewall rules of the lab-k3s topology: one
// server node and two agent nodes.
func k3sLabForwardSpecs() []spec.VMSpec {
	server := spec.VMSpec{Firewall: spec.Firewall{Allow: []spec.FirewallRule{
		{Port: 22, Proto: "tcp"},
		{Port: 6443, Proto: "tcp"},
		{Port: 10250, Proto: "tcp"},
		{Port: 8472, Proto: "udp"},
	}}}
	agent := spec.VMSpec{Firewall: spec.Firewall{Allow: []spec.FirewallRule{
		{Port: 22, Proto: "tcp"},
		{Port: 10250, Proto: "tcp"},
		{Port: 8472, Proto: "udp"},
	}}}
	return []spec.VMSpec{server, agent, agent}
}

func forwardHostPort(t *testing.T, forward string) (string, int, int) {
	t.Helper()
	proto, rest, ok := strings.Cut(forward, ":127.0.0.1:")
	if !ok {
		t.Fatalf("forward %q does not match proto:127.0.0.1:host-guest", forward)
	}
	hostText, guestText, ok := strings.Cut(rest, "-:")
	if !ok {
		t.Fatalf("forward %q does not contain host-guest ports", forward)
	}
	hostPort, err := strconv.Atoi(hostText)
	if err != nil {
		t.Fatalf("forward %q host port: %v", forward, err)
	}
	guestPort, err := strconv.Atoi(guestText)
	if err != nil {
		t.Fatalf("forward %q guest port: %v", forward, err)
	}
	return proto, hostPort, guestPort
}

// assertNoRepeatedHostPorts checks the SSH port plus every forward for repeated
// host port numbers. The only permitted repeat is the documented dual-protocol
// guest port (tcp and udp of the same guest port share one host port).
func assertNoRepeatedHostPorts(t *testing.T, sshPort int, forwards []string) {
	t.Helper()
	byPort := make(map[int]struct {
		proto string
		guest int
	})
	check := func(label, proto string, hostPort, guestPort int) {
		if existing, ok := byPort[hostPort]; ok {
			if existing.guest == guestPort && existing.proto != proto && guestPort != 22 {
				return
			}
			t.Errorf("%s repeats host port %d (%s guest %d already used by %s guest %d) in %v",
				label, hostPort, proto, guestPort, existing.proto, existing.guest, forwards)
			return
		}
		byPort[hostPort] = struct {
			proto string
			guest int
		}{proto: proto, guest: guestPort}
	}
	if sshPort != 0 {
		check("ssh port", "tcp", sshPort, 22)
	}
	for _, forward := range forwards {
		proto, hostPort, guestPort := forwardHostPort(t, forward)
		check("forward", proto, hostPort, guestPort)
	}
}

func TestHostPortAllocatorRetriesInjectedDuplicateAndEmitsUniqueForwards(t *testing.T) {
	previousPicker := hostPortPickerFn
	t.Cleanup(func() { hostPortPickerFn = previousPicker })
	calls := 0
	// Every accepted port is returned twice in a row: the allocator must detect
	// the duplicate, discard the probe listener, and retry.
	hostPortPickerFn = func(proto string) (int, io.Closer, error) {
		port := 41000 + calls/2
		calls++
		return port, io.NopCloser(strings.NewReader("")), nil
	}

	allocator := newHostPortAllocator()
	used := make(map[int]bool)
	for node, input := range k3sLabForwardSpecs() {
		sshPort, forwards, hostForwards, err := allocateForwardSet(input, allocator)
		if err != nil {
			t.Fatalf("node %d allocateForwardSet() error = %v", node, err)
		}
		if len(forwards) != len(input.Firewall.Allow)+len(verify.DefaultDenyProbePorts) {
			t.Fatalf("node %d forward count = %d, want %d", node, len(forwards), len(input.Firewall.Allow)+len(verify.DefaultDenyProbePorts))
		}
		assertNoRepeatedHostPorts(t, sshPort, forwards)
		for _, hostPort := range hostForwards {
			if used[hostPort] {
				t.Errorf("node %d host forward %d already used by a previous node", node, hostPort)
			}
			used[hostPort] = true
		}
		if err := runner.ValidateHostForwardPorts(sshPort, forwards); err != nil {
			t.Errorf("node %d runner.ValidateHostForwardPorts() error = %v", node, err)
		}
	}
	allocations := 0
	for _, input := range k3sLabForwardSpecs() {
		allocations += 1 + len(input.Firewall.Allow) + len(verify.DefaultDenyProbePorts)
	}
	if calls <= allocations {
		t.Errorf("picker calls = %d, want more than %d allocations so the duplicate retry was exercised", calls, allocations)
	}
	if err := allocator.release(); err != nil {
		t.Fatalf("allocator.release() error = %v", err)
	}
}

func TestHostPortAllocatorHoldsPickedListenersUntilRelease(t *testing.T) {
	allocator := newHostPortAllocator()
	_, forwards, hostForwards, err := allocateForwardSet(k3sLabForwardSpecs()[1], allocator)
	if err != nil {
		t.Fatalf("allocateForwardSet() error = %v", err)
	}
	var tcpHostPort int
	for _, forward := range forwards {
		proto, hostPort, _ := forwardHostPort(t, forward)
		if proto == "tcp" {
			tcpHostPort = hostPort
			break
		}
	}
	if tcpHostPort == 0 {
		t.Fatal("no TCP forward allocated")
	}
	if _, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", tcpHostPort)); err == nil {
		t.Fatalf("TCP host port %d was still free while the allocator held it", tcpHostPort)
	}
	if err := allocator.release(); err != nil {
		t.Fatalf("allocator.release() error = %v", err)
	}
	listener, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", tcpHostPort))
	if err != nil {
		t.Fatalf("TCP host port %d not released after allocator.release(): %v", tcpHostPort, err)
	}
	if err := listener.Close(); err != nil {
		t.Fatalf("close probe listener: %v", err)
	}
	_ = hostForwards
}

func TestHostPortAllocationStressHasNoDuplicateHostPorts(t *testing.T) {
	const iterations = 2000
	for iteration := 0; iteration < iterations; iteration++ {
		allocator := newHostPortAllocator()
		buildPorts := make(map[int]string)
		for node, input := range k3sLabForwardSpecs() {
			sshPort, forwards, _, err := allocateForwardSet(input, allocator)
			if err != nil {
				t.Fatalf("iteration %d node %d allocateForwardSet() error = %v", iteration, node, err)
			}
			assertNoRepeatedHostPorts(t, sshPort, forwards)
			if previous, dup := buildPorts[sshPort]; dup {
				t.Fatalf("iteration %d node %d repeated ssh port %d (already %s)", iteration, node, sshPort, previous)
			}
			buildPorts[sshPort] = "ssh"
			for _, forward := range forwards {
				proto, hostPort, _ := forwardHostPort(t, forward)
				if previous, dup := buildPorts[hostPort]; dup {
					t.Fatalf("iteration %d repeated host port %d (%s then %s/%d) in %v", iteration, hostPort, previous, proto, hostPort, forwards)
				}
				buildPorts[hostPort] = proto
			}
			if err := runner.ValidateHostForwardPorts(sshPort, forwards); err != nil {
				t.Fatalf("iteration %d node %d ValidateHostForwardPorts() error = %v", iteration, node, err)
			}
		}
		if err := allocator.release(); err != nil {
			t.Fatalf("iteration %d allocator.release() error = %v", iteration, err)
		}
	}
}
