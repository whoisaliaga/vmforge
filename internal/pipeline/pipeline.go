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

	"github.com/whoisaliaga/vmforge/internal/build"
	"github.com/whoisaliaga/vmforge/internal/manifest"
	"github.com/whoisaliaga/vmforge/internal/policy"
	"github.com/whoisaliaga/vmforge/internal/render"
	"github.com/whoisaliaga/vmforge/internal/runner"
	"github.com/whoisaliaga/vmforge/internal/spec"
	"github.com/whoisaliaga/vmforge/internal/verify"
)

// Result identifies the artifacts and verification verdict produced by RunBuild.
type Result struct {
	ImagePath               string
	ManifestPath            string
	Checks                  []verify.Check
	AsBuiltChecks           []verify.Check
	Verified                bool
	AsBuiltVerified         bool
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
	allocator := newHostPortAllocator()
	defer func() { _ = allocator.release() }()
	sshPort, extraForwards, hostForwards, err := allocateForwardSet(input, allocator)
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
	if err := ensureOverlayDiskSize(ctx, artifacts.OverlayPath, input.Resources.DiskGB); err != nil {
		return Result{}, fmt.Errorf("resize build overlay: %w", err)
	}

	if err := allocator.release(); err != nil {
		return Result{}, fmt.Errorf("release host port reservations: %w", err)
	}
	bootStart := time.Now()
	vm, err := runner.Start(ctx, runnerOptions(input, artifacts.OverlayPath, artifacts.SeedISOPath, resolved.WorkDir, key.PrivateKeyPath, sshPort, extraForwards, resolved.WaitTimeout))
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

	// Boot the flattened delivered image as built, with an access-only seed and
	// a fresh key, so the verdict covers what the recipient will actually run.
	asBuiltStart := time.Now()
	asBuiltChecks, err := verifyImageAsBuilt(ctx, input, imagePath, resolved)
	asBuiltDuration := time.Since(asBuiltStart)
	if err != nil {
		return Result{}, fmt.Errorf("as-built verification: %w", err)
	}
	verified, asBuiltVerified := verdictFromChecks(checks, asBuiltChecks)

	base := build.Catalog[input.Base]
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
		AsBuiltChecks:       asBuiltChecks,
		Retries:             0,
		Verified:            verified,
		AsBuiltVerified:     asBuiltVerified,
		BuildKeyFingerprint: key.Fingerprint,
		InstanceID:          instanceID,
		Baseline:            append([]verify.Listener(nil), verify.DefaultBaseline...),
		CreatedAt:           time.Now().UTC(),
	}
	record.Timings = manifest.Timings{
		Total:   time.Since(totalStart),
		Build:   buildDuration,
		Boot:    bootDuration,
		Verify:  verifyDuration,
		AsBuilt: asBuiltDuration,
	}
	manifestPath := manifest.PathForImage(imagePath)
	if err := manifest.Save(manifestPath, record); err != nil {
		return Result{}, err
	}
	return Result{
		ImagePath:       imagePath,
		ManifestPath:    manifestPath,
		Checks:          checks,
		AsBuiltChecks:   asBuiltChecks,
		Verified:        verified,
		AsBuiltVerified: asBuiltVerified,
		Manifest:        record,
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
	return verifyImageAsBuilt(ctx, record.Spec, imagePath, resolved)
}

// verifyImageAsBuilt observes an image as it was delivered: a fresh overlay
// with an access-only seed, a fresh build key and instance ID, readiness
// including the actions marker, the normal behavioral checks, and guaranteed
// VM stop and work-directory cleanup. It never reinstalls packages or
// re-applies the firewall, so anything not persisted in the image fails.
func verifyImageAsBuilt(ctx context.Context, input spec.VMSpec, imagePath string, resolved Options) (checks []verify.Check, returnErr error) {
	if err := os.MkdirAll(resolved.WorkDir, 0o755); err != nil {
		return nil, fmt.Errorf("create verification work directory: %w", err)
	}
	workDir, err := os.MkdirTemp(resolved.WorkDir, "verify-")
	if err != nil {
		return nil, fmt.Errorf("create verification work directory: %w", err)
	}
	defer func() { _ = os.RemoveAll(workDir) }()
	key, err := generateBuildKey(workDir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.Remove(key.PrivateKeyPath) }()
	instanceID, err := newInstanceID()
	if err != nil {
		return nil, err
	}
	allocator := newHostPortAllocator()
	defer func() { _ = allocator.release() }()
	sshPort, extraForwards, hostForwards, err := allocateForwardSet(input, allocator)
	if err != nil {
		return nil, err
	}

	seed, err := render.Render(input, render.Options{
		AccessOnly:     true,
		BuildPublicKey: key.PublicKey,
		InstanceID:     instanceID,
	})
	if err != nil {
		return nil, fmt.Errorf("render verification seed: %w", err)
	}
	seedISOPath := filepath.Join(workDir, "seed.iso")
	if err := build.WriteSeedISO(seedISOPath, seed); err != nil {
		return nil, err
	}
	overlayPath := filepath.Join(workDir, "overlay.qcow2")
	if err := build.CreateOverlay(imagePath, overlayPath); err != nil {
		return nil, err
	}

	if err := allocator.release(); err != nil {
		return nil, fmt.Errorf("release host port reservations: %w", err)
	}
	vm, err := runner.Start(ctx, runnerOptions(input, overlayPath, seedISOPath, workDir, key.PrivateKeyPath, sshPort, extraForwards, resolved.WaitTimeout))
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
	checks, err = verify.Verify(ctx, input, prober)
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

func runnerOptions(input spec.VMSpec, overlayPath, seedISOPath, workDir, keyPath string, sshPort int, forwards []string, waitTimeout time.Duration) runner.Options {
	return runner.Options{
		OverlayPath:          overlayPath,
		SeedISOPath:          seedISOPath,
		CPUs:                 input.Resources.CPUs,
		MemoryMB:             input.Resources.MemoryMB,
		SSHUser:              input.Users[0].Name,
		SSHKeyPath:           keyPath,
		SSHPort:              sshPort,
		ExtraHostForwards:    forwards,
		SerialLogPath:        filepath.Join(workDir, "serial.log"),
		WaitTimeout:          waitTimeout,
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

// verdictFromChecks combines the live-VM checks with the as-built checks of the
// flattened delivered image. A build is verified only when both pass.
func verdictFromChecks(liveChecks, asBuiltChecks []verify.Check) (verified, asBuiltVerified bool) {
	asBuiltVerified = allChecksPassed(asBuiltChecks)
	verified = allChecksPassed(liveChecks) && asBuiltVerified
	return verified, asBuiltVerified
}
