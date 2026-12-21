package topology_test

import (
	"strings"
	"testing"
	"testing/fstest"

	"github.com/whoisaliaga/vmforge/internal/catalog"
	"github.com/whoisaliaga/vmforge/internal/spec"
	"github.com/whoisaliaga/vmforge/internal/topology"
)

const testRoleController = `role: controller
version: 1
tier: curated
summary: Controller
params:
  port:
    type: int
    min: 1
    max: 10
    default: 5
expose:
  - port: 8080
    proto: tcp
    name: api
provides:
  - name: api
    via: api
`

const testRoleWorker = `role: worker
version: 1
tier: curated
summary: Worker
requires: [api]
`

const testRoleDB = `role: db
version: 1
tier: curated
summary: Database
expose:
  - port: 5432
    proto: tcp
    name: database
provides:
  - name: database
    via: database
`

const testRoleMulti = `role: multi
version: 1
tier: curated
summary: Multi capability consumer
requires: [database, api]
`

const testRoleCycleA = `role: cycle-a
version: 1
tier: curated
summary: Cycle A
expose:
  - port: 9001
    proto: tcp
    name: cap-a-port
provides:
  - name: cap-a
    via: cap-a-port
requires: [cap-b]
`

const testRoleCycleB = `role: cycle-b
version: 1
tier: curated
summary: Cycle B
expose:
  - port: 9002
    proto: tcp
    name: cap-b-port
provides:
  - name: cap-b
    via: cap-b-port
requires: [cap-a]
`

const testRoleOrphan = `role: orphan
version: 1
tier: curated
summary: Orphan
requires: [ghost]
`

const testRoleSelfish = `role: selfish
version: 1
tier: curated
summary: Self capability provider
expose:
  - port: 7000
    proto: tcp
    name: self
provides:
  - name: self-cap
    via: self
requires: [self-cap]
`

func testCatalog(t *testing.T) *catalog.Catalog {
	t.Helper()
	fsys := fstest.MapFS{
		"roles/controller.yaml": &fstest.MapFile{Data: []byte(testRoleController)},
		"roles/worker.yaml":     &fstest.MapFile{Data: []byte(testRoleWorker)},
		"roles/db.yaml":         &fstest.MapFile{Data: []byte(testRoleDB)},
		"roles/multi.yaml":      &fstest.MapFile{Data: []byte(testRoleMulti)},
		"roles/cycle-a.yaml":    &fstest.MapFile{Data: []byte(testRoleCycleA)},
		"roles/cycle-b.yaml":    &fstest.MapFile{Data: []byte(testRoleCycleB)},
		"roles/orphan.yaml":     &fstest.MapFile{Data: []byte(testRoleOrphan)},
		"roles/selfish.yaml":    &fstest.MapFile{Data: []byte(testRoleSelfish)},
	}
	cat, err := catalog.Load(fsys)
	if err != nil {
		t.Fatalf("catalog.Load() error = %v", err)
	}
	return cat
}

const validTopologyYAML = `name: lab
nodes:
  - name: control
    role: controller
    resources: { cpus: 1, memory_mb: 512, disk_gb: 5 }
    networks: [control]
  - name: worker
    role: worker
    count: 2
    resources: { cpus: 1, memory_mb: 512, disk_gb: 5 }
    networks: [control]
networks:
  - { name: control, kind: isolated, cidr: 10.10.0.0/24 }
`

func validTopology(t *testing.T) topology.Topology {
	t.Helper()
	parsed, errs := topology.Parse([]byte(validTopologyYAML))
	if len(errs) != 0 {
		t.Fatalf("Parse(valid) errors = %v", errs)
	}
	return parsed
}

