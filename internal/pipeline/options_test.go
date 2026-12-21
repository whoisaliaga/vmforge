package pipeline

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/whoisaliaga/vmforge/internal/build"
	"github.com/whoisaliaga/vmforge/internal/runner"
	"github.com/whoisaliaga/vmforge/internal/spec"
	"github.com/whoisaliaga/vmforge/internal/topology"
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
	opts := runnerOptions(input, "overlay.qcow2", "seed.iso", "work", "key", 2200, nil, 0)
	if !opts.RequireActionsMarker {
		t.Error("runnerOptions RequireActionsMarker = false, want true for rendered seeds with the interpreter")
	}
	if opts.SSHUser != "deploy" || opts.OverlayPath != "overlay.qcow2" || opts.SeedISOPath != "seed.iso" {
		t.Errorf("runnerOptions = %#v", opts)
	}
}

func TestRunnerOptionsPropagatesWaitTimeout(t *testing.T) {
	input := spec.VMSpec{
		Resources: spec.Resources{CPUs: 1, MemoryMB: 512},
		Users:     []spec.User{{Name: "deploy"}},
	}
	want := 7 * time.Minute
	opts := runnerOptions(input, "overlay.qcow2", "seed.iso", "work", "key", 2200, nil, want)
	if opts.WaitTimeout != want {
		t.Errorf("runnerOptions WaitTimeout = %s, want %s", opts.WaitTimeout, want)
	}
}

func TestResolveOptionsPreservesWaitTimeout(t *testing.T) {
	want := 6 * time.Minute
	got, cleanup, err := resolveOptions(Options{CacheDir: "cache", WorkDir: "work", WaitTimeout: want})
	if err != nil {
		t.Fatalf("resolveOptions() error = %v", err)
	}
	defer cleanup()
	if got.WaitTimeout != want {
		t.Errorf("resolveOptions WaitTimeout = %s, want %s", got.WaitTimeout, want)
	}
}

func TestTopologyRunnerOptionsPropagatesWaitTimeout(t *testing.T) {
	plan := &topologyNodePlan{
		node: topology.ExpandedNode{
			Name:      "server",
			Resources: topology.Resources{CPUs: 2, MemoryMB: 2048, DiskGB: 10},
		},
		spec:        spec.VMSpec{Users: []spec.User{{Name: "deploy"}}},
		overlayPath: "overlay.qcow2",
		seedISOPath: "seed.iso",
		serialLog:   "serial.log",
		forwards:    []string{"tcp:127.0.0.1:41000-:22"},
	}
	want := 5 * time.Minute
	opts := topologyRunnerOptions(plan, "key", []runner.NIC{{MAC: "52:54:00:aa:00:01", Netdev: "endpoint"}}, want)
	if opts.WaitTimeout != want {
		t.Errorf("topologyRunnerOptions WaitTimeout = %s, want %s", opts.WaitTimeout, want)
	}
	if !opts.RequireActionsMarker || opts.SSHUser != "deploy" || opts.CPUs != 2 || opts.MemoryMB != 2048 {
		t.Errorf("topologyRunnerOptions = %#v", opts)
	}
	if len(opts.ExtraNICs) != 1 || len(opts.ExtraHostForwards) != 1 || opts.SerialLogPath != "serial.log" {
		t.Errorf("topologyRunnerOptions topology fields = %#v", opts)
	}
}

func TestTopologyOptionsExposeWaitTimeout(t *testing.T) {
	want := 4 * time.Minute
	opts := TopologyOptions{WaitTimeout: want}
	if opts.WaitTimeout != want {
		t.Fatalf("TopologyOptions WaitTimeout = %s, want %s", opts.WaitTimeout, want)
	}
}
