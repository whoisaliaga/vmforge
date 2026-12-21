package pipeline_test

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/whoisaliaga/vmforge/internal/catalog"
	"github.com/whoisaliaga/vmforge/internal/pipeline"
	"github.com/whoisaliaga/vmforge/internal/policy"
	"github.com/whoisaliaga/vmforge/internal/render"
	"github.com/whoisaliaga/vmforge/internal/spec"
	"github.com/whoisaliaga/vmforge/internal/topology"
)

func TestEffectiveVMSpecFromNodeExporterRole(t *testing.T) {
	cat, err := catalog.Default()
	if err != nil {
		t.Fatalf("catalog.Default() error = %v", err)
	}
	role, ok := cat.Get("node-exporter")
	if !ok {
		t.Fatal("node-exporter role missing")
	}
	resolved, err := role.Resolve(nil)
	if err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}
	tp := topology.Topology{
		Name: "lab",
		Nodes: []topology.Node{{
			Name:      "exporter",
			Role:      "node-exporter",
			Resources: spec.Resources{CPUs: 1, MemoryMB: 1024, DiskGB: 5},
			Networks:  []string{"lab"},
		}},
		Networks: []topology.Network{{Name: "lab", Kind: "isolated", CIDR: "10.10.0.0/24"}},
	}
	expanded, err := topology.Expand(tp, cat)
	if err != nil {
		t.Fatalf("topology.Expand() error = %v", err)
	}
	if len(expanded) != 1 {
		t.Fatalf("Expand() returned %d nodes, want 1", len(expanded))
	}

	got, err := pipeline.EffectiveVMSpec(expanded[0], resolved)
	if err != nil {
		t.Fatalf("EffectiveVMSpec() error = %v", err)
	}
	want := spec.VMSpec{
		Name:      "exporter",
		Base:      spec.SupportedBase,
		Resources: spec.Resources{CPUs: 1, MemoryMB: 1024, DiskGB: 5},
		Packages:  nil,
		Users:     []spec.User{{Name: "deploy", Sudo: false}},
		Services:  []string{"node_exporter"},
		Firewall: spec.Firewall{
			Default: "deny",
			Allow: []spec.FirewallRule{
				{Port: 22, Proto: "tcp"},
				{Port: 9100, Proto: "tcp"},
			},
		},
		Network: spec.Network{Interfaces: []spec.Interface{{Name: "eth0", Mode: "dhcp"}}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("EffectiveVMSpec() =\n%#v\nwant:\n%#v", got, want)
	}
	if errs := spec.Validate(got); len(errs) != 0 {
		t.Errorf("effective spec failed spec.Validate: %v", errs)
	}
	if violations := policy.Default().Check(got); len(violations) != 0 {
		t.Errorf("effective spec failed policy.Default().Check: %v", violations)
	}
}

func TestEffectiveVMSpecDeduplicatesRolePackagesServicesAndExpose(t *testing.T) {
	resolved := catalog.ResolvedRole{
		Role: catalog.Role{
			Role:     "demo",
			Version:  1,
			Tier:     catalog.TierCurated,
			Summary:  "demo",
			Packages: []string{"curl", "curl", "jq"},
			Actions: []catalog.Action{
				{Do: "systemd_enable", Unit: "beta.service"},
				{Do: "fetch_archive", Source: "archive", Dest: "/opt/demo"},
				{Do: "systemd_enable", Unit: "alpha.service"},
				{Do: "systemd_enable", Unit: "beta.service"},
			},
			Expose: []catalog.Expose{
				{Port: 9100, Proto: "tcp", Name: "metrics"},
				{Port: 22, Proto: "tcp", Name: "ssh-extra"},
				{Port: 9100, Proto: "tcp", Name: "metrics-duplicate"},
				{Port: 53, Proto: "udp", Name: "dns"},
			},
		},
		Params: map[string]any{},
	}
	node := topology.ExpandedNode{
		Name:      "demo-1",
		Role:      "demo",
		Resources: spec.Resources{CPUs: 2, MemoryMB: 512, DiskGB: 5},
	}
	got, err := pipeline.EffectiveVMSpec(node, resolved)
	if err != nil {
		t.Fatalf("EffectiveVMSpec() error = %v", err)
	}
	if !reflect.DeepEqual(got.Packages, []string{"curl", "jq"}) {
		t.Errorf("packages = %#v, want [curl jq]", got.Packages)
	}
	if !reflect.DeepEqual(got.Services, []string{"beta", "alpha"}) {
		t.Errorf("services = %#v, want [beta alpha]", got.Services)
	}
	wantAllow := []spec.FirewallRule{
		{Port: 22, Proto: "tcp"},
		{Port: 9100, Proto: "tcp"},
		{Port: 53, Proto: "udp"},
	}
	if !reflect.DeepEqual(got.Firewall.Allow, wantAllow) {
		t.Errorf("firewall allow = %#v, want %#v", got.Firewall.Allow, wantAllow)
	}
	if errs := spec.Validate(got); len(errs) != 0 {
		t.Errorf("effective spec failed spec.Validate: %v", errs)
	}
	if violations := policy.Default().Check(got); len(violations) != 0 {
		t.Errorf("effective spec failed policy.Default().Check: %v", violations)
	}
}

