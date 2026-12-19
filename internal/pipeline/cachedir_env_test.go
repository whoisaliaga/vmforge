package pipeline

import "testing"

func TestResolveOptionsHonorsVMForgeCacheDirEnv(t *testing.T) {
	envDir := t.TempDir()
	t.Setenv("VMFORGE_CACHE_DIR", envDir)

	got, cleanup, err := resolveOptions(Options{WorkDir: t.TempDir()})
	if err != nil {
		t.Fatalf("resolveOptions() error = %v", err)
	}
	defer cleanup()

	if got.CacheDir != envDir {
		t.Errorf("CacheDir = %q, want VMFORGE_CACHE_DIR value %q", got.CacheDir, envDir)
	}
}

func TestResolveOptionsExplicitCacheDirBeatsEnv(t *testing.T) {
	t.Setenv("VMFORGE_CACHE_DIR", t.TempDir())
	explicit := t.TempDir()

	got, cleanup, err := resolveOptions(Options{CacheDir: explicit, WorkDir: t.TempDir()})
	if err != nil {
		t.Fatalf("resolveOptions() error = %v", err)
	}
	defer cleanup()

	if got.CacheDir != explicit {
		t.Errorf("CacheDir = %q, want explicit %q", got.CacheDir, explicit)
	}
}
