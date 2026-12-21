package network_test

import (
	"fmt"
	"net"
	"os"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/whoisaliaga/vmforge/internal/network"
)

const (
	macA         = "02:00:00:00:00:01"
	macB         = "02:00:00:00:00:02"
	macC         = "02:00:00:00:00:03"
	macBroadcast = "ff:ff:ff:ff:ff:ff"
	macMulticast = "01:00:5e:00:00:01"
	macUnknown   = "02:00:00:00:00:99"
	receiveWait  = 250 * time.Millisecond
)

type endpointPorts struct {
	endpoint  string
	localPort int
	hubPort   int
}

func parseEndpoint(t *testing.T, endpoint string) endpointPorts {
	t.Helper()
	const (
		localPrefix  = "local.port="
		remotePrefix = "remote.port="
	)
	if !strings.HasPrefix(endpoint, "dgram,local.type=inet,local.host=127.0.0.1,") {
		t.Fatalf("endpoint %q does not start with the loopback dgram spec", endpoint)
	}
	if !strings.Contains(endpoint, ",remote.type=inet,remote.host=127.0.0.1,") {
		t.Fatalf("endpoint %q does not use a loopback remote", endpoint)
	}
	if strings.Contains(endpoint, "id=") {
		t.Fatalf("endpoint %q must not include id=", endpoint)
	}
	localIndex := strings.Index(endpoint, localPrefix)
	remoteIndex := strings.Index(endpoint, remotePrefix)
	if localIndex < 0 || remoteIndex < 0 {
		t.Fatalf("endpoint %q is missing local.port or remote.port", endpoint)
	}
	localPort, err := strconv.Atoi(endpoint[localIndex+len(localPrefix) : localIndex+len(localPrefix)+5])
	if err != nil {
		t.Fatalf("parse local.port from %q: %v", endpoint, err)
	}
	rest := endpoint[remoteIndex+len(remotePrefix):]
	if comma := strings.IndexByte(rest, ','); comma >= 0 {
		rest = rest[:comma]
	}
	hubPort, err := strconv.Atoi(rest)
	if err != nil {
		t.Fatalf("parse remote.port from %q: %v", endpoint, err)
	}
	return endpointPorts{endpoint: endpoint, localPort: localPort, hubPort: hubPort}
}

func endpointAt(t *testing.T, sw *network.Switch, index int) endpointPorts {
	t.Helper()
	endpoint, err := sw.Endpoint(index)
	if err != nil {
		t.Fatalf("Endpoint(%d) error = %v", index, err)
	}
	return parseEndpoint(t, endpoint)
}

type fakeNode struct {
	t    *testing.T
	conn *net.UDPConn
	hub  *net.UDPAddr
}

func newFakeNode(t *testing.T, sw *network.Switch, index int) *fakeNode {
	t.Helper()
	ports := endpointAt(t, sw, index)
	conn, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: ports.localPort})
	if err != nil {
		t.Fatalf("bind fake node %d on reserved port %d: %v", index, ports.localPort, err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return &fakeNode{
		t:    t,
		conn: conn,
		hub:  &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: ports.hubPort},
	}
}

func macBytes(t *testing.T, value string) []byte {
	t.Helper()
	mac, err := net.ParseMAC(value)
	if err != nil {
		t.Fatalf("ParseMAC(%q) error = %v", value, err)
	}
	if len(mac) != 6 {
		t.Fatalf("ParseMAC(%q) length = %d, want 6", value, len(mac))
	}
	return mac
}

func ethernetFrame(t *testing.T, dst, src string, payloadLen int) []byte {
	t.Helper()
	frame := make([]byte, 12+2+payloadLen)
	copy(frame[0:6], macBytes(t, dst))
	copy(frame[6:12], macBytes(t, src))
	frame[12] = 0x08
	frame[13] = 0x00
	for i := 14; i < len(frame); i++ {
		frame[i] = byte(i)
	}
	return frame
}

func (n *fakeNode) send(frame []byte) {
	n.t.Helper()
	if _, err := n.conn.WriteToUDP(frame, n.hub); err != nil {
		n.t.Fatalf("fake node send error = %v", err)
	}
}

func (n *fakeNode) receive() []byte {
	n.t.Helper()
	buf := make([]byte, 65535)
	if err := n.conn.SetReadDeadline(time.Now().Add(receiveWait)); err != nil {
		n.t.Fatalf("set read deadline: %v", err)
	}
	count, _, err := n.conn.ReadFromUDP(buf)
	if err != nil {
		if timeout, ok := err.(net.Error); ok && timeout.Timeout() {
			return nil
		}
		n.t.Fatalf("fake node receive error = %v", err)
	}
	return append([]byte(nil), buf[:count]...)
}

