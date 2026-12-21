package topology_test

import (
	"reflect"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/whoisaliaga/vmforge/internal/catalog"
	"github.com/whoisaliaga/vmforge/internal/spec"
	"github.com/whoisaliaga/vmforge/internal/topology"
)

const multiRoleMetric = `role: metric
version: 1
tier: curated
summary: Metrics provider
params:
  port:
    type: int
    min: 1
    max: 10000
    default: 9100
packages: [curl, jq]
actions:
  - do: systemd_enable
    unit: metric.service
  - do: write_template
    template: metric.tmpl
    dest: /etc/metric.conf
expose:
  - port: 9100
    proto: tcp
    name: metrics
provides:
  - name: metrics-endpoint
    via: metrics
checks:
  - kind: tcp_listen
    port: 9100
secrets:
  - name: metric_token
    bytes: 16
`

const multiRoleSidecar = `role: sidecar
version: 1
tier: curated
summary: Sidecar consumer
params:
  label:
    type: string
    pattern: "^[a-z]+$"
    default: "edge"
packages: [jq, vim]
actions:
  - do: write_template
    template: sidecar.tmpl
    dest: /etc/sidecar.conf
expose:
  - port: 9200
    proto: tcp
    name: api
provides:
  - name: sidecar-api
    via: api
requires: [metrics-endpoint]
checks:
  - kind: http_get
    port: 9200
    path: /x
    expect: [200]
secrets:
  - name: shared_token
    bytes: 32
`

const multiRoleConflictFileA = `role: cf-a
version: 1
tier: curated
summary: Conflict file A
actions:
  - do: write_template
    template: a.tmpl
    dest: /etc/shared.conf
`

const multiRoleConflictFileB = `role: cf-b
version: 1
tier: curated
summary: Conflict file B
actions:
  - do: write_template
    template: b.tmpl
    dest: /etc/shared.conf
`

const multiRoleConflictPortA = `role: cp-a
version: 1
tier: curated
summary: Conflict port A
expose:
  - port: 9100
    proto: tcp
    name: metrics
`

const multiRoleConflictPortB = `role: cp-b
version: 1
tier: curated
summary: Conflict port B
expose:
  - port: 9100
    proto: tcp
    name: node-metrics
`

const multiRoleConflictProvideA = `role: cv-a
version: 1
tier: curated
summary: Conflict provide A
expose:
  - port: 7000
    proto: tcp
    name: p
provides:
  - name: shared-cap
    via: p
`

const multiRoleConflictProvideB = `role: cv-b
version: 1
tier: curated
summary: Conflict provide B
expose:
  - port: 7000
    proto: tcp
    name: p
provides:
  - name: shared-cap
    via: p
`

func multiRoleCatalog(t *testing.T) *catalog.Catalog {
	t.Helper()
	fsys := fstest.MapFS{
		"roles/metric.yaml":  &fstest.MapFile{Data: []byte(multiRoleMetric)},
		"roles/sidecar.yaml": &fstest.MapFile{Data: []byte(multiRoleSidecar)},
		"roles/cf-a.yaml":    &fstest.MapFile{Data: []byte(multiRoleConflictFileA)},
		"roles/cf-b.yaml":    &fstest.MapFile{Data: []byte(multiRoleConflictFileB)},
		"roles/cp-a.yaml":    &fstest.MapFile{Data: []byte(multiRoleConflictPortA)},
		"roles/cp-b.yaml":    &fstest.MapFile{Data: []byte(multiRoleConflictPortB)},
		"roles/cv-a.yaml":    &fstest.MapFile{Data: []byte(multiRoleConflictProvideA)},
		"roles/cv-b.yaml":    &fstest.MapFile{Data: []byte(multiRoleConflictProvideB)},
	}
	cat, err := catalog.Load(fsys)
	if err != nil {
		t.Fatalf("catalog.Load(multi) error = %v", err)
	}
	return cat
}

func parseTopology(t *testing.T, yaml string) topology.Topology {
	t.Helper()
	parsed, errs := topology.Parse([]byte(yaml))
	if len(errs) != 0 {
		t.Fatalf("Parse() errors = %v", errs)
	}
	return parsed
}

