package pipeline

import (
	"fmt"
	"os"

	"github.com/judainho/vmforge/internal/build"
)

// Options configures the directories used by build and verification pipelines.
type Options struct {
	CacheDir  string
	WorkDir   string
	OutputDir string
}

func resolveOptions(opts Options) (Options, func(), error) {
	cleanup := func() {}
	if opts.CacheDir == "" {
		cacheDir, err := build.DefaultCacheDir()
		if err != nil {
			return Options{}, cleanup, fmt.Errorf("resolve default cache directory: %w", err)
		}
		opts.CacheDir = cacheDir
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
