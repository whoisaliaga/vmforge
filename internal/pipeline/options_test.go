package pipeline

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/judainho/vmforge/internal/build"
	"github.com/judainho/vmforge/internal/spec"
)

func TestResolveOptionsDefaults(t *testing.T) {
	cacheRoot := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cacheRoot)
	t.Setenv("VMFORGE_CACHE_DIR", "") // keep the defaults test hermetic
	got, cleanup, err := resolveOptions(Options{})
	if err != nil {
		t.Fatalf("resolveOptions() error = %v", err)
	}
	defer cleanup()
	wantCache, err := build.DefaultCacheDir()
	if err != nil {
		t.Fatal(err)
	}
	if got.CacheDir != wantCache {
		t.Errorf("CacheDir = %q, want %q", got.CacheDir, wantCache)
	}
	if got.OutputDir != "." {
		t.Errorf("OutputDir = %q, want .", got.OutputDir)
	}
	if got.WorkDir == "" {
		t.Fatal("WorkDir is empty")
	}
	info, err := os.Stat(got.WorkDir)
	if err != nil || !info.IsDir() {
		t.Fatalf("default WorkDir was not created: info=%v err=%v", info, err)
	}
}

func TestResolveOptionsPreservesExplicitPaths(t *testing.T) {
	want := Options{CacheDir: "cache", WorkDir: "work", OutputDir: "output"}
	got, cleanup, err := resolveOptions(want)
	if err != nil {
		t.Fatalf("resolveOptions() error = %v", err)
	}
	defer cleanup()
	if got.CacheDir != want.CacheDir || got.WorkDir != want.WorkDir || got.OutputDir != want.OutputDir || got.Build != nil {
		t.Errorf("resolveOptions() = %#v, want paths %#v and nil Build", got, want)
	}
	if _, err := os.Stat(want.WorkDir); !os.IsNotExist(err) {
		t.Errorf("resolveOptions created an explicit WorkDir: %v", err)
	}
}

func TestResolveOptionsDefaultOutputDir(t *testing.T) {
	dir := t.TempDir()
	got, cleanup, err := resolveOptions(Options{CacheDir: "cache", WorkDir: filepath.Join(dir, "work")})
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	if got.OutputDir != "." {
		t.Errorf("OutputDir = %q, want .", got.OutputDir)
	}
	if got.WorkDir != filepath.Join(dir, "work") {
		t.Errorf("WorkDir = %q, want explicit path", got.WorkDir)
	}
}

func TestRunnerOptionsRequireActionsMarker(t *testing.T) {
	input := spec.VMSpec{
		Resources: spec.Resources{CPUs: 1, MemoryMB: 512},
		Users:     []spec.User{{Name: "deploy"}},
	}
	opts := runnerOptions(input, "overlay.qcow2", "seed.iso", "work", "key", nil)
	if !opts.RequireActionsMarker {
		t.Error("runnerOptions RequireActionsMarker = false, want true for rendered seeds with the interpreter")
	}
	if opts.SSHUser != "deploy" || opts.OverlayPath != "overlay.qcow2" || opts.SeedISOPath != "seed.iso" {
		t.Errorf("runnerOptions = %#v", opts)
	}
}
