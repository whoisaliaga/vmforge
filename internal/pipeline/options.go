package pipeline

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/whoisaliaga/vmforge/internal/build"
	"github.com/whoisaliaga/vmforge/internal/spec"
)

// Options configures the directories used by build and verification pipelines.
// Build optionally replaces RunBuild in RunPrompt for deterministic tests.
type Options struct {
	CacheDir  string
	WorkDir   string
	OutputDir string
	// WaitTimeout bounds VM readiness for live and as-built boots. Zero uses the
	// runner's measured default hard timeout.
	WaitTimeout time.Duration
	Build       func(context.Context, spec.VMSpec, Options) (Result, error)
}

func resolveOptions(opts Options) (Options, func(), error) {
	cleanup := func() {}
	if opts.CacheDir == "" {
		// Precedence: explicit option > VMFORGE_CACHE_DIR > user cache directory.
		if envDir := os.Getenv("VMFORGE_CACHE_DIR"); envDir != "" {
			opts.CacheDir = envDir
		} else {
			cacheDir, err := build.DefaultCacheDir()
			if err != nil {
				return Options{}, cleanup, fmt.Errorf("resolve default cache directory: %w", err)
			}
			opts.CacheDir = cacheDir
		}
	}
	if opts.WorkDir == "" {
		workDir, err := os.MkdirTemp("", "vmforge-")
		if err != nil {
			return Options{}, cleanup, fmt.Errorf("create temporary work directory: %w", err)
		}
		opts.WorkDir = workDir
		cleanup = func() { _ = os.RemoveAll(workDir) }
	}
	if opts.OutputDir == "" {
		opts.OutputDir = "."
	}
	return opts, cleanup, nil
}
