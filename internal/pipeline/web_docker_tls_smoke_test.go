package pipeline_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/whoisaliaga/vmforge/internal/catalog"
	"github.com/whoisaliaga/vmforge/internal/manifest"
	"github.com/whoisaliaga/vmforge/internal/pipeline"
	"github.com/whoisaliaga/vmforge/internal/spec"
	"github.com/whoisaliaga/vmforge/internal/topology"
	"github.com/whoisaliaga/vmforge/internal/verify"
)

func loadWebDockerTLSExample(t *testing.T) topology.Topology {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "examples", "web-docker-tls.yaml"))
	if err != nil {
		t.Fatalf("read example web-docker-tls.yaml: %v", err)
	}
	top, parseErrors := topology.Parse(data)
	if len(parseErrors) > 0 {
		t.Fatalf("topology.Parse(web-docker-tls.yaml) errors = %v", parseErrors)
	}
	return top
}

func assertWebDockerTLSChecks(t *testing.T, stage string, checks []verify.Check) {
	t.Helper()
	byID := make(map[string]verify.Check, len(checks))
	for _, check := range checks {
		byID[check.ID] = check
	}
	wantIDs := []string{
		"web/pkg.nginx",
		"web/pkg.docker.io",
		"web/svc.nginx.service",
		"web/svc.docker.service",
		"web/port.tcp/22.listen",
		"web/port.tcp/443.listen",
		"web/port.undeclared",
		"web/role.nginx-tls.systemd.nginx.service",
		"web/role.nginx-tls.listen.443",
		"web/role.nginx-tls.https.443/",
		"web/role.docker-host.systemd.docker.service",
	}
	for _, id := range wantIDs {
		check, ok := byID[id]
		if !ok {
			t.Errorf("%s checks missing %q", stage, id)
			continue
		}
		if !check.Passed {
			t.Errorf("%s check %s failed: expected %q, observed %q", stage, id, check.Expected, check.Observed)
		}
	}
	if check, ok := byID["web/role.nginx-tls.https.443/"]; ok {
		if check.Observed != "200" || !strings.Contains(check.Expected, "200") {
			t.Errorf("%s https check = expected %q observed %q, want HTTP 200", stage, check.Expected, check.Observed)
		}
	}
	if check, ok := byID["web/role.docker-host.systemd.docker.service"]; ok && check.Observed != "active" {
		t.Errorf("%s docker service check observed %q, want active", stage, check.Observed)
	}
	if check, ok := byID["web/port.undeclared"]; ok && check.Observed != "none" {
		t.Errorf("%s port.undeclared observed %q, want none (nothing on port 80)", stage, check.Observed)
	}
	if _, exists := byID["web/port.tcp/80.listen"]; exists {
		t.Errorf("%s checks include port 80 listener, want firewall to allow only 22 and 443", stage)
	}
	if _, exists := byID["web/fw.allow.tcp/80"]; exists {
		t.Errorf("%s checks include fw.allow.tcp/80, want firewall to allow only 22 and 443", stage)
	}
	for _, id := range []string{"web/fw.allow.tcp/22", "web/fw.allow.tcp/443"} {
		check, ok := byID[id]
		if !ok || !check.Passed {
			t.Errorf("%s check %s = %#v, want present and passed", stage, id, check)
		}
	}
}

