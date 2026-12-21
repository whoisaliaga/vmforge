package manifest_test

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/whoisaliaga/vmforge/internal/llm"
	"github.com/whoisaliaga/vmforge/internal/manifest"
	"github.com/whoisaliaga/vmforge/internal/spec"
	"github.com/whoisaliaga/vmforge/internal/verify"
)

func TestSaveLoadRoundTrip(t *testing.T) {
	dir := t.TempDir()
	imagePath := filepath.Join(dir, "web.qcow2")
	path := manifest.PathForImage(imagePath)
	costUSD := 0.001234
	want := manifest.Manifest{
		Version: 1,
		Prompt:  "Ubuntu web server",
		Spec: spec.VMSpec{
			Name:  "web",
			Base:  spec.SupportedBase,
			Users: []spec.User{{Name: "deploy"}},
		},
		Model:   "offline",
		Usage:   llm.TokenUsage{TokensIn: 100, TokensOut: 50, CacheTokens: 20},
		CostUSD: &costUSD,
		BaseImage: manifest.BaseImage{
			Name:   spec.SupportedBase,
			URL:    "https://example.test/base.qcow2",
			SHA256: "base-sha",
		},
		ImagePath:   imagePath,
		ImageSHA256: "image-sha",
		Packages: []manifest.PackageVersion{
			{Package: "nginx", Version: "1.24.0-2ubuntu7"},
		},
		Checks: []verify.Check{{
			ID: "ssh.root_login_off", Kind: "ssh",
			Expected: "root login rejected", Observed: "root login rejected", Passed: true,
		}},
		AsBuiltChecks: []verify.Check{{
			ID: "pkg.nginx", Kind: "package",
			Expected: "install ok installed", Observed: "install ok installed", Passed: true,
		}},
		AsBuiltVerified: true,
		Retries:         0,
		Verified:        true,
		Timings: manifest.Timings{
			Total:   10 * time.Second,
			Build:   4 * time.Second,
			Boot:    3 * time.Second,
			Verify:  2 * time.Second,
			AsBuilt: 5 * time.Second,
		},
		BuildKeyFingerprint: "SHA256:build-key",
		InstanceID:          "i-test",
		Baseline:            append([]verify.Listener(nil), verify.DefaultBaseline...),
		CreatedAt:           time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC),
	}

	if err := manifest.Save(path, want); err != nil {
		t.Fatalf("Save() error = %v", err)
	}
	encoded, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read saved manifest: %v", err)
	}
	if !bytes.HasPrefix(encoded, []byte("{\n  \"version\": 1,")) || !bytes.HasSuffix(encoded, []byte("\n")) {
		t.Fatalf("Save() did not write indented JSON with a trailing newline:\n%s", encoded)
	}
	for _, key := range []string{
		`"base_image"`, `"image_path"`, `"image_sha256"`, `"build_key_fingerprint"`,
		`"instance_id"`, `"created_at"`, `"total"`, `"build"`, `"boot"`, `"verify"`,
		`"as_built"`, `"as_built_checks"`, `"as_built_verified"`,
		`"usage"`, `"tokens_in"`, `"tokens_out"`, `"cache_tokens"`, `"cost_usd"`,
	} {
		if !bytes.Contains(encoded, []byte(key)) {
			t.Errorf("saved JSON does not contain snake_case key %s", key)
		}
	}

	got, err := manifest.Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Load() =\n%#v\nwant:\n%#v", got, want)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read manifest directory: %v", err)
	}
	if len(entries) != 1 || entries[0].Name() != filepath.Base(path) {
		t.Fatalf("Save() left temporary files behind: %v", entries)
	}
}

func TestLoadRejectsMissingAndInvalidFiles(t *testing.T) {
	dir := t.TempDir()
	if _, err := manifest.Load(filepath.Join(dir, "missing.json")); err == nil {
		t.Fatal("Load(missing) error = nil")
	}
	path := filepath.Join(dir, "invalid.json")
	if err := os.WriteFile(path, []byte("{not-json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := manifest.Load(path); err == nil || !strings.Contains(err.Error(), "decode manifest") {
		t.Fatalf("Load(invalid) error = %v, want decode context", err)
	}
}

func TestPathForImageAndSHA256File(t *testing.T) {
	imagePath := filepath.Join("output", "web.qcow2")
	if got, want := manifest.PathForImage(imagePath), imagePath+".manifest.json"; got != want {
		t.Errorf("PathForImage() = %q, want %q", got, want)
	}
	path := filepath.Join(t.TempDir(), "image.qcow2")
	if err := os.WriteFile(path, []byte("vmforge\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := manifest.SHA256File(path)
	if err != nil {
		t.Fatalf("SHA256File() error = %v", err)
	}
	const want = "c4baa5d1f7a64647f8dc93f7ac76e0ec583094e6c80397b354f437da3499bee0"
	if got != want {
		t.Errorf("SHA256File() = %q, want %q", got, want)
	}
	if _, err := manifest.SHA256File(path + ".missing"); err == nil {
		t.Fatal("SHA256File(missing) error = nil")
	}
}

func TestLoadLegacyManifestWithoutAsBuiltFields(t *testing.T) {
	dir := t.TempDir()
	path := manifest.PathForImage(filepath.Join(dir, "legacy.qcow2"))
	legacy := `{
  "version": 1,
  "spec": {"name": "legacy", "base": "ubuntu-24.04", "users": [{"name": "deploy"}]},
  "checks": [{"id": "ssh.root_login_off", "kind": "ssh", "expected": "rejected", "observed": "rejected", "passed": true}],
  "verified": true,
  "timings": {"total": 10000000000, "build": 4000000000, "boot": 3000000000, "verify": 2000000000}
}
`
	if err := os.WriteFile(path, []byte(legacy), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := manifest.Load(path)
	if err != nil {
		t.Fatalf("Load(legacy) error = %v", err)
	}
	if got.Version != 1 || !got.Verified || len(got.Checks) != 1 {
		t.Fatalf("Load(legacy) = %#v, want version 1 verified manifest with checks", got)
	}
	if got.AsBuiltVerified || got.AsBuiltChecks != nil || got.Timings.AsBuilt != 0 {
		t.Errorf("Load(legacy) as-built fields = %t/%#v/%s, want zero values", got.AsBuiltVerified, got.AsBuiltChecks, got.Timings.AsBuilt)
	}
}