func TestParseValidateMultiRoles(t *testing.T) {
	const yaml = `name: multi
nodes:
  - name: prov
    roles: [{name: metric}]
    resources: { cpus: 1, memory_mb: 512, disk_gb: 5 }
    networks: [lab]
  - name: hub
    roles:
      - name: metric
        params: { port: 9300 }
      - name: sidecar
        params: { label: edge }
    resources: { cpus: 1, memory_mb: 512, disk_gb: 5 }
    networks: [lab]
networks:
  - { name: lab, kind: isolated, cidr: 10.10.0.0/24 }
`
	tp := parseTopology(t, yaml)
	if len(tp.Nodes) != 2 || len(tp.Nodes[1].Roles) != 2 || tp.Nodes[1].Roles[0].Name != "metric" || tp.Nodes[1].Roles[1].Name != "sidecar" {
		t.Fatalf("parsed roles = %#v", tp.Nodes)
	}
	if errs := topology.Validate(tp, multiRoleCatalog(t)); len(errs) != 0 {
		t.Fatalf("Validate(multi roles) errors = %v", errs)
	}
}

func TestValidateNodeRoleFormErrors(t *testing.T) {
	tests := []struct {
		name        string
		nodeYAML    string
		wantField   string
		wantMessage string
	}{
		{
			name: "both role and roles",
			nodeYAML: `  - name: hub
    role: metric
    roles:
      - name: sidecar
    resources: { cpus: 1, memory_mb: 512, disk_gb: 5 }
`,
			wantField:   "nodes[0].role",
			wantMessage: "roles",
		},
		{
			name: "neither role nor roles",
			nodeYAML: `  - name: hub
    resources: { cpus: 1, memory_mb: 512, disk_gb: 5 }
`,
			wantField:   "nodes[0].role",
			wantMessage: "required",
		},
		{
			name: "duplicate role in list",
			nodeYAML: `  - name: hub
    roles:
      - name: metric
      - name: metric
    resources: { cpus: 1, memory_mb: 512, disk_gb: 5 }
`,
			wantField:   "nodes[0].roles[1].name",
			wantMessage: "duplicated",
		},
		{
			name: "unknown role in list",
			nodeYAML: `  - name: hub
    roles:
      - name: missing
    resources: { cpus: 1, memory_mb: 512, disk_gb: 5 }
`,
			wantField:   "nodes[0].roles[0].name",
			wantMessage: `unknown role "missing"`,
		},
		{
			name: "invalid params in roles list",
			nodeYAML: `  - name: hub
    roles:
      - name: metric
        params: { port: 99999 }
    resources: { cpus: 1, memory_mb: 512, disk_gb: 5 }
`,
			wantField:   "nodes[0].roles[0].params.port",
			wantMessage: "not exceed 10000",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tp := parseTopology(t, "name: multi\nnodes:\n"+tt.nodeYAML)
			errs := topology.Validate(tp, multiRoleCatalog(t))
			found := false
			for _, item := range errs {
				if item.Field == tt.wantField && strings.Contains(item.Message, tt.wantMessage) {
					found = true
				}
			}
			if !found {
				t.Fatalf("Validate() errors = %#v, want field %q with message containing %q", errs, tt.wantField, tt.wantMessage)
			}
		})
	}
}

func TestValidateMultiRolesConflicts(t *testing.T) {
	tests := []struct {
		name    string
		roles   [2]string
		wantSub []string
	}{
		{
			name:    "same file dest",
			roles:   [2]string{"cf-a", "cf-b"},
			wantSub: []string{"/etc/shared.conf"},
		},
		{
			name:    "same port proto different names",
			roles:   [2]string{"cp-a", "cp-b"},
			wantSub: []string{"9100"},
		},
		{
			name:    "duplicate provide capability",
			roles:   [2]string{"cv-a", "cv-b"},
			wantSub: []string{"shared-cap"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			yaml := `name: conflicts
nodes:
  - name: hub
    roles:
      - name: ` + tt.roles[0] + `
      - name: ` + tt.roles[1] + `
    resources: { cpus: 1, memory_mb: 512, disk_gb: 5 }
`
			tp := parseTopology(t, yaml)
			errs := topology.Validate(tp, multiRoleCatalog(t))
			if len(errs) == 0 {
				t.Fatal("Validate() accepted conflicting roles")
			}
			joined := ""
			for _, item := range errs {
				joined += item.Field + ": " + item.Message + "\n"
			}
			for _, fragment := range tt.wantSub {
				if !strings.Contains(joined, fragment) {
					t.Errorf("Validate() errors = %s, want fragment %q", joined, fragment)
				}
			}
		})
	}
}