func (n *fakeNode) expectFrame(dst, src string) {
	n.t.Helper()
	got := n.receive()
	if got == nil {
		n.t.Fatalf("expected a frame from %s to %s, received nothing", src, dst)
	}
	if len(got) < 14 {
		n.t.Fatalf("received short frame of %d bytes", len(got))
	}
	if fmt.Sprintf("%x", got[0:6]) != fmt.Sprintf("%x", macBytes(n.t, dst)) {
		n.t.Fatalf("received frame dst = %x, want %s", got[0:6], dst)
	}
	if fmt.Sprintf("%x", got[6:12]) != fmt.Sprintf("%x", macBytes(n.t, src)) {
		n.t.Fatalf("received frame src = %x, want %s", got[6:12], src)
	}
}

func (n *fakeNode) expectNothing() {
	n.t.Helper()
	if got := n.receive(); got != nil {
		n.t.Fatalf("expected no frame, received %d bytes: %x", len(got), got)
	}
}

func waitForDropped(t *testing.T, sw *network.Switch, want uint64) network.Stats {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for {
		stats := sw.Stats()
		if stats.Dropped >= want || time.Now().After(deadline) {
			return stats
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestNewSwitchAndEndpointFormat(t *testing.T) {
	if _, err := network.NewSwitch(0); err == nil {
		t.Fatal("NewSwitch(0) error = nil, want error")
	}
	sw, err := network.NewSwitch(2)
	if err != nil {
		t.Fatalf("NewSwitch(2) error = %v", err)
	}
	t.Cleanup(func() { _ = sw.Close() })

	first := endpointAt(t, sw, 0)
	second := endpointAt(t, sw, 1)
	if first.localPort == second.localPort {
		t.Fatalf("two endpoints share local port %d", first.localPort)
	}
	if first.hubPort != second.hubPort {
		t.Fatalf("endpoints use different hub ports: %d and %d", first.hubPort, second.hubPort)
	}
	if first.hubPort == second.localPort || first.hubPort == first.localPort {
		t.Fatalf("hub port %d collides with endpoint local ports", first.hubPort)
	}
	again, err := sw.Endpoint(0)
	if err != nil {
		t.Fatalf("second Endpoint(0) error = %v", err)
	}
	if again != first.endpoint {
		t.Fatalf("Endpoint(0) changed from %q to %q", first.endpoint, again)
	}
	if _, err := sw.Endpoint(2); err == nil {
		t.Fatal("Endpoint(out of range) error = nil, want error")
	}
	if _, err := sw.Endpoint(-1); err == nil {
		t.Fatal("Endpoint(negative) error = nil, want error")
	}
}

func TestSwitchLearning(t *testing.T) {
	sw, err := network.NewSwitch(3)
	if err != nil {
		t.Fatalf("NewSwitch(3) error = %v", err)
	}
	t.Cleanup(func() { _ = sw.Close() })
	nodes := []*fakeNode{
		newFakeNode(t, sw, 0),
		newFakeNode(t, sw, 1),
		newFakeNode(t, sw, 2),
	}

	// Node 1 announces MAC B with a broadcast so the switch learns its port.
	nodes[1].send(ethernetFrame(t, macBroadcast, macB, 32))
	nodes[0].expectFrame(macBroadcast, macB)
	nodes[2].expectFrame(macBroadcast, macB)
	nodes[1].expectNothing()

	// Node 0 sends a known unicast to MAC B: only node 1 must receive it.
	nodes[0].send(ethernetFrame(t, macB, macA, 32))
	nodes[1].expectFrame(macB, macA)
	nodes[2].expectNothing()
	nodes[0].expectNothing()

	stats := sw.Stats()
	if stats.Forwarded != 1 || stats.Flooded != 1 || stats.Dropped != 0 {
		t.Fatalf("Stats() = %+v, want Forwarded=1 Flooded=1 Dropped=0", stats)
	}
}

func TestSwitchBroadcastFlood(t *testing.T) {
	sw, err := network.NewSwitch(3)
	if err != nil {
		t.Fatalf("NewSwitch(3) error = %v", err)
	}
	t.Cleanup(func() { _ = sw.Close() })
	nodes := []*fakeNode{newFakeNode(t, sw, 0), newFakeNode(t, sw, 1), newFakeNode(t, sw, 2)}

	nodes[1].send(ethernetFrame(t, macBroadcast, macB, 16))
	nodes[0].expectFrame(macBroadcast, macB)
	nodes[2].expectFrame(macBroadcast, macB)
	nodes[1].expectNothing()

	if stats := sw.Stats(); stats.Flooded != 1 || stats.Forwarded != 0 || stats.Dropped != 0 {
		t.Fatalf("Stats() = %+v, want Flooded=1 Forwarded=0 Dropped=0", stats)
	}
}

func TestSwitchMulticastFlood(t *testing.T) {
	sw, err := network.NewSwitch(3)
	if err != nil {
		t.Fatalf("NewSwitch(3) error = %v", err)
	}
	t.Cleanup(func() { _ = sw.Close() })
	nodes := []*fakeNode{newFakeNode(t, sw, 0), newFakeNode(t, sw, 1), newFakeNode(t, sw, 2)}

	nodes[2].send(ethernetFrame(t, macMulticast, macC, 16))
	nodes[0].expectFrame(macMulticast, macC)
	nodes[1].expectFrame(macMulticast, macC)
	nodes[2].expectNothing()

	if stats := sw.Stats(); stats.Flooded != 1 || stats.Forwarded != 0 || stats.Dropped != 0 {
		t.Fatalf("Stats() = %+v, want Flooded=1 Forwarded=0 Dropped=0", stats)
	}
}

func TestSwitchUnknownUnicastFlood(t *testing.T) {
	sw, err := network.NewSwitch(3)
	if err != nil {
		t.Fatalf("NewSwitch(3) error = %v", err)
	}
	t.Cleanup(func() { _ = sw.Close() })
	nodes := []*fakeNode{newFakeNode(t, sw, 0), newFakeNode(t, sw, 1), newFakeNode(t, sw, 2)}

	nodes[0].send(ethernetFrame(t, macUnknown, macA, 16))
	nodes[1].expectFrame(macUnknown, macA)
	nodes[2].expectFrame(macUnknown, macA)
	nodes[0].expectNothing()

	if stats := sw.Stats(); stats.Flooded != 1 || stats.Forwarded != 0 || stats.Dropped != 0 {
		t.Fatalf("Stats() = %+v, want Flooded=1 Forwarded=0 Dropped=0", stats)
	}
}

func TestSwitchNeverReflectsToSender(t *testing.T) {
	sw, err := network.NewSwitch(2)
	if err != nil {
		t.Fatalf("NewSwitch(2) error = %v", err)
	}
	t.Cleanup(func() { _ = sw.Close() })
	nodes := []*fakeNode{newFakeNode(t, sw, 0), newFakeNode(t, sw, 1)}

	nodes[1].send(ethernetFrame(t, macBroadcast, macB, 16))
	nodes[0].expectFrame(macBroadcast, macB)
	nodes[1].expectNothing()

	// Once node 1 is learned, a frame addressed to its own MAC must not come back.
	nodes[1].send(ethernetFrame(t, macB, macB, 16))
	nodes[0].expectNothing()
	nodes[1].expectNothing()
}

func TestSwitchDropsUnregisteredSource(t *testing.T) {
	sw, err := network.NewSwitch(2)
	if err != nil {
		t.Fatalf("NewSwitch(2) error = %v", err)
	}
	t.Cleanup(func() { _ = sw.Close() })
	nodes := []*fakeNode{newFakeNode(t, sw, 0), newFakeNode(t, sw, 1)}

	ports := endpointAt(t, sw, 0)
	rogue, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatalf("bind rogue socket: %v", err)
	}
	defer rogue.Close()
	if _, err := rogue.WriteToUDP(
		ethernetFrame(t, macBroadcast, macUnknown, 16),
		&net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: ports.hubPort},
	); err != nil {
		t.Fatalf("rogue send error = %v", err)
	}

	nodes[0].expectNothing()
	nodes[1].expectNothing()
	stats := waitForDropped(t, sw, 1)
	if stats.Dropped != 1 || stats.Forwarded != 0 || stats.Flooded != 0 {
		t.Fatalf("Stats() = %+v, want Dropped=1 Forwarded=0 Flooded=0", stats)
	}
}

func TestSwitchDropsShortFrame(t *testing.T) {
	sw, err := network.NewSwitch(2)
	if err != nil {
		t.Fatalf("NewSwitch(2) error = %v", err)
	}
	t.Cleanup(func() { _ = sw.Close() })
	nodes := []*fakeNode{newFakeNode(t, sw, 0), newFakeNode(t, sw, 1)}

	nodes[0].send(make([]byte, 13))
	nodes[1].expectNothing()
	if stats := waitForDropped(t, sw, 1); stats.Dropped != 1 {
		t.Fatalf("Stats() = %+v, want Dropped=1 after short frame", stats)
	}

	// A 14-byte frame is the minimum valid Ethernet header and must forward.
	nodes[0].send(ethernetFrame(t, macBroadcast, macA, 0))
	nodes[1].expectFrame(macBroadcast, macA)
	if stats := sw.Stats(); stats.Dropped != 1 || stats.Flooded != 1 {
		t.Fatalf("Stats() = %+v, want Dropped=1 Flooded=1", stats)
	}
}

func TestSwitchBindsLoopbackOnly(t *testing.T) {
	sw, err := network.NewSwitch(1)
	if err != nil {
		t.Fatalf("NewSwitch(1) error = %v", err)
	}
	t.Cleanup(func() { _ = sw.Close() })
	ports := endpointAt(t, sw, 0)

	data, err := os.ReadFile("/proc/net/udp")
	if err != nil {
		t.Fatalf("read /proc/net/udp: %v", err)
	}
	portHex := fmt.Sprintf(":%04X", ports.hubPort)
	var loopbackFound, wildcardFound bool
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 || !strings.HasSuffix(fields[1], portHex) {
			continue
		}
		address := strings.TrimSuffix(fields[1], portHex)
		switch address {
		case "0100007F":
			loopbackFound = true
		case "00000000":
			wildcardFound = true
		}
	}
	if wildcardFound {
		t.Fatalf("/proc/net/udp has a wildcard listener on hub port %d", ports.hubPort)
	}
	if !loopbackFound {
		t.Fatalf("/proc/net/udp has no loopback listener on hub port %d", ports.hubPort)
	}
}

