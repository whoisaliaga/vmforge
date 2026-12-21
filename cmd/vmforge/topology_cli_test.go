package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/whoisaliaga/vmforge/internal/catalog"
	"github.com/whoisaliaga/vmforge/internal/llm"
	"github.com/whoisaliaga/vmforge/internal/manifest"
	"github.com/whoisaliaga/vmforge/internal/pipeline"
	"github.com/whoisaliaga/vmforge/internal/spec"
	"github.com/whoisaliaga/vmforge/internal/topology"
	"github.com/whoisaliaga/vmforge/internal/verify"
)

const cliTinyTopology = `name: tiny
networks:
  - name: lab
    kind: isolated
    cidr: 10.10.0.0/24
nodes:
  - name: exporter
    role: node-exporter
    resources: { cpus: 1, memory_mb: 512, disk_gb: 5 }
    networks: [lab]
`

func writeCLIFile(t *testing.T, name, contents string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestValidateTopologyExample(t *testing.T) {
	path := filepath.Join("..", "..", "examples", "lab-exporters.yaml")
	var stdout, stderr bytes.Buffer
	gotCode := run([]string{"validate", path}, &stdout, &stderr)
	if gotCode != 0 || stderr.String() != "" {
		t.Fatalf("run(validate %s) = code %d, stderr %q; want code 0 and empty stderr", path, gotCode, stderr.String())
	}
	if !strings.HasPrefix(stdout.String(), "OK\n") {
		t.Fatalf("validate topology stdout = %q, want leading OK line", stdout.String())
	}
	summary := strings.TrimSpace(strings.TrimPrefix(stdout.String(), "OK\n"))
	for _, fragment := range []string{"lab-exporters", "nodes: 2", "networks: 1", "cpus: 2", "memory_mb: 2048"} {
		if !strings.Contains(summary, fragment) {
			t.Errorf("validate topology summary %q does not contain %q", summary, fragment)
		}
	}
	if strings.Contains(summary, "\n") {
		t.Errorf("validate topology summary is not one line: %q", summary)
	}
}

func TestValidateTopologyErrorsAndRouting(t *testing.T) {
	tests := []struct {
		name       string
		contents   string
		wantStderr []string
	}{
		{
			name:       "unknown top-level field routes to topology parser",
			contents:   cliTinyTopology + "runcmd: [/bin/true]\n",
			wantStderr: []string{"$:", "runcmd"},
		},
		{
			name: "unknown role",
			contents: `name: tiny
nodes:
  - name: bad
    role: nope
    resources: { cpus: 1, memory_mb: 512, disk_gb: 5 }
`,
			wantStderr: []string{`nodes[0].role: unknown role "nope"`},
		},
		{
			name: "missing name",
			contents: `nodes:
  - name: bad
    role: node-exporter
    resources: { cpus: 1, memory_mb: 512, disk_gb: 5 }
`,
			wantStderr: []string{"name: name is required"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := writeCLIFile(t, "topology.yaml", tt.contents)
			var stdout, stderr bytes.Buffer
			gotCode := run([]string{"validate", path}, &stdout, &stderr)
			if gotCode != 1 || stdout.String() != "" {
				t.Fatalf("run(validate invalid topology) = code %d, stdout %q; want code 1 and empty stdout", gotCode, stdout.String())
			}
			for _, fragment := range tt.wantStderr {
				if !strings.Contains(stderr.String(), fragment) {
					t.Errorf("validate invalid topology stderr = %q, want fragment %q", stderr.String(), fragment)
				}
			}
		})
	}
}

func TestValidateTopologyBudgetRejected(t *testing.T) {
	contents := `name: hungry
nodes:
  - name: huge
    role: node-exporter
    resources: { cpus: 1, memory_mb: 100000, disk_gb: 5 }
`
	path := writeCLIFile(t, "hungry.yaml", contents)
	var stdout, stderr bytes.Buffer
	gotCode := run([]string{"validate", path}, &stdout, &stderr)
	if gotCode != 1 || stdout.String() != "" {
		t.Fatalf("run(validate over-budget topology) = code %d, stdout %q; want code 1 and empty stdout", gotCode, stdout.String())
	}
	for _, fragment := range []string{"nodes[0].memory_mb:", "resources.memory_mb:", "(rule:"} {
		if !strings.Contains(stderr.String(), fragment) {
			t.Errorf("validate over-budget stderr = %q, want fragment %q", stderr.String(), fragment)
		}
	}
}

func TestValidateTinyTopologyFitsHost(t *testing.T) {
	path := writeCLIFile(t, "tiny.yaml", cliTinyTopology)
	var stdout, stderr bytes.Buffer
	gotCode := run([]string{"validate", path}, &stdout, &stderr)
	if gotCode != 0 || stderr.String() != "" {
		t.Fatalf("run(validate tiny) = code %d, stderr %q; want code 0 and empty stderr", gotCode, stderr.String())
	}
	if !strings.HasPrefix(stdout.String(), "OK\n") || !strings.Contains(stdout.String(), "nodes: 1") || !strings.Contains(stdout.String(), "memory_mb: 512") {
		t.Errorf("validate tiny stdout = %q", stdout.String())
	}
}

func sampleCLITopologyManifest(t *testing.T) manifest.TopologyManifest {
	t.Helper()
	cat, err := catalog.Default()
	if err != nil {
		t.Fatalf("catalog.Default() error = %v", err)
	}
	role, ok := cat.Get("node-exporter")
	if !ok {
		t.Fatal("node-exporter role missing")
	}
	top := topology.Topology{
		Name: "lab",
		Networks: []topology.Network{{
			Name: "lab", Kind: "isolated", CIDR: "10.10.0.0/24",
		}},
		Nodes: []topology.Node{{
			Name:      "exporter-1",
			Role:      "node-exporter",
			Resources: spec.Resources{CPUs: 1, MemoryMB: 1024, DiskGB: 5},
			Networks:  []string{"lab"},
		}},
	}
	expanded, err := topology.Expand(top, cat)
	if err != nil {
		t.Fatalf("topology.Expand() error = %v", err)
	}
	sources := make([]manifest.CatalogSource, 0, len(role.Sources))
	for _, source := range role.Sources {
		sources = append(sources, manifest.CatalogSource{
			ID: source.ID, Kind: source.Kind, URL: source.URL, SHA256: source.SHA256,
		})
	}
	return manifest.TopologyManifest{
		Version: manifest.TopologyVersion,
		Topology: manifest.TopologySummary{
			Name:     top.Name,
			Nodes:    []string{"exporter-1"},
			Networks: []string{"lab"},
			Spec:     top,
			Expanded: expanded,
		},
		Catalog: []manifest.CatalogEntry{{
			Role: role.Role, Version: role.Version, Tier: role.Tier, Sources: sources,
		}},
		Network: manifest.NetworkSummary{Backend: manifest.NetworkBackendL2Repeater},
		Nodes: []manifest.TopologyNodeManifest{{
			Name:          "exporter-1",
			Image:         "exporter-1.qcow2",
			ImageSHA256:   strings.Repeat("a", 64),
			ActionsMarker: "ok",
			Checks: []verify.Check{
				{ID: "exporter-1/fw.default_deny", Passed: true},
				{ID: "exporter-1/port.tcp/22.listen", Passed: false},
			},
		}},
		CrossNodeChecks: []verify.Check{{ID: "reach.a->b:tcp/9100", Passed: true}},
		Verified:        true,
		Baseline:        append([]verify.Listener(nil), verify.DefaultBaseline...),
	}
}

func TestVerifyCommandRoutesTopologyDirectory(t *testing.T) {
	dir := t.TempDir()
	record := sampleCLITopologyManifest(t)
	record.Nodes[0].ImageSHA256 = strings.Repeat("b", 64)
	if err := os.WriteFile(filepath.Join(dir, record.Nodes[0].Image), []byte("dummy image"), 0o600); err != nil {
		t.Fatalf("write dummy image: %v", err)
	}
	if err := manifest.SaveTopology(manifest.PathForTopology(dir), record); err != nil {
		t.Fatalf("SaveTopology() error = %v", err)
	}
	var stdout, stderr bytes.Buffer
	gotCode := run([]string{"verify", dir}, &stdout, &stderr)
	if gotCode != 1 || stdout.String() != "" {
		t.Fatalf("run(verify topology dir) = code %d, stdout %q; want code 1 and empty stdout", gotCode, stdout.String())
	}
	for _, fragment := range []string{"image sha256 mismatch", "exporter-1"} {
		if !strings.Contains(stderr.String(), fragment) {
			t.Errorf("verify topology stderr = %q, want fragment %q", stderr.String(), fragment)
		}
	}
}

func TestManifestCommandPrintsTopologySummary(t *testing.T) {
	dir := t.TempDir()
	record := sampleCLITopologyManifest(t)
	record.Timings.Total = 10 * time.Second
	if err := manifest.SaveTopology(manifest.PathForTopology(dir), record); err != nil {
		t.Fatalf("SaveTopology() error = %v", err)
	}
	var stdout, stderr bytes.Buffer
	gotCode := run([]string{"manifest", dir}, &stdout, &stderr)
	if gotCode != 0 || stderr.String() != "" {
		t.Fatalf("run(manifest topology dir) = code %d, stderr %q; want code 0 and empty stderr", gotCode, stderr.String())
	}
	for _, fragment := range []string{
		"name: lab",
		"verified: true",
		"networks: lab",
		"node-exporter",
		"exporter-1",
		record.Nodes[0].ImageSHA256,
		"timings:",
		"checks: 2 passed, 1 failed",
	} {
		if !strings.Contains(stdout.String(), fragment) {
			t.Errorf("manifest topology summary = %q, want fragment %q", stdout.String(), fragment)
		}
	}
}

func TestBuildFromTopologyDoesNotConstructGenerator(t *testing.T) {
	path := writeCLIFile(t, "invalid-topology.yaml", `name: bad
nodes:
  - name: bad
    role: nope
    resources: { cpus: 1, memory_mb: 512, disk_gb: 5 }
`)
	calls := 0
	root := newRootCommandWithGenerator(func(string) (llm.SpecGenerator, error) {
		calls++
		return nil, errors.New("unexpected generator construction")
	})
	var stdout, stderr bytes.Buffer
	root.SetOut(&stdout)
	root.SetErr(&stderr)
	root.SetArgs([]string{"build", "--from", path})
	if err := root.Execute(); !errors.Is(err, errValidation) {
		t.Fatalf("build --from invalid topology error = %v, want errValidation", err)
	}
	if calls != 0 {
		t.Errorf("generator factory calls = %d, want 0", calls)
	}
	if !strings.Contains(stderr.String(), `unknown role "nope"`) {
		t.Errorf("build --from invalid topology stderr = %q, want topology validation error", stderr.String())
	}
}

func TestPrintTopologyBuildSummaryListsAsBuiltChecks(t *testing.T) {
	result := pipeline.TopologyResult{
		Dir: "out/lab", ManifestPath: "out/lab/manifest.json", Verified: false,
		Checks: []verify.Check{{ID: "exporter/fw.default_deny", Passed: true}},
		AsBuiltChecks: []verify.Check{
			{ID: "exporter/fw.default_deny", Passed: true},
			{ID: "exporter/role.node-exporter.http.9100/metrics", Expected: "HTTP 200", Observed: "connection refused", Passed: false},
		},
		Manifest: manifest.TopologyManifest{
			Version: manifest.TopologyVersion,
			Nodes:   []manifest.TopologyNodeManifest{{Name: "exporter", Image: "exporter.qcow2"}},
		},
	}
	var output bytes.Buffer
	printTopologyBuildSummary(&output, result)
	for _, fragment := range []string{
		"verified: false",
		"checks: 1 passed, 0 failed",
		"failed as-built: exporter/role.node-exporter.http.9100/metrics",
		"  expected: HTTP 200",
		"  observed: connection refused",
		"as-built: 1 passed, 1 failed",
	} {
		if !strings.Contains(output.String(), fragment) {
			t.Errorf("printTopologyBuildSummary() = %q, want fragment %q", output.String(), fragment)
		}
	}
}

func TestManifestCommandShowsTopologyAsBuiltVerdict(t *testing.T) {
	dir := t.TempDir()
	record := sampleCLITopologyManifest(t)
	record.Timings.AsBuilt = 7 * time.Second
	record.AsBuiltVerified = true
	record.AsBuiltChecks = []verify.Check{
		{ID: "exporter-1/fw.default_deny", Passed: true},
		{ID: "exporter-1/port.tcp/9100.listen", Passed: true},
	}
	if err := manifest.SaveTopology(manifest.PathForTopology(dir), record); err != nil {
		t.Fatalf("SaveTopology() error = %v", err)
	}
	var stdout, stderr bytes.Buffer
	gotCode := run([]string{"manifest", dir}, &stdout, &stderr)
	if gotCode != 0 || stderr.String() != "" {
		t.Fatalf("run(manifest topology dir) = code %d, stderr %q; want code 0 and empty stderr", gotCode, stderr.String())
	}
	for _, fragment := range []string{
		"as-built verified: true",
		"as-built checks: 2 passed, 0 failed",
		"as-built 7s",
	} {
		if !strings.Contains(stdout.String(), fragment) {
			t.Errorf("manifest topology summary = %q, want fragment %q", stdout.String(), fragment)
		}
	}
}
