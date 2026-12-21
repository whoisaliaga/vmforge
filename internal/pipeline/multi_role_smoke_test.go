package pipeline_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/whoisaliaga/vmforge/internal/catalog"
	"github.com/whoisaliaga/vmforge/internal/manifest"
	"github.com/whoisaliaga/vmforge/internal/pipeline"
	"github.com/whoisaliaga/vmforge/internal/render"
	"github.com/whoisaliaga/vmforge/internal/spec"
	"github.com/whoisaliaga/vmforge/internal/topology"
	"github.com/whoisaliaga/vmforge/internal/verify"
)

const smokeSecretByte = 0x5b

type constantRandReader struct {
	value byte
}

func (r constantRandReader) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = r.value
	}
	return len(p), nil
}

func scrapeConfRoleYAML(checkSHA string) string {
	return `role: scrape-conf
version: 1
tier: curated
summary: Test-only scrape configuration writer
requires:
  - metrics-endpoint
actions:
  - do: write_template
    template: scrape-targets.tmpl
    dest: /etc/scrape/targets
  - do: write_template
    template: scrape-token.tmpl
    dest: /etc/scrape/token
    mode: "0600"
checks:
  - kind: file_sha256
    path: /etc/scrape/targets
    sha256: ` + checkSHA + `
secrets:
  - name: shared_token
    bytes: 32
`
}

func multiRoleSmokeCatalog(t *testing.T, checkSHA string) *catalog.Catalog {
	t.Helper()
	fsys := fstest.MapFS{
		"roles/node-exporter.yaml": &fstest.MapFile{Data: []byte(smokeNodeExporterRoleYAML)},
		"roles/scrape-conf.yaml":   &fstest.MapFile{Data: []byte(scrapeConfRoleYAML(checkSHA))},
	}
	cat, err := catalog.Load(fsys)
	if err != nil {
		t.Fatalf("catalog.Load(multi-role smoke) error = %v", err)
	}
	return cat
}

func multiRoleSmokeTemplates(t *testing.T) fstest.MapFS {
	t.Helper()
	nodeExporter, err := fs.ReadFile(render.TemplateFS(), "node-exporter.service")
	if err != nil {
		t.Fatalf("read embedded node-exporter template: %v", err)
	}
	return fstest.MapFS{
		"node-exporter.service": &fstest.MapFile{Data: nodeExporter},
		"scrape-targets.tmpl": &fstest.MapFile{Data: []byte(
			"{{ range index .Providers \"metrics-endpoint\" }}{{ .IP }}:{{ .Port }}\n{{ end }}",
		)},
		"scrape-token.tmpl": &fstest.MapFile{Data: []byte(
			"{{ index .Secrets \"shared_token\" }}",
		)},
	}
}

func multiRoleSmokeTopology() topology.Topology {
	resources := spec.Resources{CPUs: 1, MemoryMB: 1024, DiskGB: 5}
	return topology.Topology{
		Name: "ctx",
		Networks: []topology.Network{
			{Name: "lab", Kind: "isolated", CIDR: "10.10.0.0/24"},
		},
		Nodes: []topology.Node{
			{Name: "exporter", Roles: []topology.RoleRef{{Name: "node-exporter"}}, Count: 2, Resources: resources, Networks: []string{"lab"}},
			{Name: "hub", Roles: []topology.RoleRef{{Name: "node-exporter"}, {Name: "scrape-conf"}}, Resources: resources, Networks: []string{"lab"}},
		},
	}
}

func expectedSmokeTargets(t *testing.T, expanded []topology.ExpandedNode, port int) string {
	t.Helper()
	var out strings.Builder
	for _, node := range expanded {
		if node.Name == "hub" || !containsRole(node.RoleNames(), "node-exporter") {
			continue
		}
		for _, attachment := range node.Networks {
			if attachment.Network == "lab" {
				fmt.Fprintf(&out, "%s:%d\n", attachment.IP, port)
				break
			}
		}
	}
	return out.String()
}

func containsRole(roles []string, wanted string) bool {
	for _, role := range roles {
		if role == wanted {
			return true
		}
	}
	return false
}

