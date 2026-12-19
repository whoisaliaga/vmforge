package policy

import (
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

func TestDefaultTopologyLimits(t *testing.T) {
	got := DefaultTopologyLimits()
	if got.MemoryReserveMB != 2048 || got.CPUOvercommit != 1.0 || got.MaxNodes != 16 {
		t.Fatalf("DefaultTopologyLimits() = %#v, want reserve 2048, overcommit 1.0, max nodes 16", got)
	}
	if !reflect.DeepEqual(got.PerNode, Default()) {
		t.Fatalf("DefaultTopologyLimits().PerNode = %#v, want policy.Default()", got.PerNode)
	}
}

func TestReadHostWithFakeMeminfo(t *testing.T) {
	dir := t.TempDir()
	meminfo := filepath.Join(dir, "meminfo")
	const contents = `MemTotal:       16384000 kB
MemFree:         1000000 kB
MemAvailable:    9437184 kB
Buffers:          123456 kB
`
	if err := os.WriteFile(meminfo, []byte(contents), 0o600); err != nil {
		t.Fatalf("write fake meminfo: %v", err)
	}
	host, err := readHost(dir, meminfo)
	if err != nil {
		t.Fatalf("readHost() error = %v", err)
	}
	if host.CPUs != runtime.NumCPU() {
		t.Fatalf("host.CPUs = %d, want %d", host.CPUs, runtime.NumCPU())
	}
	if host.MemAvailableMB != 9216 {
		t.Fatalf("host.MemAvailableMB = %d, want 9216", host.MemAvailableMB)
	}
	if host.DiskFreeGB < 0 {
		t.Fatalf("host.DiskFreeGB = %d, want non-negative", host.DiskFreeGB)
	}
}

func TestReadHostRejectsMeminfoWithoutMemAvailable(t *testing.T) {
	dir := t.TempDir()
	meminfo := filepath.Join(dir, "meminfo")
	if err := os.WriteFile(meminfo, []byte("MemTotal: 1000 kB\n"), 0o600); err != nil {
		t.Fatalf("write fake meminfo: %v", err)
	}
	if _, err := readHost(dir, meminfo); err == nil {
		t.Fatal("readHost() succeeded without MemAvailable")
	}
}

func TestReadHostRejectsMissingMeminfo(t *testing.T) {
	if _, err := readHost(t.TempDir(), filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Fatal("readHost() succeeded with a missing meminfo file")
	}
}

func TestCheckTopologyFits(t *testing.T) {
	nodes := []NodeResources{
		{Name: "web-1", CPUs: 1, MemoryMB: 512, DiskGB: 5},
		{Name: "web-2", CPUs: 1, MemoryMB: 512, DiskGB: 5},
	}
	host := Host{CPUs: 4, MemAvailableMB: 4096, DiskFreeGB: 20}
	got := Default().CheckTopology(nodes, host, DefaultTopologyLimits())
	if len(got) != 0 {
		t.Fatalf("CheckTopology(fits) = %#v, want no violations", got)
	}
}

func TestCheckTopologyBoundariesFit(t *testing.T) {
	nodes := []NodeResources{{Name: "web-1", CPUs: 2, MemoryMB: 1024, DiskGB: 10}}
	limits := DefaultTopologyLimits()
	limits.MaxNodes = 1
	host := Host{CPUs: 2, MemAvailableMB: 1024 + limits.MemoryReserveMB, DiskFreeGB: 10}
	if got := Default().CheckTopology(nodes, host, limits); len(got) != 0 {
		t.Fatalf("CheckTopology(exact boundary) = %#v, want no violations", got)
	}

	limits.CPUOvercommit = 1.5
	host.CPUs = 2
	nodes[0].CPUs = 1
	half := []NodeResources{{Name: "a", CPUs: 1, MemoryMB: 1024, DiskGB: 10}, {Name: "b", CPUs: 1, MemoryMB: 1024, DiskGB: 10}, {Name: "c", CPUs: 1, MemoryMB: 1024, DiskGB: 10}}
	limits.MaxNodes = 3
	host.MemAvailableMB = 3*1024 + limits.MemoryReserveMB
	host.DiskFreeGB = 30
	if got := Default().CheckTopology(half, host, limits); len(got) != 0 {
		t.Fatalf("CheckTopology(1.5 overcommit boundary) = %#v, want no violations", got)
	}
}

func TestCheckTopologyPerNodeLimits(t *testing.T) {
	tests := []struct {
		name        string
		node        NodeResources
		wantField   string
		wantRule    string
		wantMessage string
	}{
		{
			name:        "cpus",
			node:        NodeResources{Name: "big", CPUs: 9, MemoryMB: 512, DiskGB: 5},
			wantField:   "nodes[0].cpus",
			wantRule:    "max_cpus",
			wantMessage: `node "big" requires 9 CPUs but per-node limit is 8`,
		},
		{
			name:        "memory",
			node:        NodeResources{Name: "big", CPUs: 1, MemoryMB: 16385, DiskGB: 5},
			wantField:   "nodes[0].memory_mb",
			wantRule:    "max_memory_mb",
			wantMessage: `node "big" requires 16385 MB but per-node limit is 16384 MB`,
		},
		{
			name:        "disk",
			node:        NodeResources{Name: "big", CPUs: 1, MemoryMB: 512, DiskGB: 101},
			wantField:   "nodes[0].disk_gb",
			wantRule:    "max_disk_gb",
			wantMessage: `node "big" requires 101 GB but per-node limit is 100 GB`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			host := Host{CPUs: 16, MemAvailableMB: 65536, DiskFreeGB: 1000}
			got := Default().CheckTopology([]NodeResources{tt.node}, host, DefaultTopologyLimits())
			if len(got) != 1 {
				t.Fatalf("CheckTopology() = %#v, want one violation", got)
			}
			if got[0].Field != tt.wantField || got[0].Rule != tt.wantRule || got[0].Message != tt.wantMessage {
				t.Fatalf("CheckTopology() violation = %#v, want field %q rule %q message %q", got[0], tt.wantField, tt.wantRule, tt.wantMessage)
			}
		})
	}
}

