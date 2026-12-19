// Package network implements a userspace L2 switch for QEMU dgram netdevs.
package network

import (
	"errors"
	"fmt"
	"net"
	"sync"
	"sync/atomic"
)

const (
	loopbackHost       = "127.0.0.1"
	ethernetHeaderSize = 14
	// maxFrameSize bounds the read buffer. It is above the IPv4 UDP payload
	// limit (65507 bytes), so every valid Ethernet frame fits without truncation.
	maxFrameSize = 65535
)

// Stats holds switch forwarding counters.
type Stats struct {
	Forwarded uint64
	Flooded   uint64
	Dropped   uint64
}

// Switch forwards Ethernet frames between QEMU dgram endpoints over loopback.
// It learns source MAC addresses, forwards known unicast only to the learned
// port, and floods broadcast, multicast and unknown unicast to every other port.
type Switch struct {
	conn    *net.UDPConn
	hubPort int
	ports   int

	mu          sync.Mutex
	localPorts  []int
	sourceIndex map[int]int
	closed      bool

	macTable map[[6]byte]int

	done      chan struct{}
	closeOnce sync.Once
	closeErr  error

	forwarded atomic.Uint64
	flooded   atomic.Uint64
	dropped   atomic.Uint64
}

// NewSwitch creates a loopback UDP switch for the given number of node ports.
func NewSwitch(ports int) (*Switch, error) {
	if ports < 1 {
		return nil, fmt.Errorf("network: at least one port is required, got %d", ports)
	}
	conn, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		return nil, fmt.Errorf("network: listen on loopback UDP: %w", err)
	}
	sw := &Switch{
		conn:        conn,
		hubPort:     conn.LocalAddr().(*net.UDPAddr).Port,
		ports:       ports,
		localPorts:  make([]int, ports),
		sourceIndex: make(map[int]int, ports),
		macTable:    make(map[[6]byte]int, ports),
		done:        make(chan struct{}),
	}
	go sw.serve()
	return sw, nil
}

// Endpoint returns the QEMU dgram netdev backend spec for node i.
//
// Each node's local UDP port is reserved by binding 127.0.0.1:0 and closing the
// socket immediately before the endpoint is returned. There is a small race
// between closing that probe socket and QEMU binding the port: another process
// can take it first, in which case QEMU exits with a bind error that the runner
// surfaces through WaitReady (and Fleet wraps with the node name).
func (s *Switch) Endpoint(i int) (string, error) {
	if i < 0 || i >= s.ports {
		return "", fmt.Errorf("network: endpoint %d out of range [0, %d)", i, s.ports)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return "", errors.New("network: switch is closed")
	}
	port := s.localPorts[i]
	if port == 0 {
		probe, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
		if err != nil {
			return "", fmt.Errorf("network: reserve loopback UDP port for endpoint %d: %w", i, err)
		}
		port = probe.LocalAddr().(*net.UDPAddr).Port
		if err := probe.Close(); err != nil {
			return "", fmt.Errorf("network: release reserved UDP port for endpoint %d: %w", i, err)
		}
		s.localPorts[i] = port
		s.sourceIndex[port] = i
	}
	return fmt.Sprintf(
		"dgram,local.type=inet,local.host=%s,local.port=%d,remote.type=inet,remote.host=%s,remote.port=%d",
		loopbackHost, port, loopbackHost, s.hubPort,
	), nil
}

// HubPort returns the loopback UDP port the switch listens on.
func (s *Switch) HubPort() int {
	return s.hubPort
}

// Stats returns a snapshot of the switch counters.
func (s *Switch) Stats() Stats {
	return Stats{
		Forwarded: s.forwarded.Load(),
		Flooded:   s.flooded.Load(),
		Dropped:   s.dropped.Load(),
	}
}

// Close stops the forwarding goroutine and releases the switch socket.
// It is idempotent and returns the same error on repeated calls.
func (s *Switch) Close() error {
	s.closeOnce.Do(func() {
		s.mu.Lock()
		s.closed = true
		s.mu.Unlock()
		if err := s.conn.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
			s.closeErr = fmt.Errorf("network: close switch socket: %w", err)
		}
		<-s.done
	})
	return s.closeErr
}

func (s *Switch) serve() {
	defer close(s.done)
	buffer := make([]byte, maxFrameSize)
	for {
		count, from, err := s.conn.ReadFromUDP(buffer)
		if err != nil {
			if errors.Is(err, net.ErrClosed) || s.isClosed() {
				return
			}
			if timeout, ok := err.(net.Error); ok && timeout.Temporary() {
				continue
			}
			return
		}
		s.handleFrame(buffer[:count], from)
	}
}

func (s *Switch) isClosed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closed
}

func (s *Switch) handleFrame(frame []byte, from *net.UDPAddr) {
	if !isLoopback(from) {
		s.dropped.Add(1)
		return
	}
	s.mu.Lock()
	senderIndex, registered := s.sourceIndex[from.Port]
	var ports []int
	if registered {
		ports = append([]int(nil), s.localPorts...)
	}
	s.mu.Unlock()
	if !registered {
		s.dropped.Add(1)
		return
	}
	if len(frame) < ethernetHeaderSize {
		s.dropped.Add(1)
		return
	}

	var dst, src [6]byte
	copy(dst[:], frame[0:6])
	copy(src[:], frame[6:12])
	s.macTable[src] = senderIndex

	if dst[0]&0x01 != 0 {
		s.flood(frame, ports, senderIndex)
		return
	}
	target, known := s.macTable[dst]
	if !known {
		s.flood(frame, ports, senderIndex)
		return
	}
	if target == senderIndex {
		s.dropped.Add(1)
		return
	}
	if target < 0 || target >= len(ports) || ports[target] == 0 {
		s.dropped.Add(1)
		return
	}
	s.forwarded.Add(1)
	s.send(ports[target], frame)
}

func (s *Switch) flood(frame []byte, ports []int, senderIndex int) {
	s.flooded.Add(1)
	for index, port := range ports {
		if index == senderIndex || port == 0 {
			continue
		}
		s.send(port, frame)
	}
}

func (s *Switch) send(port int, frame []byte) {
	_, _ = s.conn.WriteToUDP(frame, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port})
}

func isLoopback(address *net.UDPAddr) bool {
	if address == nil {
		return false
	}
	ip := address.IP.To4()
	return ip != nil && ip[0] == 127
}
