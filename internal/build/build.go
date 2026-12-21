// Package build assembles cloud base images, NoCloud seeds, and qcow2 overlays.
package build

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/whoisaliaga/vmforge/internal/render"
	"github.com/whoisaliaga/vmforge/internal/spec"
)

// Options contains build paths and build-time cloud-init values.
type Options struct {
	CacheDir       string
	WorkDir        string
	BuildPublicKey string
	InstanceID     string
}

// Output identifies the artifacts produced by Build.
type Output struct {
	BasePath    string
	BaseSHA256  string
	SeedISOPath string
	OverlayPath string
}

// Build renders a NoCloud seed and creates an overlay on a verified base image.
func Build(ctx context.Context, input spec.VMSpec, opts Options) (Output, error) {
	if opts.CacheDir == "" {
		return Output{}, errors.New("cache directory is required")
	}
	if opts.WorkDir == "" {
		return Output{}, errors.New("work directory is required")
	}
	base, ok := Catalog[input.Base]
	if !ok {
		return Output{}, fmt.Errorf("unknown base image %q", input.Base)
	}
	if err := os.MkdirAll(opts.WorkDir, 0o755); err != nil {
		return Output{}, fmt.Errorf("create build work directory: %w", err)
	}

	seed, err := render.Render(input, render.Options{
		BuildPublicKey: opts.BuildPublicKey,
		InstanceID:     opts.InstanceID,
	})
	if err != nil {
		return Output{}, fmt.Errorf("render NoCloud seed: %w", err)
	}
	seedISOPath := filepath.Join(opts.WorkDir, "seed.iso")
	if err := WriteSeedISO(seedISOPath, seed); err != nil {
		return Output{}, err
	}
	basePath, err := EnsureBase(ctx, opts.CacheDir, base)
	if err != nil {
		return Output{}, err
	}
	overlayPath := filepath.Join(opts.WorkDir, "overlay.qcow2")
	if err := CreateOverlay(basePath, overlayPath); err != nil {
		return Output{}, err
	}

	return Output{
		BasePath:    basePath,
		BaseSHA256:  base.SHA256,
		SeedISOPath: seedISOPath,
		OverlayPath: overlayPath,
	}, nil
}
