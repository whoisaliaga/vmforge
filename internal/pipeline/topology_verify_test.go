package pipeline_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/whoisaliaga/vmforge/internal/catalog"
	"github.com/whoisaliaga/vmforge/internal/manifest"
	"github.com/whoisaliaga/vmforge/internal/pipeline"
	"github.com/whoisaliaga/vmforge/internal/spec"
	"github.com/whoisaliaga/vmforge/internal/topology"
	"github.com/whoisaliaga/vmforge/internal/verify"
)

const fakeImageContent = "not a real qcow2 image; integrity is checked before boot"

func fakeTopologyForVerify(t *testing.T) (topology.Topology, *catalog.Catalog, []topology.ExpandedNode, []topology.Link) {
	t.Helper()
	cat, err := catalog.Default()
	if err != nil {
		t.Fatalf("catalog.Default() error = %v", err)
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
	links, err := topology.Links(expanded, cat)
	if err != nil {
		t.Fatalf("topology.Links() error = %v", err)
	}
	return top, cat, expanded, links
}

func fakeCatalogEntries(t *testing.T, cat *catalog.Catalog, expanded []topology.ExpandedNode) []manifest.CatalogEntry {
	t.Helper()
	role, ok := cat.Get(expanded[0].Role)
	if !ok {
		t.Fatalf("catalog role %q missing", expanded[0].Role)
	}
	sources := make([]manifest.CatalogSource, 0, len(role.Sources))
	for _, source := range role.Sources {
		sources = append(sources, manifest.CatalogSource{
			ID:          source.ID,
			Kind:        source.Kind,
			URL:         source.URL,
			SHA256:      source.SHA256,
			Commit:      source.Commit,
			Fingerprint: source.Fingerprint,
		})
	}
	return []manifest.CatalogEntry{{
		Role:    role.Role,
		Version: role.Version,
		Tier:    role.Tier,
		Sources: sources,
	}}
}

func writeFakeTopologyDir(t *testing.T, mutate func(t *testing.T, dir string, record *manifest.TopologyManifest)) string {
	t.Helper()
	top, cat, expanded, links := fakeTopologyForVerify(t)
	dir := t.TempDir()
	imagePath := filepath.Join(dir, expanded[0].Name+".qcow2")
	if err := os.WriteFile(imagePath, []byte(fakeImageContent), 0o600); err != nil {
		t.Fatalf("write fake image: %v", err)
	}
	imageHash, err := manifest.SHA256File(imagePath)
	if err != nil {
		t.Fatalf("hash fake image: %v", err)
	}
	nodeNames := make([]string, 0, len(expanded))
	for _, node := range expanded {
		nodeNames = append(nodeNames, node.Name)
	}
	record := manifest.TopologyManifest{
		Version: manifest.TopologyVersion,
		Topology: manifest.TopologySummary{
			Name:     top.Name,
			Nodes:    nodeNames,
			Networks: []string{"lab"},
			Spec:     top,
			Expanded: expanded,
			Links:    links,
		},
		Catalog: fakeCatalogEntries(t, cat, expanded),
		Network: manifest.NetworkSummary{Backend: manifest.NetworkBackendL2Repeater},
		Nodes: []manifest.TopologyNodeManifest{{
			Name:          expanded[0].Name,
			Image:         expanded[0].Name + ".qcow2",
			ImageSHA256:   imageHash,
			ActionsMarker: "ok",
			Checks:        []verify.Check{{ID: expanded[0].Name + "/fw.default_deny", Passed: true}},
		}},
		Verified: true,
		Baseline: append([]verify.Listener(nil), verify.DefaultBaseline...),
	}
	if mutate != nil {
		mutate(t, dir, &record)
	}
	if err := manifest.SaveTopology(manifest.PathForTopology(dir), record); err != nil {
		t.Fatalf("SaveTopology() error = %v", err)
	}
	return dir
}

func TestRunTopologyVerifyRejectsMissingManifest(t *testing.T) {
	dir := t.TempDir()
	_, err := pipeline.RunTopologyVerify(context.Background(), dir, pipeline.TopologyOptions{WorkDir: filepath.Join(t.TempDir(), "work")})
	if err == nil || !strings.Contains(err.Error(), "load topology manifest") {
		t.Fatalf("RunTopologyVerify(missing manifest) error = %v, want load topology manifest error", err)
	}
}

func TestRunTopologyVerifyRejectsWrongVersion(t *testing.T) {
	dir := t.TempDir()
	raw := []byte(`{"version":1,"topology":{"name":"lab"}}`)
	if err := os.WriteFile(manifest.PathForTopology(dir), raw, 0o600); err != nil {
		t.Fatalf("write version 1 manifest: %v", err)
	}
	_, err := pipeline.RunTopologyVerify(context.Background(), dir, pipeline.TopologyOptions{WorkDir: filepath.Join(t.TempDir(), "work")})
	if err == nil || !strings.Contains(err.Error(), "version") || !strings.Contains(err.Error(), "2") {
		t.Fatalf("RunTopologyVerify(wrong version) error = %v, want version 2 error", err)
	}
}

func TestRunTopologyVerifyRejectsHashMismatchBeforeBoot(t *testing.T) {
	dir := writeFakeTopologyDir(t, func(t *testing.T, dir string, record *manifest.TopologyManifest) {
		imagePath := filepath.Join(dir, record.Nodes[0].Image)
		info, err := os.Stat(imagePath)
		if err != nil {
			t.Fatalf("stat fake image: %v", err)
		}
		if err := os.WriteFile(imagePath, []byte(fakeImageContent+"tampered"), info.Mode()); err != nil {
			t.Fatalf("tamper fake image: %v", err)
		}
	})
	entriesBefore, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read dir before verify: %v", err)
	}
	workDir := filepath.Join(t.TempDir(), "work")
	_, err = pipeline.RunTopologyVerify(context.Background(), dir, pipeline.TopologyOptions{WorkDir: workDir})
	if err == nil {
		t.Fatal("RunTopologyVerify(tampered image) error = nil, want image sha256 mismatch")
	}
	for _, fragment := range []string{"exporter-1", "image sha256 mismatch"} {
		if !strings.Contains(err.Error(), fragment) {
			t.Errorf("RunTopologyVerify(tampered image) error = %v, want fragment %q", err, fragment)
		}
	}
	entriesAfter, readErr := os.ReadDir(dir)
	if readErr != nil {
		t.Fatalf("read dir after verify: %v", readErr)
	}
	if len(entriesAfter) != len(entriesBefore) {
		t.Errorf("RunTopologyVerify wrote into topology dir: before=%v after=%v", entriesBefore, entriesAfter)
	}
	if _, statErr := os.Stat(workDir); !os.IsNotExist(statErr) {
		t.Errorf("RunTopologyVerify created work dir before failing integrity: stat error = %v", statErr)
	}
}

