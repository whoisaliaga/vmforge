// Package pipeline orchestrates offline image builds and verification runs.
package pipeline

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/judainho/vmforge/internal/build"
	"github.com/judainho/vmforge/internal/manifest"
	"github.com/judainho/vmforge/internal/policy"
	"github.com/judainho/vmforge/internal/render"
	"github.com/judainho/vmforge/internal/runner"
	"github.com/judainho/vmforge/internal/spec"
	"github.com/judainho/vmforge/internal/verify"
)

// Result identifies the artifacts and verification verdict produced by RunBuild.
type Result struct {
	ImagePath               string
	ManifestPath            string
	Checks                  []verify.Check
	Verified                bool
	Attempts                int
	PolicyViolationsBlocked int
	TokensIn                int64
	TokensOut               int64
	CacheTokens             int64
	Manifest                manifest.Manifest
}

// RunBuild builds, boots, verifies, flattens, and records a standalone image.
// Failed checks produce a non-verified Result; operational failures return an error.
func RunBuild(ctx context.Context, input spec.VMSpec, opts Options) (result Result, returnErr error) {
	totalStart := time.Now()
	if err := validateBuildInput(input); err != nil {
		return Result{}, err
	}
	resolved, cleanup, err := resolveOptions(opts)
	if err != nil {
		return Result{}, err
	}
	defer cleanup()

	key, err := generateBuildKey(resolved.WorkDir)
	if err != nil {
		return Result{}, err
	}
	defer func() { _ = os.Remove(key.PrivateKeyPath) }()
	instanceID, err := newInstanceID()
	if err != nil {
		return Result{}, err
	}
	extraForwards, hostForwards, err := computeHostForwards(input)
	if err != nil {
		return Result{}, err
	}

	buildStart := time.Now()
	artifacts, err := build.Build(ctx, input, build.Options{
		CacheDir:       resolved.CacheDir,
		WorkDir:        resolved.WorkDir,
		BuildPublicKey: key.PublicKey,
		InstanceID:     instanceID,
	})
	buildDuration := time.Since(buildStart)
	if err != nil {
		return Result{}, fmt.Errorf("build image: %w", err)
	}

	bootStart := time.Now()
	vm, err := runner.Start(ctx, runnerOptions(input, artifacts.OverlayPath, artifacts.SeedISOPath, resolved.WorkDir, key.PrivateKeyPath, extraForwards))
	if err != nil {
		return Result{}, fmt.Errorf("start build VM: %w", err)
	}
	defer func() {
		if err := vm.Stop(); err != nil {
			returnErr = errors.Join(returnErr, fmt.Errorf("stop build VM: %w", err))
		}
	}()
	if err := vm.WaitReady(ctx); err != nil {
		return Result{}, err
	}
	bootDuration := time.Since(bootStart)

	verifyStart := time.Now()
	prober, err := verify.NewVMProber(vm, key.PrivateKeyPath, "", hostForwards)
	if err != nil {
		return Result{}, fmt.Errorf("create VM prober: %w", err)
	}
	checks, err := verify.Verify(ctx, input, prober)
	verifyDuration := time.Since(verifyStart)
	if err != nil {
		return Result{}, fmt.Errorf("verify image: %w", err)
	}
	packages, err := collectPackageVersions(ctx, vm, input.Packages)
	if err != nil {
		return Result{}, err
	}

	// Flush guest writes to the virtual disk first: stopping QEMU does not flush the
	// guest page cache, so packages installed and state written during the build
	// would be missing from the delivered image even though the live checks passed.
	if _, err := vm.Run(ctx, "sync"); err != nil {
		return Result{}, fmt.Errorf("sync guest filesystems before flatten: %w", err)
	}
	// Stop writes to the overlay before converting it into a standalone image.
	_ = vm.Stop()
	if err := os.MkdirAll(resolved.OutputDir, 0o755); err != nil {
		return Result{}, fmt.Errorf("create output directory: %w", err)
	}
	imagePath := filepath.Join(resolved.OutputDir, input.Name+".qcow2")
	if err := flattenImage(ctx, artifacts.OverlayPath, imagePath); err != nil {
		return Result{}, err
	}
	imageSHA256, err := manifest.SHA256File(imagePath)
	if err != nil {
		return Result{}, err
	}
	base := build.Catalog[input.Base]
	verified := allChecksPassed(checks)
	record := manifest.Manifest{
		Version: manifest.CurrentVersion,
		Spec:    input,
		BaseImage: manifest.BaseImage{
			Name:   base.Name,
			URL:    base.URL,
			SHA256: artifacts.BaseSHA256,
		},
		ImagePath:           imagePath,
		ImageSHA256:         imageSHA256,
		Packages:            packages,
		Checks:              checks,
		Retries:             0,
		Verified:            verified,
		BuildKeyFingerprint: key.Fingerprint,
		InstanceID:          instanceID,
		Baseline:            append([]verify.Listener(nil), verify.DefaultBaseline...),
		CreatedAt:           time.Now().UTC(),
	}
	record.Timings = manifest.Timings{
		Total:  time.Since(totalStart),
		Build:  buildDuration,
		Boot:   bootDuration,
		Verify: verifyDuration,
	}
	manifestPath := manifest.PathForImage(imagePath)
	if err := manifest.Save(manifestPath, record); err != nil {
		return Result{}, err
	}
	return Result{
		ImagePath:    imagePath,
		ManifestPath: manifestPath,
		Checks:       checks,
		Verified:     verified,
		Manifest:     record,
	}, nil
}