func TestParseStrict(t *testing.T) {
	if got := validTopology(t); got.Name != "lab" || len(got.Nodes) != 2 || len(got.Networks) != 1 {
		t.Fatalf("Parse(valid) = %#v", got)
	}

	_, errs := topology.Parse([]byte(validTopologyYAML + "extra: true\n"))
	if len(errs) != 1 || errs[0].Field != "$" || !strings.Contains(errs[0].Message, "not found") {
		t.Fatalf("Parse(unknown field) errors = %#v, want one unknown-field error", errs)
	}

	_, errs = topology.Parse([]byte(validTopologyYAML + "---\nname: smuggled\n"))
	if len(errs) != 1 || errs[0].Field != "$" || !strings.Contains(errs[0].Message, "only one") {
		t.Fatalf("Parse(multiple docs) errors = %#v, want one multiple-document error", errs)
	}
}

func TestValidateValidTopology(t *testing.T) {
	got := topology.Validate(validTopology(t), testCatalog(t))
	if len(got) != 0 {
		t.Fatalf("Validate(valid) errors = %v", got)
	}
}

func TestValidateRules(t *testing.T) {
	tests := []struct {
		name        string
		mutate      func(*topology.Topology)
		wantField   string
		wantMessage string
	}{
		{
			name:        "topology name DNS label",
			mutate:      func(tp *topology.Topology) { tp.Name = "Bad_Name" },
			wantField:   "name",
			wantMessage: "must match",
		},
		{
			name:        "topology name required",
			mutate:      func(tp *topology.Topology) { tp.Name = "" },
			wantField:   "name",
			wantMessage: "required",
		},
		{
			name:        "node name DNS label",
			mutate:      func(tp *topology.Topology) { tp.Nodes[0].Name = "Control_1" },
			wantField:   "nodes[0].name",
			wantMessage: "must match",
		},
		{
			name: "duplicate base node names",
			mutate: func(tp *topology.Topology) {
				tp.Nodes[1].Name = tp.Nodes[0].Name
			},
			wantField:   "nodes[1].name",
			wantMessage: "duplicated",
		},
		{
			name: "expanded name collides with another node",
			mutate: func(tp *topology.Topology) {
				tp.Nodes = append(tp.Nodes, topology.Node{
					Name:      "worker-1",
					Role:      "db",
					Resources: spec.Resources{CPUs: 1, MemoryMB: 512, DiskGB: 5},
					Networks:  []string{"control"},
				})
			},
			wantField:   "nodes[2].name",
			wantMessage: "collides",
		},
		{
			name:        "count above maximum",
			mutate:      func(tp *topology.Topology) { tp.Nodes[0].Count = 17 },
			wantField:   "nodes[0].count",
			wantMessage: "at most 16",
		},
		{
			name:        "count negative",
			mutate:      func(tp *topology.Topology) { tp.Nodes[0].Count = -1 },
			wantField:   "nodes[0].count",
			wantMessage: "at least 1",
		},
		{
			name:        "unknown role",
			mutate:      func(tp *topology.Topology) { tp.Nodes[0].Role = "missing" },
			wantField:   "nodes[0].role",
			wantMessage: "unknown role",
		},
		{
			name:        "invalid role params",
			mutate:      func(tp *topology.Topology) { tp.Nodes[0].Params = map[string]any{"port": 99} },
			wantField:   "nodes[0].params.port",
			wantMessage: "not exceed 10",
		},
		{
			name:        "unknown param",
			mutate:      func(tp *topology.Topology) { tp.Nodes[0].Params = map[string]any{"extra": 1} },
			wantField:   "nodes[0].params.extra",
			wantMessage: "unknown",
		},
		{
			name:        "cpu minimum",
			mutate:      func(tp *topology.Topology) { tp.Nodes[0].Resources.CPUs = 0 },
			wantField:   "nodes[0].resources.cpus",
			wantMessage: "at least 1",
		},
		{
			name:        "memory minimum",
			mutate:      func(tp *topology.Topology) { tp.Nodes[0].Resources.MemoryMB = 255 },
			wantField:   "nodes[0].resources.memory_mb",
			wantMessage: "at least 256 MB",
		},
		{
			name:        "disk minimum",
			mutate:      func(tp *topology.Topology) { tp.Nodes[0].Resources.DiskGB = 1 },
			wantField:   "nodes[0].resources.disk_gb",
			wantMessage: "at least 2 GB",
		},
		{
			name:        "unknown network attachment",
			mutate:      func(tp *topology.Topology) { tp.Nodes[0].Networks = []string{"missing"} },
			wantField:   "nodes[0].networks[0]",
			wantMessage: "unknown network",
		},
		{
			name: "duplicate network attachment",
			mutate: func(tp *topology.Topology) {
				tp.Nodes[0].Networks = []string{"control", "control"}
			},
			wantField:   "nodes[0].networks[1]",
			wantMessage: "duplicated",
		},
		{
			name: "duplicate network names",
			mutate: func(tp *topology.Topology) {
				tp.Networks = append(tp.Networks, topology.Network{Name: "control", Kind: "isolated", CIDR: "10.20.0.0/24"})
			},
			wantField:   "networks[1].name",
			wantMessage: "duplicated",
		},
		{
			name:        "network kind must be isolated",
			mutate:      func(tp *topology.Topology) { tp.Networks[0].Kind = "bridged" },
			wantField:   "networks[0].kind",
			wantMessage: "isolated",
		},
		{
			name:        "network CIDR must be IPv4",
			mutate:      func(tp *topology.Topology) { tp.Networks[0].CIDR = "fd00::/64" },
			wantField:   "networks[0].cidr",
			wantMessage: "IPv4",
		},
		{
			name:        "network CIDR prefix too small",
			mutate:      func(tp *topology.Topology) { tp.Networks[0].CIDR = "10.10.0.0/15" },
			wantField:   "networks[0].cidr",
			wantMessage: "between /16 and /28",
		},
		{
			name:        "network CIDR prefix too large",
			mutate:      func(tp *topology.Topology) { tp.Networks[0].CIDR = "10.10.0.0/30" },
			wantField:   "networks[0].cidr",
			wantMessage: "between /16 and /28",
		},
		{
			// Static IPs start at base+10, which lies outside a /29 (8 addresses).
			name:        "network CIDR /29 cannot hold the first static IP",
			mutate:      func(tp *topology.Topology) { tp.Networks[0].CIDR = "10.10.0.0/29" },
			wantField:   "networks[0].cidr",
			wantMessage: "between /16 and /28",
		},
		{
			name:        "network CIDR invalid",
			mutate:      func(tp *topology.Topology) { tp.Networks[0].CIDR = "not-a-cidr" },
			wantField:   "networks[0].cidr",
			wantMessage: "valid CIDR",
		},
		{
			name: "missing required capability",
			mutate: func(tp *topology.Topology) {
				tp.Nodes[0].Role = "worker"
				tp.Nodes[0].Name = "lonely"
				tp.Nodes = tp.Nodes[:1]
			},
			wantField:   "nodes[0].requires",
			wantMessage: `requires capability "api"`,
		},
		{
			name: "orphan capability",
			mutate: func(tp *topology.Topology) {
				tp.Nodes = []topology.Node{{
					Name:      "solo",
					Role:      "orphan",
					Resources: spec.Resources{CPUs: 1, MemoryMB: 512, DiskGB: 5},
				}}
			},
			wantField:   "nodes[0].requires",
			wantMessage: "ghost",
		},
		{
			name: "dependency cycle",
			mutate: func(tp *topology.Topology) {
				tp.Nodes = []topology.Node{
					{Name: "a", Role: "cycle-a", Resources: spec.Resources{CPUs: 1, MemoryMB: 512, DiskGB: 5}, Networks: []string{"shared"}},
					{Name: "b", Role: "cycle-b", Resources: spec.Resources{CPUs: 1, MemoryMB: 512, DiskGB: 5}, Networks: []string{"shared"}},
				}
				tp.Networks = []topology.Network{{Name: "shared", Kind: "isolated", CIDR: "10.10.0.0/24"}}
			},
			wantField:   "nodes",
			wantMessage: "dependency cycle",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tp := validTopology(t)
			tt.mutate(&tp)
			got := topology.Validate(tp, testCatalog(t))
			found := false
			for _, item := range got {
				if item.Field == tt.wantField && strings.Contains(item.Message, tt.wantMessage) {
					found = true
				}
			}
			if !found {
				t.Fatalf("Validate() errors = %#v, want field %q with message containing %q", got, tt.wantField, tt.wantMessage)
			}
		})
	}
}