func TestExpandMultiRoleMergedViewAndLinksBootOrder(t *testing.T) {
	const yaml = `name: multi
nodes:
  - name: prov
    roles:
      - name: metric
    count: 2
    resources: { cpus: 1, memory_mb: 512, disk_gb: 5 }
    networks: [lab]
  - name: hub
    roles:
      - name: metric
        params: { port: 9300 }
      - name: sidecar
    resources: { cpus: 1, memory_mb: 512, disk_gb: 5 }
    networks: [lab]
networks:
  - { name: lab, kind: isolated, cidr: 10.10.0.0/24 }
`
	cat := multiRoleCatalog(t)
	tp := parseTopology(t, yaml)
	expanded, err := topology.Expand(tp, cat)
	if err != nil {
		t.Fatalf("Expand() error = %v", err)
	}
	if len(expanded) != 3 {
		t.Fatalf("Expand() returned %d nodes, want 3", len(expanded))
	}
	hub := expanded[2]
	if hub.Name != "hub" {
		t.Fatalf("expanded[2].Name = %q, want hub", hub.Name)
	}
	if !reflect.DeepEqual(hub.Roles, []string{"metric", "sidecar"}) {
		t.Errorf("hub.Roles = %v, want ordered [metric sidecar]", hub.Roles)
	}
	if hub.Role != "metric" {
		t.Errorf("hub.Role compatibility = %q, want first role metric", hub.Role)
	}
	if !reflect.DeepEqual(hub.Provides, []string{"metrics-endpoint", "sidecar-api"}) {
		t.Errorf("hub.Provides = %v, want merged union", hub.Provides)
	}
	if !reflect.DeepEqual(hub.Requires, []string{"metrics-endpoint"}) {
		t.Errorf("hub.Requires = %v, want merged union", hub.Requires)
	}
	if hub.RoleParams["metric"]["port"] != 9300 {
		t.Errorf("hub.RoleParams[metric] = %#v, want resolved port 9300", hub.RoleParams["metric"])
	}
	if hub.RoleParams["sidecar"]["label"] != "edge" {
		t.Errorf("hub.RoleParams[sidecar] = %#v, want resolved default label", hub.RoleParams["sidecar"])
	}
	prov := expanded[0].Roles
	if len(prov) != 1 || prov[0] != "metric" {
		t.Errorf("prov-1.Roles = %v, want [metric]", expanded[0].Roles)
	}

	links, err := topology.Links(expanded, cat)
	if err != nil {
		t.Fatalf("Links() error = %v", err)
	}
	wantLinks := []topology.Link{
		{From: "hub", To: "prov-1", Capability: "metrics-endpoint", Proto: "tcp", Port: 9100, ToIP: "10.10.0.10"},
		{From: "hub", To: "prov-2", Capability: "metrics-endpoint", Proto: "tcp", Port: 9100, ToIP: "10.10.0.11"},
	}
	if !reflect.DeepEqual(links, wantLinks) {
		t.Fatalf("Links() = %#v, want %#v", links, wantLinks)
	}

	waves := topology.BootOrder(expanded)
	if len(waves) != 2 {
		t.Fatalf("BootOrder() returned %d waves, want 2: %#v", len(waves), waves)
	}
	if len(waves[0]) != 2 || len(waves[1]) != 1 || waves[1][0].Name != "hub" {
		t.Errorf("BootOrder() waves = %#v, want prov-1/2 then hub", waves)
	}
}

