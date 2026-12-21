// Package manifest persists the audit record for a built VM image.
package manifest

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/whoisaliaga/vmforge/internal/llm"
	"github.com/whoisaliaga/vmforge/internal/spec"
	"github.com/whoisaliaga/vmforge/internal/verify"
)

// CurrentVersion is the manifest schema version written by this release.
const CurrentVersion = 1

// BaseImage identifies the pinned cloud image used as the build base.
type BaseImage struct {
	Name   string `json:"name"`
	URL    string `json:"url"`
	SHA256 string `json:"sha256"`
}

// PackageVersion records the version of a package observed in the VM.
type PackageVersion struct {
	Package string `json:"package"`
	Version string `json:"version"`
}

// Timings records the wall-clock duration of each pipeline stage.
type Timings struct {
	Total   time.Duration `json:"total"`
	Build   time.Duration `json:"build"`
	Boot    time.Duration `json:"boot"`
	Verify  time.Duration `json:"verify"`
	AsBuilt time.Duration `json:"as_built,omitempty"`
}

// Manifest contains the information needed to audit and re-verify an image.
type Manifest struct {
	Version             int               `json:"version"`
	Prompt              string            `json:"prompt"`
	Spec                spec.VMSpec       `json:"spec"`
	Model               string            `json:"model"`
	Usage               llm.TokenUsage    `json:"usage"`
	CostUSD             *float64          `json:"cost_usd,omitempty"`
	BaseImage           BaseImage         `json:"base_image"`
	ImagePath           string            `json:"image_path"`
	ImageSHA256         string            `json:"image_sha256"`
	Packages            []PackageVersion  `json:"packages"`
	Checks              []verify.Check    `json:"checks"`
	AsBuiltChecks       []verify.Check    `json:"as_built_checks,omitempty"`
	Retries             int               `json:"retries"`
	Verified            bool              `json:"verified"`
	AsBuiltVerified     bool              `json:"as_built_verified"`
	Timings             Timings           `json:"timings"`
	BuildKeyFingerprint string            `json:"build_key_fingerprint"`
	InstanceID          string            `json:"instance_id"`
	Baseline            []verify.Listener `json:"baseline"`
	CreatedAt           time.Time         `json:"created_at"`
}

// Save writes indented JSON atomically through a temporary file and rename.
func Save(path string, m Manifest) error {
	dir := filepath.Dir(path)
	temp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return fmt.Errorf("create temporary manifest: %w", err)
	}
	tempPath := temp.Name()
	defer func() {
		_ = temp.Close()
		_ = os.Remove(tempPath)
	}()

	encoder := json.NewEncoder(temp)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(m); err != nil {
		return fmt.Errorf("encode manifest: %w", err)
	}
	if err := temp.Close(); err != nil {
		return fmt.Errorf("close temporary manifest: %w", err)
	}
	if err := os.Chmod(tempPath, 0o644); err != nil {
		return fmt.Errorf("set manifest permissions: %w", err)
	}
	if err := os.Rename(tempPath, path); err != nil {
		return fmt.Errorf("store manifest: %w", err)
	}
	return nil
}

// Load reads and decodes a manifest from path.
func Load(path string) (Manifest, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Manifest{}, fmt.Errorf("load manifest %q: %w", path, err)
	}
	var m Manifest
	if err := json.Unmarshal(data, &m); err != nil {
		return Manifest{}, fmt.Errorf("decode manifest %q: %w", path, err)
	}
	return m, nil
}

// PathForImage returns the manifest path associated with an image.
func PathForImage(imagePath string) string {
	return imagePath + ".manifest.json"
}

// SHA256File computes the lowercase hexadecimal SHA-256 digest of a file.
func SHA256File(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("open file for SHA-256: %w", err)
	}
	defer file.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return "", fmt.Errorf("hash file %q: %w", path, err)
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}