func TestValidateRequiresSharedNetwork(t *testing.T) {
	tp := validTopology(t)
	tp.Networks = append(tp.Networks, topology.Network{Name: "other", Kind: "isolated", CIDR: "10.20.0.0/24"})
	tp.Nodes[0].Networks = []string{"other"}
	got := topology.Validate(tp, testCatalog(t))
	found := false
	for _, item := range got {
		if item.Field == "nodes[1].requires" && strings.Contains(item.Message, "worker") &&
			strings.Contains(item.Message, "api") && strings.Contains(item.Message, "network") {
			found = true
		}
	}
	if !found {
		t.Fatalf("Validate() errors = %#v, want a shared-network error naming worker, api and network", got)
	}
}

func TestValidateMissingRequiresNamesRequiringNode(t *testing.T) {
	tp := validTopology(t)
	tp.Nodes = tp.Nodes[:1]
	tp.Nodes[0].Name = "lonely"
	tp.Nodes[0].Role = "worker"
	tp.Networks = nil
	tp.Nodes[0].Networks = nil
	got := topology.Validate(tp, testCatalog(t))
	if len(got) != 1 {
		t.Fatalf("Validate() errors = %#v", got)
	}
	if !strings.Contains(got[0].Message, "lonely") || !strings.Contains(got[0].Message, "api") {
		t.Fatalf("Validate() error = %q, want both node and capability named", got[0].Message)
	}
}

