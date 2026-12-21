package pipeline_test

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/whoisaliaga/vmforge/internal/build"
	"github.com/whoisaliaga/vmforge/internal/catalog"
	"github.com/whoisaliaga/vmforge/internal/manifest"
	"github.com/whoisaliaga/vmforge/internal/pipeline"
	"github.com/whoisaliaga/vmforge/internal/policy"
	"github.com/whoisaliaga/vmforge/internal/runner"
	"github.com/whoisaliaga/vmforge/internal/spec"
	"github.com/whoisaliaga/vmforge/internal/topology"
	"github.com/whoisaliaga/vmforge/internal/verify"
)

// smokeNodeExporterRoleYAML is identical to the embedded node-exporter role.
const smokeNodeExporterRoleYAML = `role: node-exporter
version: 1
tier: curated
summary: Prometheus node exporter metrics endpoint on TCP 9100
sources:
  - id: node-exporter
    kind: archive
    url: https://github.com/prometheus/node_exporter/releases/download/v1.8.2/node_exporter-1.8.2.linux-amd64.tar.gz
    sha256: 6809dd0b3ec45fd6e992c19071d6b5253aed3ead7bf0686885a51d85c6643c66
actions:
  - do: fetch_archive
    source: node-exporter
    dest: /opt/node_exporter
    strip_components: 1
  - do: write_template
    template: node-exporter.service
    dest: /etc/systemd/system/node_exporter.service
  - do: systemd_enable
    unit: node_exporter.service
expose:
  - port: 9100
    proto: tcp
    name: metrics
provides:
  - name: metrics-endpoint
    via: metrics
checks:
  - kind: systemd_active
    unit: node_exporter.service
  - kind: tcp_listen
    port: 9100
  - kind: http_get
    port: 9100
    path: /metrics
    expect: [200]
`

const smokeScraperRoleYAML = `role: scraper
version: 1
tier: curated
summary: Test-only metrics scraper client
requires:
  - metrics-endpoint
`

const smokeNodeExporterSHA = "6809dd0b3ec45fd6e992c19071d6b5253aed3ead7bf0686885a51d85c6643c66"

// Pinned from https://github.com/prometheus/node_exporter/releases/download/v1.8.2/sha256sums.txt
// (downloaded and hashed with sha256sum; the tarball line matches smokeNodeExporterSHA).
const smokeChecksumsSHA = "1f966f0d9ade0c8fccc6774d64e39df9c33b5470e1dc66d299c7eae064f63140"

const smokeActionsProbeRoleYAML = `role: actions-probe
version: 1
tier: curated
summary: Test-only probe role for typed actions
sources:
  - id: checksums
    kind: file
    url: https://github.com/prometheus/node_exporter/releases/download/v1.8.2/sha256sums.txt
    sha256: ` + smokeChecksumsSHA + `
  - id: node-exporter
    kind: archive
    url: https://github.com/prometheus/node_exporter/releases/download/v1.8.2/node_exporter-1.8.2.linux-amd64.tar.gz
    sha256: ` + smokeNodeExporterSHA + `
actions:
  - do: fetch_file
    source: checksums
    dest: /opt/probe/sha256sums.txt
    mode: "0644"
  - do: selfsigned_cert
    cn: probe.lab
    cert: /etc/vmforge/tls/probe.crt
    key: /etc/vmforge/tls/probe.key
    days: 30
  - do: fetch_archive
    source: node-exporter
    dest: /opt/node_exporter
    strip_components: 1
  - do: write_template
    template: node-exporter.service
    dest: /etc/systemd/system/node_exporter.service
  - do: systemd_enable
    unit: node_exporter.service
  - do: systemd_restart
    unit: node_exporter.service
expose:
  - port: 9100
    proto: tcp
    name: metrics
checks:
  - kind: file_sha256
    path: /opt/probe/sha256sums.txt
    sha256: ` + smokeChecksumsSHA + `
  - kind: systemd_active
    unit: node_exporter.service
`