func TestRunTopologyVerifyRejectsMissingImage(t *testing.T) {
	dir := writeFakeTopologyDir(t, func(t *testing.T, dir string, record *manifest.TopologyManifest) {
		if err := os.Remove(filepath.Join(dir, record.Nodes[0].Image)); err != nil {
			t.Fatalf("remove fake image: %v", err)
		}
	})
	workDir := filepath.Join(t.TempDir(), "work")
	_, err := pipeline.RunTopologyVerify(context.Background(), dir, pipeline.TopologyOptions{WorkDir: workDir})
	if err == nil || !strings.Contains(err.Error(), "exporter-1") || !strings.Contains(err.Error(), "exporter-1.qcow2") {
		t.Fatalf("RunTopologyVerify(missing image) error = %v, want node image error", err)
	}
	if _, statErr := os.Stat(workDir); !os.IsNotExist(statErr) {
		t.Errorf("RunTopologyVerify created work dir before failing missing image: stat error = %v", statErr)
	}
}

func TestRunTopologyVerifyRejectsCatalogDrift(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(t *testing.T, record *manifest.TopologyManifest)
		want   string
	}{
		{
			name: "role version",
			mutate: func(t *testing.T, record *manifest.TopologyManifest) {
				record.Catalog[0].Version = 99
			},
			want: "version",
		},
		{
			name: "pinned source",
			mutate: func(t *testing.T, record *manifest.TopologyManifest) {
				record.Catalog[0].Sources[0].SHA256 = strings.Repeat("0", 64)
			},
			want: "source",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := writeFakeTopologyDir(t, func(t *testing.T, _ string, record *manifest.TopologyManifest) {
				tt.mutate(t, record)
			})
			workDir := filepath.Join(t.TempDir(), "work")
			_, err := pipeline.RunTopologyVerify(context.Background(), dir, pipeline.TopologyOptions{WorkDir: workDir})
			if err == nil {
				t.Fatal("RunTopologyVerify(catalog drift) error = nil, want catalog changed")
			}
			for _, fragment := range []string{"catalog changed", tt.want} {
				if !strings.Contains(err.Error(), fragment) {
					t.Errorf("RunTopologyVerify(catalog drift) error = %v, want fragment %q", err, fragment)
				}
			}
			if _, statErr := os.Stat(workDir); !os.IsNotExist(statErr) {
				t.Errorf("RunTopologyVerify created work dir before detecting catalog drift: stat error = %v", statErr)
			}
		})
	}
}