func TestSmokeTopologyMultiRoleContextAndSecrets(t *testing.T) {
	if os.Getenv("VMFORGE_SMOKE_TOPOLOGY") != "1" {
		t.Skip("set VMFORGE_SMOKE_TOPOLOGY=1 to run the real-VM topology smoke test")
	}

	previousReader := rand.Reader
	rand.Reader = constantRandReader{value: smokeSecretByte}
	t.Cleanup(func() { rand.Reader = previousReader })
	secretValue := strings.Repeat(hex.EncodeToString([]byte{smokeSecretByte}), 32)

	totalStart := time.Now()
	beforeListeners := loopbackUDPPorts(t)
	top := multiRoleSmokeTopology()
	provisionalCatalog := multiRoleSmokeCatalog(t, strings.Repeat("0", 64))
	provisionalExpanded, err := topology.Expand(top, provisionalCatalog)
	if err != nil {
		t.Fatalf("topology.Expand(provisional) error = %v", err)
	}
	exporterRole, ok := provisionalCatalog.Get("node-exporter")
	if !ok || len(exporterRole.Expose) != 1 {
		t.Fatalf("node-exporter catalog role = %#v", exporterRole)
	}
	expectedTargets := expectedSmokeTargets(t, provisionalExpanded, exporterRole.Expose[0].Port)
	if !strings.Contains(expectedTargets, "10.10.0.10:9100") || !strings.Contains(expectedTargets, "10.10.0.11:9100") || strings.Contains(expectedTargets, "10.10.0.12") {
		t.Fatalf("expected targets derived from Expand = %q, want exporters only", expectedTargets)
	}
	digest := sha256.Sum256([]byte(expectedTargets))
	expectedSHA := hex.EncodeToString(digest[:])
	cat := multiRoleSmokeCatalog(t, expectedSHA)
	if _, err := topology.Expand(top, cat); err != nil {
		t.Fatalf("topology.Expand(final catalog) error = %v", err)
	}
	templates := multiRoleSmokeTemplates(t)

	outDir := t.TempDir()
	workDir := smokeWorkDir(t)
	opts := pipeline.TopologyOptions{
		CacheDir:       smokeCacheDir(t),
		WorkDir:        workDir,
		OutputDir:      outDir,
		Catalog:        cat,
		Host:           smokeTopologyHost(),
		MaxParallel:    3,
		Prompt:         "multi-role hub with scrape templates and shared secret",
		Model:          "offline",
		CompressImages: true,
		Templates:      templates,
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
	if len(result.AsBuiltChecks) == 0 || !result.AsBuiltVerified {
		t.Fatalf("RunTopology() AsBuiltVerified/AsBuiltChecks = %t/%d, want true/non-empty", result.AsBuiltVerified, len(result.AsBuiltChecks))
	}
	assertSmokeChecksPassed(t, "build", result.Checks)
	assertSmokeChecksPassed(t, "as-built", result.AsBuiltChecks)

	wantChecks := []string{
		"hub/role.node-exporter.systemd.node_exporter.service",
		"hub/role.node-exporter.listen.9100",
		"hub/role.node-exporter.http.9100/metrics",
		"hub/role.scrape-conf.file./etc/scrape/targets",
		"hub/svc.node_exporter.service",
		"hub/fw.allow.tcp/9100",
		"hub/net.net0.addr",
		"exporter-1/role.node-exporter.systemd.node_exporter.service",
		"exporter-2/role.node-exporter.systemd.node_exporter.service",
		"reach.hub->exporter-1:tcp/9100",
		"reach.hub->exporter-2:tcp/9100",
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
			if id == "hub/role.scrape-conf.file./etc/scrape/targets" {
				if check.Expected != expectedSHA || check.Observed != expectedSHA {
					t.Errorf("%s targets check sha = expected %q observed %q, want %q", stage, check.Expected, check.Observed, expectedSHA)
				}
			}
		}
	}

	manifestBytes, err := os.ReadFile(result.ManifestPath)
	if err != nil {
		t.Fatalf("read manifest: %v", err)
	}
	if bytes.Contains(manifestBytes, []byte(secretValue)) {
		t.Error("manifest.json contains the generated secret value")
	}
	if !bytes.Contains(manifestBytes, []byte("shared_token")) {
		t.Error("manifest.json does not record the declared secret name")
	}
	encodedResult, err := json.Marshal(result)
	if err != nil {
		t.Fatalf("marshal TopologyResult: %v", err)
	}
	if bytes.Contains(encodedResult, []byte(secretValue)) {
		t.Error("TopologyResult contains the generated secret value")
	}
	stored, err := manifest.LoadTopology(result.ManifestPath)
	if err != nil {
		t.Fatalf("manifest.LoadTopology() error = %v", err)
	}
	if stored.Version != 2 || !stored.Verified || !stored.AsBuiltVerified || len(stored.AsBuiltChecks) == 0 {
		t.Errorf("stored manifest version/verified/as-built = %d/%t/%t/%d", stored.Version, stored.Verified, stored.AsBuiltVerified, len(stored.AsBuiltChecks))
	}
	foundScrapeCatalog := false
	for _, entry := range stored.Catalog {
		if entry.Role != "scrape-conf" {
			continue
		}
		foundScrapeCatalog = true
		if len(entry.Secrets) != 1 || entry.Secrets[0] != "shared_token" {
			t.Errorf("scrape-conf manifest secrets = %v, want declared name shared_token only", entry.Secrets)
		}
	}
	if !foundScrapeCatalog {
		t.Errorf("stored catalog entries = %#v, want scrape-conf", stored.Catalog)
	}
	for _, node := range []string{"exporter-1", "exporter-2", "hub"} {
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
		MaxParallel: 3,
	})
	if err != nil {
		t.Fatalf("RunTopologyVerify() error = %v", err)
	}
	assertSmokeChecksPassed(t, "offline", offlineChecks)
	if len(offlineChecks) != len(result.Checks) {
		t.Errorf("RunTopologyVerify() returned %d checks, want %d", len(offlineChecks), len(result.Checks))
	}
	assertWorkDirCleaned(t, verifyWorkDir)
	t.Logf("offline multi-role topology verify passed %d checks in %s", len(offlineChecks), time.Since(verifyStart))

	assertNoQEMUProcesses(t)
	assertNoNewLoopbackUDPListeners(t, beforeListeners)
	assertWorkDirCleaned(t, workDir)
	timings := result.Manifest.Timings
	t.Logf("multi-role topology smoke verified %d live checks + %d as-built checks in %s (build %s, boot %s, verify %s, as-built %s)",
		len(result.Checks), len(result.AsBuiltChecks), time.Since(totalStart), timings.Build, timings.Boot, timings.Verify, timings.AsBuilt)
}