func smokeTopologyCatalog(t *testing.T, nodeExporterYAML string) *catalog.Catalog {
	t.Helper()
	fsys := fstest.MapFS{
		"roles/node-exporter.yaml": &fstest.MapFile{Data: []byte(nodeExporterYAML)},
		"roles/scraper.yaml":       &fstest.MapFile{Data: []byte(smokeScraperRoleYAML)},
	}
	cat, err := catalog.Load(fsys)
	if err != nil {
		t.Fatalf("catalog.Load(smoke) error = %v", err)
	}
	return cat
}

func smokeTopology() topology.Topology {
	resources := spec.Resources{CPUs: 1, MemoryMB: 1024, DiskGB: 5}
	return topology.Topology{
		Name: "lab",
		Networks: []topology.Network{
			{Name: "lab", Kind: "isolated", CIDR: "10.10.0.0/24"},
		},
		Nodes: []topology.Node{
			{Name: "exporter", Role: "node-exporter", Count: 2, Resources: resources, Networks: []string{"lab"}},
			{Name: "scraper", Role: "scraper", Resources: resources, Networks: []string{"lab"}},
		},
	}
}

func smokeWorkDir(t *testing.T) string {
	t.Helper()
	// Keep overlays off the RAM-backed /tmp tmpfs; the output directory stays
	// under /tmp as required by the smoke acceptance.
	dir, err := os.MkdirTemp("/var/tmp", "vmforge-topology-work-*")
	if err != nil {
		dir = t.TempDir()
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func smokeCacheDir(t *testing.T) string {
	t.Helper()
	if cacheDir := os.Getenv("VMFORGE_CACHE_DIR"); cacheDir != "" {
		return cacheDir
	}
	cacheDir, err := build.DefaultCacheDir()
	if err != nil {
		t.Fatalf("resolve default cache directory: %v", err)
	}
	return cacheDir
}

func smokeTopologyHost() *policy.Host {
	// /tmp is a RAM-backed tmpfs whose free space is smaller than the sum of
	// virtual DiskGB values; the real budget gate is covered by unit tests.
	return &policy.Host{CPUs: 16, MemAvailableMB: 8192, DiskFreeGB: 100}
}

func loopbackUDPPorts(t *testing.T) map[int]struct{} {
	t.Helper()
	data, err := os.ReadFile("/proc/net/udp")
	if err != nil {
		t.Skipf("cannot read /proc/net/udp: %v", err)
	}
	ports := make(map[int]struct{})
	for _, line := range strings.Split(string(data), "\n")[1:] {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		local := fields[1]
		hostPort := strings.Split(local, ":")
		if len(hostPort) != 2 || !strings.EqualFold(hostPort[0], "0100007F") {
			continue
		}
		port, err := strconv.ParseInt(hostPort[1], 16, 32)
		if err != nil {
			continue
		}
		ports[int(port)] = struct{}{}
	}
	return ports
}

func assertNoNewLoopbackUDPListeners(t *testing.T, before map[int]struct{}) {
	t.Helper()
	after := loopbackUDPPorts(t)
	for port := range after {
		if _, existed := before[port]; existed {
			continue
		}
		t.Errorf("loopback UDP listener remains after RunTopology on port %d", port)
	}
}

func assertWorkDirCleaned(t *testing.T, workDir string) {
	t.Helper()
	entries, err := os.ReadDir(workDir)
	if err != nil {
		if os.IsNotExist(err) {
			return
		}
		t.Fatalf("read work dir %q after RunTopology: %v", workDir, err)
	}
	if len(entries) != 0 {
		t.Errorf("work dir %q still contains artifacts after RunTopology: %v", workDir, entries)
	}
}

func TestSmokeTopologyThreeVMs(t *testing.T) {
	if os.Getenv("VMFORGE_SMOKE_TOPOLOGY") != "1" {
		t.Skip("set VMFORGE_SMOKE_TOPOLOGY=1 to run the real-VM topology smoke test")
	}

	totalStart := time.Now()
	beforeListeners := loopbackUDPPorts(t)
	cat := smokeTopologyCatalog(t, smokeNodeExporterRoleYAML)
	outDir := t.TempDir()
	workDir := smokeWorkDir(t)
	opts := pipeline.TopologyOptions{
		CacheDir:    smokeCacheDir(t),
		WorkDir:     workDir,
		OutputDir:   outDir,
		Catalog:     cat,
		Host:        smokeTopologyHost(),
		MaxParallel: 3,
		Prompt:      "two exporters and a scraper",
		Model:       "offline",
		// The test output directory is RAM-backed tmpfs: keep three images small.
		CompressImages: true,
	}

	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Minute)
	defer cancel()
	result, err := pipeline.RunTopology(ctx, smokeTopology(), opts)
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
	if len(result.AsBuiltChecks) == 0 {
		t.Fatal("RunTopology() AsBuiltChecks is empty, want as-built checks")
	}
	for _, check := range result.AsBuiltChecks {
		if !check.Passed {
			t.Errorf("failed as-built check %s: expected %q, observed %q", check.ID, check.Expected, check.Observed)
		}
	}
	if !result.AsBuiltVerified {
		t.Error("RunTopology() AsBuiltVerified = false, want true")
	}
	if result.Dir != filepath.Join(outDir, "lab") {
		t.Errorf("result.Dir = %q, want %q", result.Dir, filepath.Join(outDir, "lab"))
	}
	if result.ManifestPath != filepath.Join(result.Dir, "manifest.json") {
		t.Errorf("result.ManifestPath = %q, want manifest.json inside topology dir", result.ManifestPath)
	}

	checksByID := make(map[string]verify.Check, len(result.Checks))
	for _, check := range result.Checks {
		checksByID[check.ID] = check
	}
	nodeNames := []string{"exporter-1", "exporter-2", "scraper"}
	for _, node := range nodeNames {
		for _, suffix := range []string{
			"fw.default_deny", "fw.allow.tcp/22", "port.tcp/22.listen",
			"ssh.password_auth_off", "ssh.root_login_off",
			"user.deploy.exists", "user.deploy.sudo", "user.deploy.key_login",
			"net.eth0.up", "net.eth0.addr", "net.net0.addr",
		} {
			id := node + "/" + suffix
			check, ok := checksByID[id]
			if !ok {
				t.Errorf("missing expected check %q", id)
				continue
			}
			if !check.Passed {
				t.Errorf("check %s failed: expected %q, observed %q", id, check.Expected, check.Observed)
			}
		}
	}
	for _, node := range []string{"exporter-1", "exporter-2"} {
		for _, suffix := range []string{
			"svc.node_exporter.service",
			"fw.allow.tcp/9100", "port.tcp/9100.listen",
			"role.node-exporter.systemd.node_exporter.service",
			"role.node-exporter.listen.9100",
			"role.node-exporter.http.9100/metrics",
		} {
			id := node + "/" + suffix
			check, ok := checksByID[id]
			if !ok {
				t.Errorf("missing expected check %q", id)
				continue
			}
			if !check.Passed {
				t.Errorf("check %s failed: expected %q, observed %q", id, check.Expected, check.Observed)
			}
		}
	}
	for _, reachID := range []string{
		"reach.scraper->exporter-1:tcp/9100",
		"reach.scraper->exporter-2:tcp/9100",
	} {
		check, ok := checksByID[reachID]
		if !ok {
			t.Errorf("missing expected reach check %q", reachID)
			continue
		}
		if !check.Passed {
			t.Errorf("reach check %s failed: expected %q, observed %q", reachID, check.Expected, check.Observed)
		}
	}
	for _, check := range result.Checks {
		if !check.Passed {
			t.Errorf("check %s failed: expected %q, observed %q", check.ID, check.Expected, check.Observed)
		}
	}

	for _, node := range nodeNames {
		imagePath := filepath.Join(result.Dir, node+".qcow2")
		info, err := os.Stat(imagePath)
		if err != nil {
			t.Fatalf("stat node image %q: %v", imagePath, err)
		}
		if !info.Mode().IsRegular() || info.Size() == 0 {
			t.Errorf("node image %q is not a non-empty regular file: mode=%v size=%d", imagePath, info.Mode(), info.Size())
		}
		t.Logf("node image %s: %.1f MiB", node+".qcow2", float64(info.Size())/(1024*1024))
	}
	if info, err := os.Stat(result.ManifestPath); err != nil || !info.Mode().IsRegular() {
		t.Fatalf("manifest %q missing or not regular: info=%v err=%v", result.ManifestPath, info, err)
	}

	if version, err := manifest.DetectVersion(result.ManifestPath); err != nil || version != 2 {
		t.Errorf("DetectVersion(manifest) = %d, %v; want 2, nil", version, err)
	}
	stored, err := manifest.LoadTopology(result.ManifestPath)
	if err != nil {
		t.Fatalf("LoadTopology() error = %v", err)
	}
	if stored.Version != 2 || !stored.Verified {
		t.Errorf("stored manifest version/verified = %d/%v, want 2/true", stored.Version, stored.Verified)
	}
	if !stored.AsBuiltVerified || len(stored.AsBuiltChecks) == 0 {
		t.Errorf("stored manifest as-built verified/checks = %t/%d, want true/non-empty", stored.AsBuiltVerified, len(stored.AsBuiltChecks))
	}
	for _, check := range stored.AsBuiltChecks {
		if !check.Passed {
			t.Errorf("stored manifest failed as-built check %s: expected %q, observed %q", check.ID, check.Expected, check.Observed)
		}
	}
	if stored.Network.Backend != "l2-repeater" {
		t.Errorf("stored manifest network backend = %q, want l2-repeater", stored.Network.Backend)
	}
	if stored.Topology.Name != "lab" || len(stored.Topology.Nodes) != 3 || len(stored.Topology.Networks) != 1 {
		t.Errorf("stored topology summary = %#v", stored.Topology)
	}
	if len(stored.Nodes) != 3 {
		t.Fatalf("stored manifest has %d nodes, want 3", len(stored.Nodes))
	}
	nodesByName := make(map[string]manifest.TopologyNodeManifest, len(stored.Nodes))
	for _, node := range stored.Nodes {
		nodesByName[node.Name] = node
		imagePath := filepath.Join(result.Dir, node.Image)
		hash, err := manifest.SHA256File(imagePath)
		if err != nil {
			t.Errorf("hash stored image %q: %v", imagePath, err)
			continue
		}
		if node.ImageSHA256 != hash {
			t.Errorf("manifest image_sha256 for %q = %q, want %q", node.Name, node.ImageSHA256, hash)
		}
		if node.ActionsMarker != "ok" {
			t.Errorf("manifest actions_marker for %q = %q, want ok", node.Name, node.ActionsMarker)
		}
		if node.Base.Name != spec.SupportedBase || node.Base.SHA256 != build.Catalog[spec.SupportedBase].SHA256 {
			t.Errorf("manifest base for %q = %#v", node.Name, node.Base)
		}
		if len(node.Checks) == 0 {
			t.Errorf("manifest node %q has no checks", node.Name)
		}
	}
	for _, node := range nodeNames {
		if _, ok := nodesByName[node]; !ok {
			t.Errorf("stored manifest missing node %q", node)
		}
	}
	if len(stored.CrossNodeChecks) != 2 {
		t.Errorf("stored cross_node_checks = %d, want 2", len(stored.CrossNodeChecks))
	}
	foundExporterCatalog := false
	foundScraperCatalog := false
	for _, entry := range stored.Catalog {
		switch entry.Role {
		case "node-exporter":
			foundExporterCatalog = true
			if entry.Version != 1 || entry.Tier != "curated" {
				t.Errorf("node-exporter catalog entry = %#v", entry)
			}
			if len(entry.Sources) != 1 || entry.Sources[0].ID != "node-exporter" || entry.Sources[0].SHA256 != smokeNodeExporterSHA {
				t.Errorf("node-exporter pinned sources = %#v", entry.Sources)
			}
		case "scraper":
			foundScraperCatalog = true
			if entry.Version != 1 || entry.Tier != "curated" {
				t.Errorf("scraper catalog entry = %#v", entry)
			}
		}
	}
	if !foundExporterCatalog || !foundScraperCatalog {
		t.Errorf("stored catalog entries = %#v, want node-exporter and scraper", stored.Catalog)
	}

	verifyWorkDir := smokeWorkDir(t)
	verifyStart := time.Now()
	offlineChecks, err := pipeline.RunTopologyVerify(ctx, result.Dir, pipeline.TopologyOptions{
		Catalog:     cat,
		WorkDir:     verifyWorkDir,
		MaxParallel: 3,
	})
	if err != nil {
		t.Fatalf("RunTopologyVerify() error = %v", err)
	}
	if len(offlineChecks) != len(result.Checks) {
		t.Errorf("RunTopologyVerify() returned %d checks, want %d", len(offlineChecks), len(result.Checks))
	}
	for _, check := range offlineChecks {
		if !check.Passed {
			t.Errorf("offline check %s failed: expected %q, observed %q", check.ID, check.Expected, check.Observed)
		}
	}
	assertWorkDirCleaned(t, verifyWorkDir)
	for _, node := range stored.Nodes {
		hash, hashErr := manifest.SHA256File(filepath.Join(result.Dir, node.Image))
		if hashErr != nil {
			t.Errorf("hash node image %q after offline verify: %v", node.Image, hashErr)
			continue
		}
		if hash != node.ImageSHA256 {
			t.Errorf("image %q changed after offline verify: got %s, want %s", node.Image, hash, node.ImageSHA256)
		}
	}
	t.Logf("offline topology verify passed %d checks in %s", len(offlineChecks), time.Since(verifyStart))

	mismatchDir := t.TempDir()
	manifestBytes, err := os.ReadFile(result.ManifestPath)
	if err != nil {
		t.Fatalf("read manifest for mismatch copy: %v", err)
	}
	if err := os.WriteFile(filepath.Join(mismatchDir, manifest.TopologyManifestFileName), manifestBytes, 0o600); err != nil {
		t.Fatalf("write manifest copy: %v", err)
	}
	copiedImage := stored.Nodes[0].Image
	copyFileForSmoke(t, filepath.Join(result.Dir, copiedImage), filepath.Join(mismatchDir, copiedImage))
	flipOneByteForSmoke(t, filepath.Join(mismatchDir, copiedImage))
	mismatchWorkDir := filepath.Join(t.TempDir(), "work")
	mismatchStart := time.Now()
	_, mismatchErr := pipeline.RunTopologyVerify(ctx, mismatchDir, pipeline.TopologyOptions{
		Catalog: cat,
		WorkDir: mismatchWorkDir,
	})
	if mismatchErr == nil {
		t.Fatal("RunTopologyVerify(tampered copy) error = nil, want image sha256 mismatch")
	}
	for _, fragment := range []string{"image sha256 mismatch", stored.Nodes[0].Name} {
		if !strings.Contains(mismatchErr.Error(), fragment) {
			t.Errorf("RunTopologyVerify(tampered copy) error = %v, want fragment %q", mismatchErr, fragment)
		}
	}
	if _, statErr := os.Stat(mismatchWorkDir); !os.IsNotExist(statErr) {
		t.Errorf("RunTopologyVerify created a work dir before rejecting a hash mismatch: stat error = %v", statErr)
	}
	t.Logf("negative offline verify failed closed in %s: %v", time.Since(mismatchStart), mismatchErr)

	assertNoQEMUProcesses(t)
	assertNoNewLoopbackUDPListeners(t, beforeListeners)
	assertWorkDirCleaned(t, workDir)
	timings := result.Manifest.Timings
	t.Logf("topology smoke verified %d live checks + %d as-built checks in %s (build %s, boot %s, verify %s, as-built %s)",
		len(result.Checks), len(result.AsBuiltChecks), time.Since(totalStart), timings.Build, timings.Boot, timings.Verify, timings.AsBuilt)
}

func TestSmokeTopologyActionsProbe(t *testing.T) {
	if os.Getenv("VMFORGE_SMOKE_TOPOLOGY") != "1" {
		t.Skip("set VMFORGE_SMOKE_TOPOLOGY=1 to run the real-VM topology smoke test")
	}

	totalStart := time.Now()
	beforeListeners := loopbackUDPPorts(t)
	fsys := fstest.MapFS{
		"roles/actions-probe.yaml": &fstest.MapFile{Data: []byte(smokeActionsProbeRoleYAML)},
	}
	cat, err := catalog.Load(fsys)
	if err != nil {
		t.Fatalf("catalog.Load(actions-probe) error = %v", err)
	}
	resources := spec.Resources{CPUs: 1, MemoryMB: 1024, DiskGB: 5}
	top := topology.Topology{
		Name: "probe",
		Networks: []topology.Network{
			{Name: "lab", Kind: "isolated", CIDR: "10.10.0.0/24"},
		},
		Nodes: []topology.Node{
			{Name: "probe", Role: "actions-probe", Resources: resources, Networks: []string{"lab"}},
		},
	}
	outDir := t.TempDir()
	workDir := smokeWorkDir(t)
	opts := pipeline.TopologyOptions{
		CacheDir:       smokeCacheDir(t),
		WorkDir:        workDir,
		OutputDir:      outDir,
		Catalog:        cat,
		Host:           smokeTopologyHost(),
		MaxParallel:    1,
		Prompt:         "actions probe",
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

	expected := map[string]string{
		"probe/role.actions-probe.file./opt/probe/sha256sums.txt": smokeChecksumsSHA,
		"probe/role.actions-probe.systemd.node_exporter.service":  "active",
	}
	for stage, checks := range map[string][]verify.Check{"live": result.Checks, "as-built": result.AsBuiltChecks} {
		byID := make(map[string]verify.Check, len(checks))
		for _, check := range checks {
			byID[check.ID] = check
		}
		for id, wantObserved := range expected {
			check, ok := byID[id]
			if !ok {
				t.Errorf("%s checks missing %q", stage, id)
				continue
			}
			if !check.Passed || check.Observed != wantObserved {
				t.Errorf("%s check %s = passed %t observed %q, want passed true observed %q", stage, id, check.Passed, check.Observed, wantObserved)
			}
		}
	}

	stored, err := manifest.LoadTopology(result.ManifestPath)
	if err != nil {
		t.Fatalf("LoadTopology() error = %v", err)
	}
	if !stored.Verified || !stored.AsBuiltVerified || len(stored.AsBuiltChecks) == 0 {
		t.Errorf("stored manifest verified/as-built/checks = %t/%t/%d, want true/true/non-empty", stored.Verified, stored.AsBuiltVerified, len(stored.AsBuiltChecks))
	}
	if len(stored.Nodes) != 1 || stored.Nodes[0].Name != "probe" || stored.Nodes[0].ActionsMarker != "ok" {
		t.Fatalf("stored nodes = %#v", stored.Nodes)
	}
	imagePath := filepath.Join(result.Dir, stored.Nodes[0].Image)
	if info, err := os.Stat(imagePath); err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		t.Fatalf("node image %q missing or empty: info=%v err=%v", imagePath, info, err)
	}
	assertNoQEMUProcesses(t)
	assertNoNewLoopbackUDPListeners(t, beforeListeners)
	assertWorkDirCleaned(t, workDir)
	timings := result.Manifest.Timings
	t.Logf("actions probe topology smoke verified %d live checks + %d as-built checks in %s (build %s, boot %s, verify %s, as-built %s)",
		len(result.Checks), len(result.AsBuiltChecks), time.Since(totalStart), timings.Build, timings.Boot, timings.Verify, timings.AsBuilt)
}

func copyFileForSmoke(t *testing.T, source, destination string) {
	t.Helper()
	in, err := os.Open(source)
	if err != nil {
		t.Fatalf("open image for copy %q: %v", source, err)
	}
	defer func() { _ = in.Close() }()
	out, err := os.Create(destination)
	if err != nil {
		t.Fatalf("create image copy %q: %v", destination, err)
	}
	if _, copyErr := io.Copy(out, in); copyErr != nil {
		_ = out.Close()
		t.Fatalf("copy image %q to %q: %v", source, destination, copyErr)
	}
	if closeErr := out.Close(); closeErr != nil {
		t.Fatalf("close image copy %q: %v", destination, closeErr)
	}
}

func flipOneByteForSmoke(t *testing.T, path string) {
	t.Helper()
	file, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		t.Fatalf("open image copy for tamper %q: %v", path, err)
	}
	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		t.Fatalf("stat image copy %q: %v", path, err)
	}
	offset := info.Size() / 2
	var buffer [1]byte
	if _, readErr := file.ReadAt(buffer[:], offset); readErr != nil {
		_ = file.Close()
		t.Fatalf("read byte from image copy %q at %d: %v", path, offset, readErr)
	}
	buffer[0] ^= 0xff
	if _, writeErr := file.WriteAt(buffer[:], offset); writeErr != nil {
		_ = file.Close()
		t.Fatalf("write tampered byte to image copy %q at %d: %v", path, offset, writeErr)
	}
	if closeErr := file.Close(); closeErr != nil {
		t.Fatalf("close tampered image copy %q: %v", path, closeErr)
	}
}

