package pipeline_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/whoisaliaga/vmforge/internal/catalog"
	"github.com/whoisaliaga/vmforge/internal/manifest"
	"github.com/whoisaliaga/vmforge/internal/pipeline"
	"github.com/whoisaliaga/vmforge/internal/topology"
	"github.com/whoisaliaga/vmforge/internal/verify"
)

func loadLabMonitoringExample(t *testing.T) topology.Topology {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "examples", "lab-monitoring.yaml"))
	if err != nil {
		t.Fatalf("read example lab-monitoring.yaml: %v", err)
	}
	top, parseErrors := topology.Parse(data)
	if len(parseErrors) > 0 {
		t.Fatalf("topology.Parse(lab-monitoring.yaml) errors = %v", parseErrors)
	}
	return top
}

// TestSmokeTopologyPrometheusScrapesExporters builds the lab-monitoring example
// with the embedded catalog and checks the prometheus role plus the cross-node
// reach from prometheus to both node-exporter nodes.
func TestSmokeTopologyPrometheusScrapesExporters(t *testing.T) {
	if os.Getenv("VMFORGE_SMOKE_TOPOLOGY") != "1" {
		t.Skip("set VMFORGE_SMOKE_TOPOLOGY=1 to run the real-VM topology smoke test")
	}

	totalStart := time.Now()
	beforeListeners := loopbackUDPPorts(t)
	cat, err := catalog.Default()
	if err != nil {
		t.Fatalf("catalog.Default() error = %v", err)
	}
	top := loadLabMonitoringExample(t)
	if errs := topology.Validate(top, cat); len(errs) > 0 {
		t.Fatalf("topology.Validate(lab-monitoring) errors = %v", errs)
	}
	expanded, err := topology.Expand(top, cat)
	if err != nil {
		t.Fatalf("topology.Expand(lab-monitoring) error = %v", err)
	}
	if len(expanded) != 3 {
		t.Fatalf("expanded nodes = %d, want 3 (exporter-1, exporter-2, prometheus)", len(expanded))
	}

	outDir := t.TempDir()
	workDir := smokeWorkDir(t)
	opts := pipeline.TopologyOptions{
		CacheDir:       smokeCacheDir(t),
		WorkDir:        workDir,
		OutputDir:      outDir,
		Catalog:        cat,
		Host:           smokeTopologyHost(),
		MaxParallel:    2,
		Prompt:         "prometheus scraping two node exporters",
		Model:          "offline",
		CompressImages: true,
	}

	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Minute)
	defer cancel()
	result, err := pipeline.RunTopology(ctx, top, opts)
	if err != nil {
		t.Fatalf("RunTopology() error = %v", err)
	}
	if !result.Verified {
		for _, check := range result.Checks {
			if !check.Passed {
				t.Errorf("failed check %s: expected %q, observed %q", check.ID, check.Expected, check.Observed)
			}
		}
		t.Fatal("RunTopology() Verified = false, want true")
	}
	if !result.AsBuiltVerified || len(result.AsBuiltChecks) == 0 {
		t.Fatalf("RunTopology() AsBuiltVerified/AsBuiltChecks = %t/%d, want true/non-empty", result.AsBuiltVerified, len(result.AsBuiltChecks))
	}
	assertSmokeChecksPassed(t, "build", result.Checks)
	assertSmokeChecksPassed(t, "as-built", result.AsBuiltChecks)

	wantChecks := []string{
		"prometheus/role.prometheus.systemd.prometheus.service",
		"prometheus/role.prometheus.listen.9090",
		"prometheus/role.prometheus.http.9090/-/ready",
		"exporter-1/role.node-exporter.systemd.node_exporter.service",
		"exporter-1/role.node-exporter.listen.9100",
		"exporter-1/role.node-exporter.http.9100/metrics",
		"exporter-2/role.node-exporter.systemd.node_exporter.service",
		"exporter-2/role.node-exporter.listen.9100",
		"exporter-2/role.node-exporter.http.9100/metrics",
		"reach.prometheus->exporter-1:tcp/9100",
		"reach.prometheus->exporter-2:tcp/9100",
	}
	for stage, checks := range map[string][]verify.Check{"live": result.Checks, "as-built": result.AsBuiltChecks} {
		byID := make(map[string]verify.Check, len(checks))
		for _, check := range checks {
			byID[check.ID] = check
		}
		for _, id := range wantChecks {
			check, ok := byID[id]
			if !ok {
				t.Errorf("%s checks missing %q", stage, id)
				continue
			}
			if !check.Passed {
				t.Errorf("%s check %s failed: expected %q, observed %q", stage, id, check.Expected, check.Observed)
			}
		}
	}

	stored, err := manifest.LoadTopology(result.ManifestPath)
	if err != nil {
		t.Fatalf("manifest.LoadTopology() error = %v", err)
	}
	if stored.Version != 2 || !stored.Verified || !stored.AsBuiltVerified || len(stored.AsBuiltChecks) == 0 {
		t.Errorf("stored manifest version/verified/as-built = %d/%t/%t/%d", stored.Version, stored.Verified, stored.AsBuiltVerified, len(stored.AsBuiltChecks))
	}
	foundExporter, foundPrometheus := false, false
	for _, entry := range stored.Catalog {
		switch entry.Role {
		case "node-exporter":
			foundExporter = true
		case "prometheus":
			foundPrometheus = true
		}
	}
	if !foundExporter || !foundPrometheus {
		t.Errorf("stored catalog entries = %#v, want node-exporter and prometheus", stored.Catalog)
	}
	for _, node := range []string{"exporter-1", "exporter-2", "prometheus"} {
		imagePath := filepath.Join(result.Dir, node+".qcow2")
		info, err := os.Stat(imagePath)
		if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
			t.Errorf("node image %q missing or empty: info=%v err=%v", imagePath, info, err)
		}
	}

	verifyWorkDir := smokeWorkDir(t)
	verifyStart := time.Now()
	offlineChecks, err := pipeline.RunTopologyVerify(ctx, result.Dir, pipeline.TopologyOptions{
		Catalog:     cat,
		WorkDir:     verifyWorkDir,
		MaxParallel: 2,
	})
	if err != nil {
		t.Fatalf("RunTopologyVerify() error = %v", err)
	}
	assertSmokeChecksPassed(t, "offline", offlineChecks)
	if len(offlineChecks) != len(result.Checks) {
		t.Errorf("RunTopologyVerify() returned %d checks, want %d", len(offlineChecks), len(result.Checks))
	}
	assertWorkDirCleaned(t, verifyWorkDir)
	t.Logf("offline lab-monitoring topology verify passed %d checks in %s", len(offlineChecks), time.Since(verifyStart))

	assertNoQEMUProcesses(t)
	assertNoNewLoopbackUDPListeners(t, beforeListeners)
	assertWorkDirCleaned(t, workDir)
	timings := result.Manifest.Timings
	t.Logf("lab-monitoring topology smoke verified %d live checks + %d as-built checks in %s (build %s, boot %s, verify %s, as-built %s)",
		len(result.Checks), len(result.AsBuiltChecks), time.Since(totalStart), timings.Build, timings.Boot, timings.Verify, timings.AsBuilt)
}