func TestSmokeTopologyWebDockerTLS(t *testing.T) {
	if os.Getenv("VMFORGE_SMOKE_TOPOLOGY") != "1" {
		t.Skip("set VMFORGE_SMOKE_TOPOLOGY=1 to run the real-VM topology smoke test")
	}

	totalStart := time.Now()
	beforeListeners := loopbackUDPPorts(t)
	cat, err := catalog.Default()
	if err != nil {
		t.Fatalf("catalog.Default() error = %v", err)
	}
	top := loadWebDockerTLSExample(t)
	if errs := topology.Validate(top, cat); len(errs) > 0 {
		t.Fatalf("topology.Validate(web-docker-tls) errors = %v", errs)
	}
	expanded, err := topology.Expand(top, cat)
	if err != nil {
		t.Fatalf("topology.Expand(web-docker-tls) error = %v", err)
	}
	if len(expanded) != 1 || expanded[0].Name != "web" ||
		strings.Join(expanded[0].RoleNames(), ",") != "nginx-tls,docker-host" {
		t.Fatalf("expanded nodes = %#v, want one web node with nginx-tls and docker-host", expanded)
	}
	resolved, err := topology.ResolveNodeRoles(expanded[0], cat)
	if err != nil {
		t.Fatalf("topology.ResolveNodeRoles(web) error = %v", err)
	}
	effective, err := pipeline.EffectiveVMSpec(expanded[0], resolved...)
	if err != nil {
		t.Fatalf("pipeline.EffectiveVMSpec(web) error = %v", err)
	}
	if strings.Join(effective.Packages, ",") != "nginx,docker.io" {
		t.Errorf("effective packages = %v, want [nginx docker.io]", effective.Packages)
	}
	if len(effective.Firewall.Allow) != 2 || effective.Firewall.Allow[0] != (spec.FirewallRule{Port: 22, Proto: "tcp"}) ||
		effective.Firewall.Allow[1] != (spec.FirewallRule{Port: 443, Proto: "tcp"}) {
		t.Errorf("effective firewall allow = %#v, want only tcp/22 and tcp/443", effective.Firewall.Allow)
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
		Prompt:         "nginx TLS and docker host, firewall only 22 and 443",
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
	assertWebDockerTLSChecks(t, "live", result.Checks)
	assertWebDockerTLSChecks(t, "as-built", result.AsBuiltChecks)

	stored, err := manifest.LoadTopology(result.ManifestPath)
	if err != nil {
		t.Fatalf("manifest.LoadTopology() error = %v", err)
	}
	if stored.Version != 2 || !stored.Verified || !stored.AsBuiltVerified || len(stored.AsBuiltChecks) == 0 {
		t.Errorf("stored manifest version/verified/as-built = %d/%t/%t/%d", stored.Version, stored.Verified, stored.AsBuiltVerified, len(stored.AsBuiltChecks))
	}
	foundNginx, foundDocker := false, false
	for _, entry := range stored.Catalog {
		switch entry.Role {
		case "nginx-tls":
			foundNginx = true
		case "docker-host":
			foundDocker = true
		}
	}
	if !foundNginx || !foundDocker {
		t.Errorf("stored catalog entries = %#v, want nginx-tls and docker-host", stored.Catalog)
	}
	if len(stored.Nodes) != 1 || stored.Nodes[0].Name != "web" || stored.Nodes[0].ActionsMarker != "ok" {
		t.Fatalf("stored nodes = %#v", stored.Nodes)
	}

	verifyWorkDir := smokeWorkDir(t)
	verifyStart := time.Now()
	offlineChecks, err := pipeline.RunTopologyVerify(ctx, result.Dir, pipeline.TopologyOptions{
		Catalog:     cat,
		WorkDir:     verifyWorkDir,
		MaxParallel: 1,
	})
	if err != nil {
		t.Fatalf("RunTopologyVerify() error = %v", err)
	}
	assertSmokeChecksPassed(t, "offline", offlineChecks)
	assertWebDockerTLSChecks(t, "offline", offlineChecks)
	if len(offlineChecks) != len(result.Checks) {
		t.Errorf("RunTopologyVerify() returned %d checks, want %d", len(offlineChecks), len(result.Checks))
	}
	assertWorkDirCleaned(t, verifyWorkDir)
	t.Logf("offline web-docker-tls topology verify passed %d checks in %s", len(offlineChecks), time.Since(verifyStart))

	assertNoQEMUProcesses(t)
	assertNoNewLoopbackUDPListeners(t, beforeListeners)
	assertWorkDirCleaned(t, workDir)
	timings := result.Manifest.Timings
	t.Logf("web-docker-tls topology smoke verified %d live checks + %d as-built checks in %s (build %s, boot %s, verify %s, as-built %s)",
		len(result.Checks), len(result.AsBuiltChecks), time.Since(totalStart), timings.Build, timings.Boot, timings.Verify, timings.AsBuilt)
}