func TestSmokeTopologyWrongPinFailsClosed(t *testing.T) {
	if os.Getenv("VMFORGE_SMOKE_TOPOLOGY") != "1" {
		t.Skip("set VMFORGE_SMOKE_TOPOLOGY=1 to run the real-VM topology smoke test")
	}

	totalStart := time.Now()
	beforeListeners := loopbackUDPPorts(t)
	wrongYAML := strings.Replace(smokeNodeExporterRoleYAML, smokeNodeExporterSHA, strings.Repeat("0", 64), 1)
	if wrongYAML == smokeNodeExporterRoleYAML {
		t.Fatal("test setup: failed to replace node-exporter sha256 pin")
	}
	cat := smokeTopologyCatalog(t, wrongYAML)
	outDir := t.TempDir()
	workDir := smokeWorkDir(t)
	opts := pipeline.TopologyOptions{
		CacheDir:    smokeCacheDir(t),
		WorkDir:     workDir,
		OutputDir:   outDir,
		Catalog:     cat,
		Host:        smokeTopologyHost(),
		MaxParallel: 3,
	}

	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Minute)
	defer cancel()
	_, runErr := pipeline.RunTopology(ctx, smokeTopology(), opts)
	if runErr == nil {
		t.Fatal("RunTopology() error = nil, want actions failure with wrong sha256 pin")
	}
	if !errors.Is(runErr, runner.ErrActionsFailed) {
		t.Errorf("RunTopology() error = %v, want errors.Is(runner.ErrActionsFailed)", runErr)
	}
	if !strings.Contains(runErr.Error(), "exporter") {
		t.Errorf("RunTopology() error = %v, want failing exporter node name", runErr)
	}

	var manifestFiles []string
	var imageFiles []string
	walkErr := filepath.WalkDir(outDir, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			return nil
		}
		switch entry.Name() {
		case "manifest.json":
			manifestFiles = append(manifestFiles, path)
		}
		if strings.HasSuffix(entry.Name(), ".qcow2") {
			imageFiles = append(imageFiles, path)
		}
		return nil
	})
	if walkErr != nil {
		t.Fatalf("walk output dir %q: %v", outDir, walkErr)
	}
	if len(manifestFiles) != 0 {
		t.Errorf("failed RunTopology left manifest files in OutputDir: %v", manifestFiles)
	}
	if len(imageFiles) != 0 {
		t.Errorf("failed RunTopology left flattened images in OutputDir: %v", imageFiles)
	}
	assertNoQEMUProcesses(t)
	assertNoNewLoopbackUDPListeners(t, beforeListeners)
	assertWorkDirCleaned(t, workDir)
	t.Logf("negative topology smoke failed closed in %s: %v", time.Since(totalStart), runErr)
}