func TestTopologyNICsNamingOrderMACAndAddress(t *testing.T) {
	node := topology.ExpandedNode{
		Name: "node-1",
		Networks: []topology.Attachment{
			{Network: "lab", CIDR: "10.10.0.0/24", IP: "10.10.0.10", MAC: "52:54:00:aa:00:00"},
			{Network: "db", CIDR: "10.20.0.0/24", IP: "10.20.0.11", MAC: "52:54:00:aa:00:01"},
		},
	}
	got, err := pipeline.TopologyNICs(node)
	if err != nil {
		t.Fatalf("TopologyNICs() error = %v", err)
	}
	want := []render.NIC{
		{Name: "net0", MAC: "52:54:00:aa:00:00", Address: "10.10.0.10/24"},
		{Name: "net1", MAC: "52:54:00:aa:00:01", Address: "10.20.0.11/24"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("TopologyNICs() = %#v, want %#v", got, want)
	}

	many := topology.ExpandedNode{Name: "many"}
	for i := 0; i < 12; i++ {
		many.Networks = append(many.Networks, topology.Attachment{
			Network: "n",
			CIDR:    "10.10.0.0/24",
			IP:      "10.10.0.10",
			MAC:     "52:54:00:aa:00:00",
		})
	}
	nics, err := pipeline.TopologyNICs(many)
	if err != nil {
		t.Fatalf("TopologyNICs(many) error = %v", err)
	}
	for i, nic := range nics {
		if len(nic.Name) > 15 {
			t.Errorf("NIC name %q is longer than the Linux interface limit 15", nic.Name)
		}
		wantName := "net" + itoa(i)
		if nic.Name != wantName {
			t.Errorf("NIC[%d].Name = %q, want %q", i, nic.Name, wantName)
		}
	}
}

func itoa(value int) string {
	if value == 0 {
		return "0"
	}
	var digits [20]byte
	index := len(digits)
	for value > 0 {
		index--
		digits[index] = byte('0' + value%10)
		value /= 10
	}
	return string(digits[index:])
}

func TestRunTopologyRejectsBudgetBeforeBooting(t *testing.T) {
	cat, err := catalog.Default()
	if err != nil {
		t.Fatalf("catalog.Default() error = %v", err)
	}
	dir := t.TempDir()
	topo := topology.Topology{
		Name: "lab",
		Nodes: []topology.Node{{
			Name:      "exporter",
			Role:      "node-exporter",
			Resources: spec.Resources{CPUs: 2, MemoryMB: 2048, DiskGB: 5},
			Networks:  []string{"lab"},
		}},
		Networks: []topology.Network{{Name: "lab", Kind: "isolated", CIDR: "10.10.0.0/24"}},
	}
	host := policy.Host{CPUs: 1, MemAvailableMB: 1024, DiskFreeGB: 1}
	outputDir := filepath.Join(dir, "out")
	opts := pipeline.TopologyOptions{
		CacheDir:    filepath.Join(dir, "cache"),
		WorkDir:     filepath.Join(dir, "work"),
		OutputDir:   outputDir,
		Catalog:     cat,
		Host:        &host,
		MaxParallel: 1,
	}
	_, err = pipeline.RunTopology(context.Background(), topo, opts)
	if err == nil {
		t.Fatal("RunTopology() error = nil, want budget rejection")
	}
	for _, fragment := range []string{"needs 2 CPUs", "needs 2048 MB", "needs 5 GB", "available"} {
		if !strings.Contains(err.Error(), fragment) {
			t.Errorf("RunTopology() error = %v, want required-vs-available fragment %q", err, fragment)
		}
	}
	if _, statErr := os.Stat(outputDir); !os.IsNotExist(statErr) {
		t.Errorf("RunTopology() created output directory before rejecting budget: stat error = %v", statErr)
	}
	if _, statErr := os.Stat(filepath.Join(dir, "work", "id_ed25519")); !os.IsNotExist(statErr) {
		t.Errorf("RunTopology() created a build key before rejecting budget: stat error = %v", statErr)
	}
}

func TestRunTopologyRejectsInvalidTopology(t *testing.T) {
	cat, err := catalog.Default()
	if err != nil {
		t.Fatalf("catalog.Default() error = %v", err)
	}
	topo := topology.Topology{
		Name:  "lab",
		Nodes: []topology.Node{{Name: "bad", Role: "no-such-role", Resources: spec.Resources{CPUs: 1, MemoryMB: 512, DiskGB: 5}}},
	}
	_, err = pipeline.RunTopology(context.Background(), topo, pipeline.TopologyOptions{
		CacheDir:  t.TempDir(),
		WorkDir:   t.TempDir(),
		OutputDir: t.TempDir(),
		Catalog:   cat,
	})
	if err == nil || !strings.Contains(err.Error(), "unknown role") {
		t.Fatalf("RunTopology() error = %v, want unknown role validation error", err)
	}
}