// RunVerify re-runs the checks against an image using its adjacent manifest.
func RunVerify(ctx context.Context, imagePath string, opts Options) (checks []verify.Check, returnErr error) {
	record, err := manifest.Load(manifest.PathForImage(imagePath))
	if err != nil {
		return nil, err
	}
	if validationErrors := spec.Validate(record.Spec); len(validationErrors) != 0 {
		return nil, fmt.Errorf("invalid VM spec in manifest: %v", validationErrors)
	}
	resolved, cleanup, err := resolveOptions(opts)
	if err != nil {
		return nil, err
	}
	defer cleanup()
	key, err := generateBuildKey(resolved.WorkDir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.Remove(key.PrivateKeyPath) }()
	instanceID, err := newInstanceID()
	if err != nil {
		return nil, err
	}
	extraForwards, hostForwards, err := computeHostForwards(record.Spec)
	if err != nil {
		return nil, err
	}

	// Observe the image as it was delivered: re-applying packages or the firewall
	// here would mask anything that was not persisted when the image was built.
	seed, err := render.Render(record.Spec, render.Options{
		AccessOnly:     true,
		BuildPublicKey: key.PublicKey,
		InstanceID:     instanceID,
	})
	if err != nil {
		return nil, fmt.Errorf("render verification seed: %w", err)
	}
	seedISOPath := filepath.Join(resolved.WorkDir, "seed.iso")
	if err := build.WriteSeedISO(seedISOPath, seed); err != nil {
		return nil, err
	}
	overlayPath := filepath.Join(resolved.WorkDir, "overlay.qcow2")
	if err := build.CreateOverlay(imagePath, overlayPath); err != nil {
		return nil, err
	}

	vm, err := runner.Start(ctx, runnerOptions(record.Spec, overlayPath, seedISOPath, resolved.WorkDir, key.PrivateKeyPath, extraForwards))
	if err != nil {
		return nil, fmt.Errorf("start verification VM: %w", err)
	}
	defer func() {
		if err := vm.Stop(); err != nil {
			returnErr = errors.Join(returnErr, fmt.Errorf("stop verification VM: %w", err))
		}
	}()
	if err := vm.WaitReady(ctx); err != nil {
		return nil, err
	}
	prober, err := verify.NewVMProber(vm, key.PrivateKeyPath, "", hostForwards)
	if err != nil {
		return nil, fmt.Errorf("create VM prober: %w", err)
	}
	checks, err = verify.Verify(ctx, record.Spec, prober)
	if err != nil {
		return nil, fmt.Errorf("verify image: %w", err)
	}
	return checks, nil
}

func validateBuildInput(input spec.VMSpec) error {
	if validationErrors := spec.Validate(input); len(validationErrors) != 0 {
		return fmt.Errorf("invalid VM spec: %v", validationErrors)
	}
	if violations := policy.Default().Check(input); len(violations) != 0 {
		return fmt.Errorf("VM spec violates security policy: %v", violations)
	}
	return nil
}

func runnerOptions(input spec.VMSpec, overlayPath, seedISOPath, workDir, keyPath string, forwards []string) runner.Options {
	return runner.Options{
		OverlayPath:          overlayPath,
		SeedISOPath:          seedISOPath,
		CPUs:                 input.Resources.CPUs,
		MemoryMB:             input.Resources.MemoryMB,
		SSHUser:              input.Users[0].Name,
		SSHKeyPath:           keyPath,
		SSHPort:              0,
		ExtraHostForwards:    forwards,
		SerialLogPath:        filepath.Join(workDir, "serial.log"),
		RequireActionsMarker: true,
	}
}

func collectPackageVersions(ctx context.Context, vm *runner.VM, declared []string) ([]manifest.PackageVersion, error) {
	versions := make([]manifest.PackageVersion, 0, len(declared))
	if len(declared) == 0 {
		return versions, nil
	}
	command := "dpkg-query -W -f='${Package} ${Version}\\n' -- " + strings.Join(declared, " ") + " 2>/dev/null || true"
	output, err := vm.Run(ctx, command)
	if err != nil {
		return nil, fmt.Errorf("collect package versions: %w", err)
	}
	versions, err = parsePackageVersions(output)
	if err != nil {
		return nil, fmt.Errorf("collect package versions: %w", err)
	}
	return versions, nil
}

func parsePackageVersions(output string) ([]manifest.PackageVersion, error) {
	versions := make([]manifest.PackageVersion, 0)
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) != 2 {
			return nil, fmt.Errorf("unexpected dpkg-query output line %q", line)
		}
		versions = append(versions, manifest.PackageVersion{Package: fields[0], Version: fields[1]})
	}
	return versions, nil
}

func flattenImage(ctx context.Context, overlayPath, outputPath string) error {
	qemuImg, err := exec.LookPath("qemu-img")
	if err != nil {
		return fmt.Errorf("qemu-img not found in PATH: %w", err)
	}
	command := exec.CommandContext(ctx, qemuImg, "convert", "-O", "qcow2", overlayPath, outputPath)
	output, err := command.CombinedOutput()
	if err != nil {
		message := strings.TrimSpace(string(output))
		if message == "" {
			return fmt.Errorf("flatten qcow2 image: %w", err)
		}
		return fmt.Errorf("flatten qcow2 image: %w: %s", err, message)
	}
	return nil
}

func allChecksPassed(checks []verify.Check) bool {
	for _, check := range checks {
		if !check.Passed {
			return false
		}
	}
	return true
}
