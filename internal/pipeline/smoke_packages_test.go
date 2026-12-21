package pipeline_test

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/whoisaliaga/vmforge/internal/manifest"
	"github.com/whoisaliaga/vmforge/internal/pipeline"
	"github.com/whoisaliaga/vmforge/internal/spec"
)

// TestSmokePackagesDurable guards a real defect: an image built with installed
// packages used to lose them (and the firewall state) because guest writes were
// not flushed before QEMU stopped, while the build-time checks still passed
// against the live VM. Verification of the delivered image must observe the
// image as built, without reinstalling anything.
func TestSmokePackagesDurable(t *testing.T) {
	if os.Getenv("VMFORGE_SMOKE_PACKAGES") != "1" {
		t.Skip("set VMFORGE_SMOKE_PACKAGES=1 to run the real-VM package durability smoke test")
	}

	opts := pipeline.Options{
		CacheDir:  smokeCacheDir(t),
		WorkDir:   t.TempDir(),
		OutputDir: t.TempDir(),
	}
	input := spec.VMSpec{
		Name:      "pkgs",
		Base:      "ubuntu-24.04",
		Resources: spec.Resources{CPUs: 2, MemoryMB: 2048, DiskGB: 8},
		Packages:  []string{"nginx"},
		Users:     []spec.User{{Name: "deploy", Sudo: false}},
		Services:  []string{"nginx"},
		Firewall: spec.Firewall{
			Default: "deny",
			Allow:   []spec.FirewallRule{{Port: 22, Proto: "tcp"}, {Port: 80, Proto: "tcp"}},
		},
		Network: spec.Network{Interfaces: []spec.Interface{{Name: "eth0", Mode: "dhcp"}}},
	}

	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Minute)
	defer cancel()
	result, err := pipeline.RunBuild(ctx, input, opts)
	if err != nil {
		t.Fatalf("RunBuild() error = %v", err)
	}
	t.Logf("RunBuild() Verified=%t AsBuiltVerified=%t live checks=%d as-built checks=%d timings: build %s, boot %s, verify %s, as-built %s",
		result.Verified, result.AsBuiltVerified, len(result.Checks), len(result.AsBuiltChecks),
		result.Manifest.Timings.Build, result.Manifest.Timings.Boot, result.Manifest.Timings.Verify,
		result.Manifest.Timings.AsBuilt)
	assertSmokeChecksPassed(t, "build", result.Checks)
	if len(result.AsBuiltChecks) == 0 {
		t.Fatal("RunBuild() AsBuiltChecks is empty, want as-built checks")
	}
	assertSmokeChecksPassed(t, "as-built", result.AsBuiltChecks)
	if !result.AsBuiltVerified {
		t.Error("RunBuild() AsBuiltVerified = false, want true")
	}
	if !result.Verified {
		t.Error("RunBuild() Verified = false, want true")
	}
	stored, err := manifest.Load(result.ManifestPath)
	if err != nil {
		t.Fatalf("load output manifest: %v", err)
	}
	if !stored.Verified || !stored.AsBuiltVerified || len(stored.AsBuiltChecks) == 0 {
		t.Errorf("stored manifest verified/as-built = %t/%t checks=%d, want true/true/non-empty",
			stored.Verified, stored.AsBuiltVerified, len(stored.AsBuiltChecks))
	}

	asBuilt, err := pipeline.RunVerify(ctx, result.ImagePath, opts)
	if err != nil {
		t.Fatalf("RunVerify() error = %v", err)
	}
	assertSmokeChecksPassed(t, "as-built verification of the delivered image", asBuilt)
}
