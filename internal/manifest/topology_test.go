package manifest_test

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/whoisaliaga/vmforge/internal/llm"
	"github.com/whoisaliaga/vmforge/internal/manifest"
	"github.com/whoisaliaga/vmforge/internal/spec"
	"github.com/whoisaliaga/vmforge/internal/topology"
	"github.com/whoisaliaga/vmforge/internal/verify"
)

func sampleTopologyManifest() manifest.TopologyManifest {
	costUSD := 0.001234
	return manifest.TopologyManifest{
		Version: 2,
		Prompt:  "two exporters and a scraper",
		Model:   "offline",
		Usage:   llm.TokenUsage{TokensIn: 100, TokensOut: 50, CacheTokens: 20},
		CostUSD: &costUSD,
		Topology: manifest.TopologySummary{
			Name:     "lab",
			Nodes:    []string{"exporter-1", "exporter-2", "scraper"},
			Networks: []string{"lab"},
			Spec: topology.Topology{
				Name: "lab",
				Nodes: []topology.Node{{
					Name:      "exporter",
					Role:      "node-exporter",
					Count:     2,
					Resources: spec.Resources{CPUs: 1, MemoryMB: 1024, DiskGB: 5},
					Networks:  []string{"lab"},
				}},
				Networks: []topology.Network{{Name: "lab", Kind: "isolated", CIDR: "10.10.0.0/24"}},
			},
			Expanded: []topology.ExpandedNode{
				{
					Name:      "exporter-1",
					Role:      "node-exporter",
					Resources: spec.Resources{CPUs: 1, MemoryMB: 1024, DiskGB: 5},
					Networks: []topology.Attachment{{
						Network: "lab", CIDR: "10.10.0.0/24", IP: "10.10.0.10", MAC: "52:54:00:aa:00:00",
					}},
					Provides: []string{"metrics-endpoint"},
				},
			},
			Links: []topology.Link{{
				From: "scraper", To: "exporter-1", Capability: "metrics-endpoint",
				Proto: "tcp", Port: 9100, ToIP: "10.10.0.10",
			}},
		},
		Catalog: []manifest.CatalogEntry{{
			Role:    "node-exporter",
			Version: 1,
			Tier:    "curated",
			Sources: []manifest.CatalogSource{{
				ID:     "node-exporter",
				Kind:   "archive",
				URL:    "https://github.com/prometheus/node_exporter/releases/download/v1.8.2/node_exporter-1.8.2.linux-amd64.tar.gz",
				SHA256: strings.Repeat("a", 64),
			}},
			Secrets: []string{"shared_token"},
		}},
		Network: manifest.NetworkSummary{Backend: "l2-repeater"},
		Nodes: []manifest.TopologyNodeManifest{{
			Name:          "exporter-1",
			Image:         "exporter-1.qcow2",
			ImageSHA256:   "image-sha",
			Base:          manifest.TopologyBase{Name: "ubuntu-24.04", SHA256: "base-sha"},
			Packages:      []manifest.PackageVersion{{Package: "curl", Version: "8.5.0-1ubuntu0.1"}},
			ActionsMarker: "ok",
			Checks: []verify.Check{{
				ID: "exporter-1/fw.default_deny", Kind: "firewall",
				Expected: "temporary undeclared listener unreachable from host",
				Observed: "temporary undeclared listener unreachable", Passed: true,
			}},
		}},
		CrossNodeChecks: []verify.Check{{
			ID: "reach.scraper->exporter-1:tcp/9100", Kind: "reach",
			Expected: "tcp/9100 on exporter-1 (10.10.0.10) reachable from scraper",
			Observed: "reachable", Passed: true,
		}},
		AsBuiltChecks: []verify.Check{{
			ID: "exporter-1/role.node-exporter.http.9100/metrics", Kind: "http_get",
			Expected: "HTTP 200", Observed: "HTTP 200", Passed: true,
		}},
		AsBuiltVerified: true,
		Retries:         0,
		Verified:        true,
		Timings: manifest.Timings{
			Total:   10 * time.Second,
			Build:   4 * time.Second,
			Boot:    3 * time.Second,
			Verify:  2 * time.Second,
			AsBuilt: 5 * time.Second,
		},
		BuildKeyFingerprint: "SHA256:build-key",
		Baseline:            append([]verify.Listener(nil), verify.DefaultBaseline...),
		CreatedAt:           time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC),
	}
}

func TestSaveLoadTopologyRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := manifest.PathForTopology(dir)
	if path != filepath.Join(dir, "manifest.json") {
		t.Fatalf("PathForTopology() = %q, want <dir>/manifest.json", path)
	}
	want := sampleTopologyManifest()

	if err := manifest.SaveTopology(path, want); err != nil {
		t.Fatalf("SaveTopology() error = %v", err)
	}
	encoded, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read saved topology manifest: %v", err)
	}
	if !bytes.HasPrefix(encoded, []byte("{\n  \"version\": 2,")) || !bytes.HasSuffix(encoded, []byte("\n")) {
		t.Fatalf("SaveTopology() did not write indented JSON with a trailing newline:\n%s", encoded)
	}
	for _, key := range []string{
		`"prompt"`, `"model"`, `"usage"`, `"tokens_in"`, `"cost_usd"`,
		`"topology"`, `"nodes"`, `"networks"`, `"spec"`, `"expanded"`, `"links"`,
		`"catalog"`, `"role"`, `"version"`, `"tier"`, `"sources"`, `"sha256"`, `"secrets"`, `"shared_token"`,
		`"network"`, `"backend"`, `"l2-repeater"`,
		`"image"`, `"image_sha256"`, `"base"`, `"packages"`, `"actions_marker"`, `"checks"`,
		`"cross_node_checks"`, `"retries"`, `"verified"`, `"timings"`, `"total"`, `"build"`, `"boot"`, `"verify"`,
		`"as_built"`, `"as_built_checks"`, `"as_built_verified"`,
		`"build_key_fingerprint"`, `"created_at"`,
	} {
		if !bytes.Contains(encoded, []byte(key)) {
			t.Errorf("saved JSON does not contain key %s", key)
		}
	}

	got, err := manifest.LoadTopology(path)
	if err != nil {
		t.Fatalf("LoadTopology() error = %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("LoadTopology() =\n%#v\nwant:\n%#v", got, want)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read manifest directory: %v", err)
	}
	if len(entries) != 1 || entries[0].Name() != "manifest.json" {
		t.Fatalf("SaveTopology() left temporary files behind: %v", entries)
	}
}

func TestDetectVersionDistinguishesV1AndV2(t *testing.T) {
	dir := t.TempDir()
	v1Path := filepath.Join(dir, "v1.manifest.json")
	if err := manifest.Save(v1Path, manifest.Manifest{Version: 1, Prompt: "v1"}); err != nil {
		t.Fatalf("Save(v1) error = %v", err)
	}
	v2Path := manifest.PathForTopology(dir)
	if err := manifest.SaveTopology(v2Path, sampleTopologyManifest()); err != nil {
		t.Fatalf("SaveTopology() error = %v", err)
	}

	if version, err := manifest.DetectVersion(v1Path); err != nil || version != 1 {
		t.Fatalf("DetectVersion(v1) = %d, %v; want 1, nil", version, err)
	}
	if version, err := manifest.DetectVersion(v2Path); err != nil || version != 2 {
		t.Fatalf("DetectVersion(v2) = %d, %v; want 2, nil", version, err)
	}
	if _, err := manifest.DetectVersion(filepath.Join(dir, "missing.json")); err == nil {
		t.Fatal("DetectVersion(missing) error = nil")
	}
	if _, err := manifest.LoadTopology(v1Path); err == nil || !strings.Contains(err.Error(), "version") {
		t.Fatalf("LoadTopology(v1) error = %v, want version error", err)
	}
	if err := manifest.SaveTopology(filepath.Join(dir, "invalid.json"), manifest.TopologyManifest{Version: 1}); err == nil {
		t.Fatal("SaveTopology() accepted version 1, want version error")
	}
}

func TestLoadLegacyTopologyManifestWithoutAsBuiltFields(t *testing.T) {
	dir := t.TempDir()
	path := manifest.PathForTopology(dir)
	legacy := `{
  "version": 2,
  "topology": {"name": "legacy-lab", "nodes": ["exporter-1"], "networks": ["lab"]},
  "nodes": [{"name": "exporter-1", "image": "exporter-1.qcow2", "image_sha256": "abc", "checks": []}],
  "cross_node_checks": [],
  "verified": true,
  "timings": {"total": 10000000000, "build": 4000000000, "boot": 3000000000, "verify": 2000000000}
}
`
	if err := os.WriteFile(path, []byte(legacy), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := manifest.LoadTopology(path)
	if err != nil {
		t.Fatalf("LoadTopology(legacy) error = %v", err)
	}
	if got.Version != 2 || !got.Verified || got.Topology.Name != "legacy-lab" {
		t.Fatalf("LoadTopology(legacy) = %#v, want version 2 verified manifest", got)
	}
	if got.AsBuiltVerified || got.AsBuiltChecks != nil || got.Timings.AsBuilt != 0 {
		t.Errorf("LoadTopology(legacy) as-built fields = %t/%#v/%s, want zero values", got.AsBuiltVerified, got.AsBuiltChecks, got.Timings.AsBuilt)
	}
}