func TestSwitchClose(t *testing.T) {
	baseline := runtime.NumGoroutine()

	sw, err := network.NewSwitch(2)
	if err != nil {
		t.Fatalf("NewSwitch(2) error = %v", err)
	}
	first := endpointAt(t, sw, 0)
	endpointAt(t, sw, 1)

	if err := sw.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	if err := sw.Close(); err != nil {
		t.Fatalf("second Close() error = %v", err)
	}
	if _, err := sw.Endpoint(0); err == nil {
		t.Fatal("Endpoint() after Close() error = nil, want error")
	}

	// The hub listener must be gone after Close.
	conn, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: first.hubPort})
	if err != nil {
		t.Fatalf("hub port %d is still bound after Close(): %v", first.hubPort, err)
	}
	_ = conn.Close()

	// Creating and closing switches must not leak goroutines.
	for i := 0; i < 5; i++ {
		other, err := network.NewSwitch(2)
		if err != nil {
			t.Fatalf("NewSwitch() iteration %d error = %v", i, err)
		}
		if _, err := other.Endpoint(0); err != nil {
			t.Fatalf("Endpoint(0) iteration %d error = %v", i, err)
		}
		if err := other.Close(); err != nil {
			t.Fatalf("Close() iteration %d error = %v", i, err)
		}
	}
	deadline := time.Now().Add(time.Second)
	for runtime.NumGoroutine() > baseline && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if got := runtime.NumGoroutine(); got > baseline {
		t.Fatalf("goroutines after closing switches = %d, want <= %d", got, baseline)
	}
}

func TestSwitchForwardsMaximumUDPFrame(t *testing.T) {
	// A maximum-size UDP payload on IPv4 is 65507 bytes; the switch buffer must
	// hold the configured frame limit (65535) without truncating valid frames.
	sw, err := network.NewSwitch(2)
	if err != nil {
		t.Fatalf("NewSwitch(2) error = %v", err)
	}
	t.Cleanup(func() { _ = sw.Close() })
	nodes := []*fakeNode{newFakeNode(t, sw, 0), newFakeNode(t, sw, 1)}

	frame := ethernetFrame(t, macBroadcast, macA, 65507-14)
	nodes[0].send(frame)
	got := nodes[1].receive()
	if got == nil {
		t.Fatal("maximum UDP Ethernet frame was not forwarded")
	}
	if len(got) != len(frame) {
		t.Fatalf("forwarded frame length = %d, want %d", len(got), len(frame))
	}
}
