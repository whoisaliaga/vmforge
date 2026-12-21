package pipeline_test

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/whoisaliaga/vmforge/internal/build"
	"github.com/whoisaliaga/vmforge/internal/catalog"
	"github.com/whoisaliaga/vmforge/internal/network"
	"github.com/whoisaliaga/vmforge/internal/pipeline"
	"github.com/whoisaliaga/vmforge/internal/render"
	"github.com/whoisaliaga/vmforge/internal/runner"
	"github.com/whoisaliaga/vmforge/internal/spec"
	"github.com/whoisaliaga/vmforge/internal/topology"
)

var endpointPortPattern = regexp.MustCompile(`local\.port=(\d+).*remote\.port=(\d+)`)

type smokeNetNode struct {
	name      string
	ip        string
	mac       string
	workDir   string
	serialLog string
}

func TestSmokeNetThreeVMs(t *testing.T) {
	if os.Getenv("VMFORGE_SMOKE_NET") != "1" {
		t.Skip("set VMFORGE_SMOKE_NET=1 to run the multi-VM network smoke test")
	}

	totalStart := time.Now()
	cacheDir := os.Getenv("VMFORGE_CACHE_DIR")
	if cacheDir == "" {
		var err error
		cacheDir, err = build.DefaultCacheDir()
		if err != nil {
			t.Fatalf("resolve default cache directory: %v", err)
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()

	cat, err := catalog.Default()
	if err != nil {
		t.Fatalf("load embedded role catalog: %v", err)
	}
	const networkName = "lab"
	tp := topology.Topology{
		Name: "net-smoke",
		Nodes: []topology.Node{
			{Name: "node-1", Role: "node-exporter", Resources: spec.Resources{CPUs: 1, MemoryMB: 1024, DiskGB: 5}, Networks: []string{networkName}},
			{Name: "node-2", Role: "node-exporter", Resources: spec.Resources{CPUs: 1, MemoryMB: 1024, DiskGB: 5}, Networks: []string{networkName}},
			{Name: "node-3", Role: "node-exporter", Resources: spec.Resources{CPUs: 1, MemoryMB: 1024, DiskGB: 5}, Networks: []string{networkName}},
		},
		Networks: []topology.Network{
			{Name: networkName, Kind: "isolated", CIDR: "10.10.0.0/24"},
		},
	}
	expanded, err := topology.Expand(tp, cat)
	if err != nil {
		t.Fatalf("topology.Expand() error = %v", err)
	}
	if len(expanded) != 3 {
		t.Fatalf("topology.Expand() returned %d nodes, want 3", len(expanded))
	}
	bootWaves := topology.BootOrder(expanded)
	t.Logf("expanded nodes=%d boot waves=%d", len(expanded), len(bootWaves))

	sw, err := network.NewSwitch(len(expanded))
	if err != nil {
		t.Fatalf("network.NewSwitch() error = %v", err)
	}
	defer func() { _ = sw.Close() }()

	endpoints := make(map[string]string, len(expanded))
	for i, node := range expanded {
		endpoint, err := sw.Endpoint(i)
		if err != nil {
			t.Fatalf("sw.Endpoint(%d) error = %v", i, err)
		}
		endpoints[node.Name] = endpoint
	}

	basePath, err := build.EnsureBase(ctx, cacheDir, build.Catalog[spec.SupportedBase])
	if err != nil {
		t.Fatalf("build.EnsureBase() error = %v", err)
	}
	rootDir := t.TempDir()
	key, err := pipeline.GenerateBuildKey(filepath.Join(rootDir, "key"))
	if err != nil {
		t.Fatalf("pipeline.GenerateBuildKey() error = %v", err)
	}

	nodesByName := make(map[string]*smokeNetNode, len(expanded))
	fleetWaves := make([][]runner.FleetNode, 0, len(bootWaves))
	for _, wave := range bootWaves {
		var fleetWave []runner.FleetNode
		for _, node := range wave {
			attachment, ok := labAttachment(node, networkName)
			if !ok {
				t.Fatalf("node %q has no attachment on network %q", node.Name, networkName)
			}
			labCIDR, err := hostCIDR(attachment.IP, attachment.CIDR)
			if err != nil {
				t.Fatalf("node %q attachment %+v: %v", node.Name, attachment, err)
			}
			workDir := filepath.Join(rootDir, "work", node.Name)
			if err := os.MkdirAll(workDir, 0o755); err != nil {
				t.Fatalf("create work dir for %q: %v", node.Name, err)
			}
			instanceID, err := pipeline.NewInstanceID()
			if err != nil {
				t.Fatalf("pipeline.NewInstanceID() error = %v", err)
			}
			input := spec.VMSpec{
				Name:      node.Name,
				Base:      spec.SupportedBase,
				Resources: spec.Resources{CPUs: 1, MemoryMB: 1024, DiskGB: 5},
				Packages:  []string{},
				Users:     []spec.User{{Name: "deploy", Sudo: false}},
				Services:  []string{},
				Firewall: spec.Firewall{
					Default: "deny",
					Allow:   []spec.FirewallRule{{Port: 22, Proto: "tcp"}},
				},
				Network: spec.Network{Interfaces: []spec.Interface{{Name: "eth0", Mode: "dhcp"}}},
			}
			seed, err := render.Render(input, render.Options{
				BuildPublicKey: key.PublicKey,
				InstanceID:     instanceID,
				ExtraNICs: []render.NIC{{
					MAC:     attachment.MAC,
					Name:    attachment.Network,
					Address: labCIDR,
				}},
			})
			if err != nil {
				t.Fatalf("render.Render(%q) error = %v", node.Name, err)
			}
			seedISOPath := filepath.Join(workDir, "seed.iso")
			if err := build.WriteSeedISO(seedISOPath, seed); err != nil {
				t.Fatalf("build.WriteSeedISO(%q) error = %v", node.Name, err)
			}
			overlayPath := filepath.Join(workDir, "overlay.qcow2")
			if err := build.CreateOverlay(basePath, overlayPath); err != nil {
				t.Fatalf("build.CreateOverlay(%q) error = %v", node.Name, err)
			}
			serialLog := filepath.Join(workDir, "serial.log")
			options := runner.Options{
				OverlayPath:          overlayPath,
				SeedISOPath:          seedISOPath,
				CPUs:                 1,
				MemoryMB:             1024,
				SSHUser:              "deploy",
				SSHKeyPath:           key.PrivateKeyPath,
				SSHPort:              0,
				SerialLogPath:        serialLog,
				RequireActionsMarker: true,
				ExtraNICs: []runner.NIC{{
					MAC:    attachment.MAC,
					Netdev: endpoints[node.Name],
				}},
			}
			nodesByName[node.Name] = &smokeNetNode{
				name:      node.Name,
				ip:        attachment.IP,
				mac:       attachment.MAC,
				workDir:   workDir,
				serialLog: serialLog,
			}
			fleetWave = append(fleetWave, runner.FleetNode{Name: node.Name, Options: options})
		}
		fleetWaves = append(fleetWaves, fleetWave)
	}

	bootStart := time.Now()
	fleet, err := runner.StartFleet(ctx, fleetWaves, len(expanded))
	if err != nil {
		for name, node := range nodesByName {
			if data, readErr := os.ReadFile(node.serialLog); readErr == nil {
				t.Logf("serial log %s:\n%s", name, data)
			}
		}
		t.Fatalf("runner.StartFleet() error = %v", err)
	}
	t.Cleanup(func() { _ = fleet.Stop() })
	t.Logf("fleet ready in %s", time.Since(bootStart))

	orderedNames := make([]string, 0, len(expanded))
	for _, node := range expanded {
		orderedNames = append(orderedNames, node.Name)
	}
	for _, source := range orderedNames {
		sourceVM := fleet.VM(source)
		if sourceVM == nil {
			t.Fatalf("fleet.VM(%q) = nil, want running VM", source)
		}
		for _, target := range orderedNames {
			if source == target {
				continue
			}
			targetNode := nodesByName[target]
			if targetNode == nil {
				t.Fatalf("missing node metadata for %q", target)
			}
			targetIP := net.ParseIP(targetNode.ip)
			if targetIP == nil || targetIP.To4() == nil {
				t.Fatalf("node %q has invalid IPv4 address %q", target, targetNode.ip)
			}
			safeIP := targetIP.To4().String()
			command := fmt.Sprintf("ping -c 3 -W 2 %s", safeIP)
			output, pingErr := sourceVM.Run(ctx, command)
			loss, rtt, parseErr := parsePingOutput(output)
			t.Logf("ping %s -> %s (%s): loss=%s rtt=%s", source, target, safeIP, loss, rtt)
			if pingErr != nil {
				t.Errorf("ping %s -> %s failed: %v\n%s", source, target, pingErr, output)
				continue
			}
			if parseErr != nil {
				t.Errorf("ping %s -> %s output parse: %v\n%s", source, target, parseErr, output)
				continue
			}
			if loss != "0%" {
				t.Errorf("ping %s -> %s loss = %s, want 0%%\n%s", source, target, loss, output)
			}
		}
	}

	if err := fleet.Stop(); err != nil {
		t.Errorf("fleet.Stop() error = %v", err)
	}
	if err := sw.Close(); err != nil {
		t.Errorf("sw.Close() error = %v", err)
	}
	assertNoQEMUProcesses(t)
	assertSwitchPortsReleased(t, endpoints)
	t.Logf("total wall time %s", time.Since(totalStart))
}

func labAttachment(node topology.ExpandedNode, networkName string) (topology.Attachment, bool) {
	for _, attachment := range node.Networks {
		if attachment.Network == networkName {
			return attachment, true
		}
	}
	return topology.Attachment{}, false
}

func hostCIDR(ip, networkCIDR string) (string, error) {
	parsedIP := net.ParseIP(ip)
	if parsedIP == nil || parsedIP.To4() == nil {
		return "", fmt.Errorf("invalid IPv4 address %q", ip)
	}
	_, ipnet, err := net.ParseCIDR(networkCIDR)
	if err != nil {
		return "", fmt.Errorf("invalid CIDR %q: %w", networkCIDR, err)
	}
	ones, bits := ipnet.Mask.Size()
	if bits != 32 {
		return "", fmt.Errorf("CIDR %q is not IPv4", networkCIDR)
	}
	return fmt.Sprintf("%s/%d", parsedIP.To4().String(), ones), nil
}

var (
	pingLossPattern = regexp.MustCompile(`([0-9.]+)% packet loss`)
	pingRTTPattern  = regexp.MustCompile(`(?:rtt|round-trip) min/avg/max(?:/mdev)? = ([0-9.]+)/([0-9.]+)/([0-9.]+)`)
)

func parsePingOutput(output string) (loss string, rtt string, err error) {
	lossMatch := pingLossPattern.FindStringSubmatch(output)
	if len(lossMatch) != 2 {
		return "", "", fmt.Errorf("missing packet loss line")
	}
	if _, convErr := strconv.ParseFloat(lossMatch[1], 64); convErr != nil {
		return "", "", fmt.Errorf("invalid packet loss value %q", lossMatch[1])
	}
	loss = lossMatch[1] + "%"
	rttMatch := pingRTTPattern.FindStringSubmatch(output)
	if len(rttMatch) != 4 {
		return loss, "unknown", fmt.Errorf("missing RTT line")
	}
	rtt = fmt.Sprintf("avg %sms (min %s, max %s)", rttMatch[2], rttMatch[1], rttMatch[3])
	return loss, rtt, nil
}

func assertNoQEMUProcesses(t *testing.T) {
	t.Helper()
	output, err := exec.Command("pgrep", "-c", "qemu-system").CombinedOutput()
	trimmed := strings.TrimSpace(string(output))
	if trimmed != "0" {
		t.Errorf("qemu-system processes remain after test: pgrep -c qemu-system output %q (error %v)", trimmed, err)
	}
}

func assertSwitchPortsReleased(t *testing.T, endpoints map[string]string) {
	t.Helper()
	checked := make(map[int]bool)
	for name, endpoint := range endpoints {
		match := endpointPortPattern.FindStringSubmatch(endpoint)
		if len(match) != 3 {
			t.Fatalf("node %q endpoint %q does not expose local/remote ports", name, endpoint)
		}
		for _, value := range match[1:] {
			port, err := strconv.Atoi(value)
			if err != nil {
				t.Fatalf("node %q endpoint %q has invalid port %q", name, endpoint, value)
			}
			if checked[port] {
				continue
			}
			checked[port] = true
			conn, listenErr := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port})
			if listenErr != nil {
				t.Errorf("switch port %d (node %q) is still bound after cleanup: %v", port, name, listenErr)
				continue
			}
			_ = conn.Close()
		}
	}
}