func mustExpand(t *testing.T, yaml string) []topology.ExpandedNode {
	t.Helper()
	tp, errs := topology.Parse([]byte(yaml))
	if len(errs) != 0 {
		t.Fatalf("Parse() errors = %v", errs)
	}
	nodes, err := topology.Expand(tp, testCatalog(t))
	if err != nil {
		t.Fatalf("Expand() error = %v", err)
	}
	return nodes
}

func TestExpandNamingIPsAndMACs(t *testing.T) {
	const yaml = `name: expand-lab
nodes:
  - name: web
    role: controller
    count: 2
    resources: { cpus: 1, memory_mb: 512, disk_gb: 5 }
    networks: [front, back]
  - name: db
    role: db
    resources: { cpus: 2, memory_mb: 1024, disk_gb: 10 }
    networks: [back]
networks:
  - { name: front, kind: isolated, cidr: 10.10.0.0/24 }
  - { name: back, kind: isolated, cidr: 10.20.0.0/24 }
`
	nodes := mustExpand(t, yaml)
	if len(nodes) != 3 {
		t.Fatalf("Expand() returned %d nodes, want 3: %#v", len(nodes), nodes)
	}
	wantNames := []string{"web-1", "web-2", "db"}
	for i, want := range wantNames {
		if nodes[i].Name != want {
			t.Fatalf("expanded node[%d].Name = %q, want %q", i, nodes[i].Name, want)
		}
	}
	if nodes[0].Role != "controller" || nodes[0].Params["port"] != 5 {
		t.Fatalf("web-1 role/params = %q/%#v, want resolved default port 5", nodes[0].Role, nodes[0].Params)
	}
	if nodes[2].Resources.MemoryMB != 1024 || nodes[2].Resources.DiskGB != 10 {
		t.Fatalf("db resources = %#v", nodes[2].Resources)
	}

	wantAttachments := []struct {
		node    string
		network string
		ip      string
		mac     string
	}{
		{node: "web-1", network: "front", ip: "10.10.0.10", mac: "52:54:00:aa:00:00"},
		{node: "web-1", network: "back", ip: "10.20.0.10", mac: "52:54:00:aa:00:01"},
		{node: "web-2", network: "front", ip: "10.10.0.11", mac: "52:54:00:aa:00:02"},
		{node: "web-2", network: "back", ip: "10.20.0.11", mac: "52:54:00:aa:00:03"},
		{node: "db", network: "back", ip: "10.20.0.12", mac: "52:54:00:aa:00:04"},
	}
	pos := 0
	for _, node := range nodes {
		for _, attachment := range node.Networks {
			if pos >= len(wantAttachments) {
				t.Fatalf("unexpected extra attachment on %s: %#v", node.Name, attachment)
			}
			want := wantAttachments[pos]
			if node.Name != want.node || attachment.Network != want.network || attachment.IP != want.ip || attachment.MAC != want.mac {
				t.Fatalf("attachment[%d] = %s/%s ip=%s mac=%s, want %s/%s ip=%s mac=%s",
					pos, node.Name, attachment.Network, attachment.IP, attachment.MAC,
					want.node, want.network, want.ip, want.mac)
			}
			if attachment.MAC == "52:54:00:12:34:56" {
				t.Fatal("expanded attachment reused the management NIC MAC")
			}
			pos++
		}
	}
	if pos != len(wantAttachments) {
		t.Fatalf("got %d attachments, want %d", pos, len(wantAttachments))
	}

	again := mustExpand(t, yaml)
	for i := range nodes {
		if nodes[i].Name != again[i].Name || len(nodes[i].Networks) != len(again[i].Networks) {
			t.Fatalf("Expand() is not deterministic at node %d", i)
		}
		for j := range nodes[i].Networks {
			if nodes[i].Networks[j] != again[i].Networks[j] {
				t.Fatalf("Expand() is not deterministic at attachment %d/%d: %#v vs %#v", i, j, nodes[i].Networks[j], again[i].Networks[j])
			}
		}
	}
}