func TestCheckTopologyAggregateLimits(t *testing.T) {
	tests := []struct {
		name        string
		nodes       []NodeResources
		host        Host
		limits      TopologyLimits
		wantField   string
		wantRule    string
		wantMessage string
	}{
		{
			name: "memory plus reserve",
			nodes: []NodeResources{
				{Name: "a", CPUs: 1, MemoryMB: 4096, DiskGB: 5},
				{Name: "b", CPUs: 1, MemoryMB: 4096, DiskGB: 5},
			},
			host:        Host{CPUs: 4, MemAvailableMB: 8192, DiskFreeGB: 50},
			limits:      DefaultTopologyLimits(),
			wantField:   "resources.memory_mb",
			wantRule:    "topology_memory",
			wantMessage: "needs 8192 MB but only 6144 MB are available after a 2048 MB reserve",
		},
		{
			name: "cpus with overcommit",
			nodes: []NodeResources{
				{Name: "a", CPUs: 2, MemoryMB: 512, DiskGB: 5},
				{Name: "b", CPUs: 2, MemoryMB: 512, DiskGB: 5},
			},
			host:        Host{CPUs: 2, MemAvailableMB: 8192, DiskFreeGB: 50},
			limits:      TopologyLimits{MemoryReserveMB: 2048, CPUOvercommit: 1.5, MaxNodes: 16, PerNode: Default()},
			wantField:   "resources.cpus",
			wantRule:    "topology_cpus",
			wantMessage: "needs 4 CPUs but only 3 CPUs are available with 1.5 overcommit",
		},
		{
			name: "disk",
			nodes: []NodeResources{
				{Name: "a", CPUs: 1, MemoryMB: 512, DiskGB: 12},
				{Name: "b", CPUs: 1, MemoryMB: 512, DiskGB: 9},
			},
			host:        Host{CPUs: 4, MemAvailableMB: 8192, DiskFreeGB: 20},
			limits:      DefaultTopologyLimits(),
			wantField:   "resources.disk_gb",
			wantRule:    "topology_disk",
			wantMessage: "needs 21 GB but only 20 GB are available",
		},
		{
			name: "node count",
			nodes: func() []NodeResources {
				nodes := make([]NodeResources, 17)
				for i := range nodes {
					nodes[i] = NodeResources{Name: "n", CPUs: 1, MemoryMB: 256, DiskGB: 2}
				}
				return nodes
			}(),
			host:        Host{CPUs: 32, MemAvailableMB: 65536, DiskFreeGB: 1000},
			limits:      DefaultTopologyLimits(),
			wantField:   "nodes",
			wantRule:    "max_nodes",
			wantMessage: "needs 17 nodes but at most 16 are allowed",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Default().CheckTopology(tt.nodes, tt.host, tt.limits)
			found := false
			for _, violation := range got {
				if violation.Field == tt.wantField && violation.Rule == tt.wantRule && violation.Message == tt.wantMessage {
					found = true
				}
			}
			if !found {
				t.Fatalf("CheckTopology() = %#v, want field %q rule %q message %q", got, tt.wantField, tt.wantRule, tt.wantMessage)
			}
		})
	}
}

func TestCheckTopologyAppliesDefaultsAndPerNodeOverride(t *testing.T) {
	host := Host{CPUs: 16, MemAvailableMB: 8192, DiskFreeGB: 50}
	defaultedNodes := []NodeResources{{Name: "big", CPUs: 9, MemoryMB: 512, DiskGB: 5}}
	got := Policy{}.CheckTopology(defaultedNodes, host, TopologyLimits{})
	found := false
	for _, violation := range got {
		if violation.Rule == "max_cpus" && strings.Contains(violation.Message, "per-node limit is 8") {
			found = true
		}
	}
	if !found {
		t.Fatalf("CheckTopology(zero limits) = %#v, want default per-node limit 8 violation", got)
	}

	nodes := []NodeResources{{Name: "big", CPUs: 3, MemoryMB: 512, DiskGB: 5}}
	limits := DefaultTopologyLimits()
	limits.PerNode = Policy{MaxCPUs: 2, MaxMemoryMB: 16384, MaxDiskGB: 100}
	got = Default().CheckTopology(nodes, host, limits)
	found = false
	for _, violation := range got {
		if violation.Rule == "max_cpus" && strings.Contains(violation.Message, "per-node limit is 2") {
			found = true
		}
	}
	if !found {
		t.Fatalf("CheckTopology(PerNode override) = %#v, want max_cpus violation with limit 2", got)
	}
}