func TestBuildTemplateContext(t *testing.T) {
	const yaml = `name: context
nodes:
  - name: prov
    roles:
      - name: metric
    count: 2
    resources: { cpus: 1, memory_mb: 512, disk_gb: 5 }
    networks: [front, back]
  - name: hub
    roles:
      - name: metric
        params: { port: 9300 }
      - name: sidecar
        params: { label: edge }
    resources: { cpus: 1, memory_mb: 512, disk_gb: 5 }
    networks: [lab, front]
  - name: peer
    roles:
      - name: sidecar
    resources: { cpus: 1, memory_mb: 512, disk_gb: 5 }
    networks: [lab, front]
networks:
  - { name: lab, kind: isolated, cidr: 10.10.0.0/24 }
  - { name: front, kind: isolated, cidr: 10.20.0.0/24 }
  - { name: back, kind: isolated, cidr: 10.30.0.0/24 }
`
	cat := multiRoleCatalog(t)
	tp := parseTopology(t, yaml)
	expanded, err := topology.Expand(tp, cat)
	if err != nil {
		t.Fatalf("Expand() error = %v", err)
	}
	links, err := topology.Links(expanded, cat)
	if err != nil {
		t.Fatalf("Links() error = %v", err)
	}
	hub := expanded[2]
	if hub.Name != "hub" {
		t.Fatalf("expanded[2].Name = %q, want hub", hub.Name)
	}
	sidecar, _ := cat.Get("sidecar")
	resolvedSidecar, err := sidecar.Resolve(hub.RoleParams["sidecar"])
	if err != nil {
		t.Fatalf("Resolve(sidecar) error = %v", err)
	}
	secrets := map[string]string{"shared_token": "secret-value-32", "metric_token": "metric-secret-16"}
	ctx := topology.BuildTemplateContext(hub, resolvedSidecar, expanded, links, secrets)

	if ctx.Params["label"] != "edge" {
		t.Errorf("Params = %#v, want resolved sidecar params", ctx.Params)
	}
	if ctx.Self.Name != "hub" || ctx.Self.IP != "10.10.0.10" {
		t.Errorf("Self = %#v, want name hub and first IP 10.10.0.10", ctx.Self)
	}
	if !reflect.DeepEqual(ctx.Self.IPs, map[string]string{"lab": "10.10.0.10", "front": "10.20.0.12"}) {
		t.Errorf("Self.IPs = %#v", ctx.Self.IPs)
	}
	wantPeers := []topology.TemplateNode{{Name: "peer", IP: "10.10.0.11"}}
	if !reflect.DeepEqual(ctx.Peers, wantPeers) {
		t.Errorf("Peers = %#v, want same-role peer %#v", ctx.Peers, wantPeers)
	}
	wantProviders := map[string][]topology.TemplateProvider{
		"metrics-endpoint": {
			{Name: "prov-1", IP: "10.20.0.10", Port: 9100, Proto: "tcp"},
			{Name: "prov-2", IP: "10.20.0.11", Port: 9100, Proto: "tcp"},
		},
	}
	if !reflect.DeepEqual(ctx.Providers, wantProviders) {
		t.Errorf("Providers = %#v, want %#v", ctx.Providers, wantProviders)
	}
	wantSecrets := map[string]string{"shared_token": "secret-value-32"}
	if !reflect.DeepEqual(ctx.Secrets, wantSecrets) {
		t.Errorf("Secrets = %#v, want only shared_token declared by the role", ctx.Secrets)
	}

	metric, _ := cat.Get("metric")
	resolvedMetric, _ := metric.Resolve(hub.RoleParams["metric"])
	metricCtx := topology.BuildTemplateContext(hub, resolvedMetric, expanded, links, secrets)
	wantMetricPeers := []topology.TemplateNode{
		{Name: "prov-1", IP: "10.20.0.10"},
		{Name: "prov-2", IP: "10.20.0.11"},
	}
	if !reflect.DeepEqual(metricCtx.Peers, wantMetricPeers) {
		t.Errorf("metric Peers = %#v, want %#v", metricCtx.Peers, wantMetricPeers)
	}
	if len(metricCtx.Providers) != 0 {
		t.Errorf("metric Providers = %#v, want empty for role without requires", metricCtx.Providers)
	}
	if !reflect.DeepEqual(metricCtx.Secrets, map[string]string{"metric_token": "metric-secret-16"}) {
		t.Errorf("metric Secrets = %#v", metricCtx.Secrets)
	}
}

func TestExpandMultiRoleStillValidatesMergedRequiresProviderNetwork(t *testing.T) {
	const yaml = `name: net
nodes:
  - name: prov
    roles: [{name: metric}]
    resources: { cpus: 1, memory_mb: 512, disk_gb: 5 }
    networks: [front]
  - name: hub
    roles: [{name: metric}, {name: sidecar}]
    resources: { cpus: 1, memory_mb: 512, disk_gb: 5 }
    networks: [back]
networks:
  - { name: front, kind: isolated, cidr: 10.10.0.0/24 }
  - { name: back, kind: isolated, cidr: 10.20.0.0/24 }
`
	tp := parseTopology(t, yaml)
	errs := topology.Validate(tp, multiRoleCatalog(t))
	if len(errs) == 0 {
		t.Fatal("Validate() accepted a merged requirer with no shared network to its provider")
	}
	found := false
	for _, item := range errs {
		if item.Field == "nodes[1].requires" && strings.Contains(item.Message, "metrics-endpoint") && strings.Contains(item.Message, "network") {
			found = true
		}
	}
	if !found {
		t.Fatalf("Validate() errors = %#v, want shared-network error for merged requires", errs)
	}
}

// Keep spec import used even if future edits remove the explicit resource helper.
var _ = spec.Resources{}