func TestExpandErrorsWhenNetworkIsExhausted(t *testing.T) {
	const yaml = `name: exhausted
nodes:
  - { name: n1, role: db, resources: { cpus: 1, memory_mb: 512, disk_gb: 5 }, networks: [small] }
  - { name: n2, role: db, resources: { cpus: 1, memory_mb: 512, disk_gb: 5 }, networks: [small] }
  - { name: n3, role: db, resources: { cpus: 1, memory_mb: 512, disk_gb: 5 }, networks: [small] }
  - { name: n4, role: db, resources: { cpus: 1, memory_mb: 512, disk_gb: 5 }, networks: [small] }
  - { name: n5, role: db, resources: { cpus: 1, memory_mb: 512, disk_gb: 5 }, networks: [small] }
  - { name: n6, role: db, resources: { cpus: 1, memory_mb: 512, disk_gb: 5 }, networks: [small] }
networks:
  - { name: small, kind: isolated, cidr: 10.30.0.0/28 }
`
	tp, errs := topology.Parse([]byte(yaml))
	if len(errs) != 0 {
		t.Fatalf("Parse() errors = %v", errs)
	}
	if _, err := topology.Expand(tp, testCatalog(t)); err == nil {
		t.Fatal("Expand() succeeded on an exhausted network")
	} else if !strings.Contains(err.Error(), "small") {
		t.Fatalf("Expand() error = %v, want network name in message", err)
	}
}

func TestExpandRejectsInvalidTopology(t *testing.T) {
	tp := validTopology(t)
	tp.Networks = nil
	tp.Nodes = tp.Nodes[:1]
	tp.Nodes[0].Name = "lonely"
	tp.Nodes[0].Role = "worker"
	tp.Nodes[0].Networks = nil
	if _, err := topology.Expand(tp, testCatalog(t)); err == nil {
		t.Fatal("Expand() accepted an invalid topology")
	}
}

