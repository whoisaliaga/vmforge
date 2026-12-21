package pipeline_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/whoisaliaga/vmforge/internal/build"
	"github.com/whoisaliaga/vmforge/internal/manifest"
	"github.com/whoisaliaga/vmforge/internal/pipeline"
	"github.com/whoisaliaga/vmforge/internal/spec"
	"github.com/whoisaliaga/vmforge/internal/verify"
)

func TestSmokeRealVM(t *testing.T) {
	if os.Getenv("VMFORGE_SMOKE") != "1" {
		t.Skip("set VMFORGE_SMOKE=1 to run the real-VM integration smoke test")
	}

	cacheDir := os.Getenv("VMFORGE_CACHE_DIR")
	if cacheDir == "" {
		var err error
		cacheDir, err = build.DefaultCacheDir()
		if err != nil {
			t.Fatalf("resolve default cache directory: %v", err)
		}
	}
	opts := pipeline.Options{
		CacheDir:  cacheDir,
		WorkDir:   t.TempDir(),
		OutputDir: t.TempDir(),
	}
	input := spec.VMSpec{
		Name:      "smoke",
		Base:      "ubuntu-24.04",
		Resources: spec.Resources{CPUs: 1, MemoryMB: 1024, DiskGB: 5},
		Packages:  []string{},
		Users:     []spec.User{{Name: "deploy", Sudo: false}},
		Services:  []string{},
		Firewall: spec.Firewall{
			Default: "deny",
			Allow:   []spec.FirewallRule{{Port: 22, Proto: "tcp"}},
		},
		Network: spec.Network{Interfaces: []spec.Interface{{Name: "eth0", Mode: "dhcp"}}},
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	result, err := pipeline.RunBuild(ctx, input, opts)
	if err != nil {
		if serialLog, readErr := os.ReadFile(filepath.Join(opts.WorkDir, "serial.log")); readErr == nil {
			t.Logf("QEMU serial log:\n%s", serialLog)
		}
		t.Fatalf("RunBuild() error = %v", err)
	}
	assertSmokeChecksPassed(t, "build", result.Checks)
	if len(result.AsBuiltChecks) == 0 {
		t.Fatal("RunBuild() AsBuiltChecks is empty, want as-built checks")
	}
	assertSmokeChecksPassed(t, "as-built", result.AsBuiltChecks)
	if !result.AsBuiltVerified {
		t.Error("RunBuild() AsBuiltVerified = false, want true")
	}
	if !result.Verified {
		t.Fatal("RunBuild() Verified = false, want true")
	}
	t.Logf("RunBuild() timings: total %s, build %s, boot %s, verify %s, as-built %s",
		result.Manifest.Timings.Total, result.Manifest.Timings.Build, result.Manifest.Timings.Boot,
		result.Manifest.Timings.Verify, result.Manifest.Timings.AsBuilt)

	for _, artifact := range []struct {
		name string
		path string
	}{
		{name: "output image", path: result.ImagePath},
		{name: "manifest", path: result.ManifestPath},
	} {
		info, err := os.Stat(artifact.path)
		if err != nil {
			t.Fatalf("stat %s %q: %v", artifact.name, artifact.path, err)
		}
		if !info.Mode().IsRegular() {
			t.Errorf("%s %q is not a regular file", artifact.name, artifact.path)
		}
	}
	stored, err := manifest.Load(result.ManifestPath)
	if err != nil {
		t.Fatalf("load output manifest: %v", err)
	}
	if !stored.Verified {
		t.Error("stored manifest Verified = false, want true")
	}
	if !stored.AsBuiltVerified {
		t.Error("stored manifest AsBuiltVerified = false, want true")
	}
	if len(stored.AsBuiltChecks) == 0 {
		t.Error("stored manifest AsBuiltChecks is empty, want as-built checks")
	}
	if stored.Prompt != "" {
		t.Errorf("stored manifest Prompt = %q, want empty", stored.Prompt)
	}
	if stored.Retries != 0 {
		t.Errorf("stored manifest Retries = %d, want 0", stored.Retries)
	}
	assertSmokeChecksPassed(t, "stored manifest", stored.Checks)
	assertSmokeChecksPassed(t, "stored manifest as-built", stored.AsBuiltChecks)

	offlineChecks, err := pipeline.RunVerify(ctx, result.ImagePath, opts)
	if err != nil {
		t.Fatalf("RunVerify() error = %v", err)
	}
	assertSmokeChecksPassed(t, "offline verification", offlineChecks)
}

func assertSmokeChecksPassed(t *testing.T, stage string, checks []verify.Check) {
	t.Helper()
	failed := false
	for _, check := range checks {
		if check.Passed {
			continue
		}
		failed = true
		t.Errorf("%s check %s failed: expected %q, observed %q", stage, check.ID, check.Expected, check.Observed)
	}
	if failed {
		t.Fatalf("%s produced failed checks", stage)
	}
}