func TestBootOrderWaves(t *testing.T) {
	const yaml = `name: waves
nodes:
  - { name: worker, role: worker, count: 2, resources: { cpus: 1, memory_mb: 512, disk_gb: 5 }, networks: [lab] }
  - { name: control, role: controller, resources: { cpus: 1, memory_mb: 512, disk_gb: 5 }, networks: [lab] }
  - { name: data, role: db, resources: { cpus: 1, memory_mb: 512, disk_gb: 5 }, networks: [lab] }
networks:
  - { name: lab, kind: isolated, cidr: 10.10.0.0/24 }
`
	nodes := mustExpand(t, yaml)
	waves := topology.BootOrder(nodes)
	if len(waves) != 2 {
		t.Fatalf("BootOrder() returned %d waves, want 2: %#v", len(waves), waves)
	}
	waveNames := func(wave []topology.ExpandedNode) []string {
		names := make([]string, len(wave))
		for i, node := range wave {
			names[i] = node.Name
		}
		return names
	}
	if got := waveNames(waves[0]); strings.Join(got, ",") != "control,data" {
		t.Fatalf("wave[0] = %v, want [control data]", got)
	}
	if got := waveNames(waves[1]); strings.Join(got, ",") != "worker-1,worker-2" {
		t.Fatalf("wave[1] = %v, want [worker-1 worker-2]", got)
	}
}

func TestLinksOrderingPortsAndSharedNetworkIP(t *testing.T) {
	const yaml = `name: links-lab
nodes:
  - name: ctl
    role: controller
    count: 2
    resources: { cpus: 1, memory_mb: 512, disk_gb: 5 }
    networks: [back, front]
  - name: multi
    role: multi
    resources: { cpus: 1, memory_mb: 512, disk_gb: 5 }
    networks: [front, back]
  - name: data
    role: db
    resources: { cpus: 1, memory_mb: 512, disk_gb: 5 }
    networks: [back]
networks:
  - { name: front, kind: isolated, cidr: 10.10.0.0/24 }
  - { name: back, kind: isolated, cidr: 10.20.0.0/24 }
`
	nodes := mustExpand(t, yaml)
	links, err := topology.Links(nodes, testCatalog(t))
	if err != nil {
		t.Fatalf("Links() error = %v", err)
	}
	want := []topology.Link{
		{From: "multi", To: "ctl-1", Capability: "api", Proto: "tcp", Port: 8080, ToIP: "10.10.0.10"},
		{From: "multi", To: "ctl-2", Capability: "api", Proto: "tcp", Port: 8080, ToIP: "10.10.0.11"},
		{From: "multi", To: "data", Capability: "database", Proto: "tcp", Port: 5432, ToIP: "10.20.0.13"},
	}
	if len(links) != len(want) {
		t.Fatalf("Links() returned %d links, want %d: %#v", len(links), len(want), links)
	}
	for i := range want {
		if links[i] != want[i] {
			t.Errorf("link[%d] = %#v, want %#v", i, links[i], want[i])
		}
	}

	again, err := topology.Links(nodes, testCatalog(t))
	if err != nil {
		t.Fatalf("second Links() error = %v", err)
	}
	if strings.Join(linkStrings(links), "|") != strings.Join(linkStrings(again), "|") {
		t.Fatal("Links() is not deterministic")
	}
}

func TestLinksNeverLinkNodeToItself(t *testing.T) {
	nodes := []topology.ExpandedNode{{
		Name:     "solo",
		Role:     "selfish",
		Networks: []topology.Attachment{{Network: "lab", IP: "10.10.0.10"}},
	}}
	links, err := topology.Links(nodes, testCatalog(t))
	if err != nil {
		t.Fatalf("Links() error = %v", err)
	}
	if len(links) != 0 {
		t.Fatalf("Links() = %#v, want no self-link", links)
	}
}

func TestLinksRejectProviderWithoutSharedNetwork(t *testing.T) {
	nodes := []topology.ExpandedNode{
		{Name: "ctl", Role: "controller", Networks: []topology.Attachment{{Network: "front", IP: "10.10.0.10"}}},
		{Name: "worker", Role: "worker", Networks: []topology.Attachment{{Network: "back", IP: "10.20.0.10"}}},
	}
	_, err := topology.Links(nodes, testCatalog(t))
	if err == nil || !strings.Contains(err.Error(), "api") || !strings.Contains(err.Error(), "network") {
		t.Fatalf("Links() error = %v, want capability and shared-network context", err)
	}
}

func linkStrings(links []topology.Link) []string {
	out := make([]string, len(links))
	for i, link := range links {
		out[i] = link.From + "->" + link.To + ":" + link.Capability + ":" + link.Proto + ":" + link.ToIP
	}
	return out
}
