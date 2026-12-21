package build_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/whoisaliaga/vmforge/internal/build"
	"github.com/whoisaliaga/vmforge/internal/render"
	"github.com/whoisaliaga/vmforge/internal/spec"
)

func TestBuildEndToEndOffline(t *testing.T) {
	qemuImg := requireQEMUImg(t)
	tempDir := t.TempDir()
	sourceBase := filepath.Join(tempDir, "source-base.qcow2")
	createQCOW2Base(t, qemuImg, sourceBase)
	baseBytes, err := os.ReadFile(sourceBase)
	if err != nil {
		t.Fatalf("read tiny base: %v", err)
	}
	sum := sha256.Sum256(baseBytes)
	baseSHA256 := hex.EncodeToString(sum[:])

	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		_, _ = w.Write(baseBytes)
	}))
	defer server.Close()

	base := build.BaseImage{Name: spec.SupportedBase, URL: server.URL, SHA256: baseSHA256}
	original, existed := build.Catalog[spec.SupportedBase]
	build.Catalog[spec.SupportedBase] = base
	t.Cleanup(func() {
		if existed {
			build.Catalog[spec.SupportedBase] = original
		} else {
			delete(build.Catalog, spec.SupportedBase)
		}
	})

	input := validBuildSpec()
	opts := build.Options{
		CacheDir:       filepath.Join(tempDir, "cache", "nested"),
		WorkDir:        filepath.Join(tempDir, "work", "nested"),
		BuildPublicKey: testPublicKey(2),
		InstanceID:     "i-build-test",
	}
	output, err := build.Build(context.Background(), input, opts)
	if err != nil {
		t.Fatalf("Build() error = %v", err)
	}

	wantOutput := build.Output{
		BasePath:    filepath.Join(opts.CacheDir, spec.SupportedBase+".img"),
		BaseSHA256:  baseSHA256,
		SeedISOPath: filepath.Join(opts.WorkDir, "seed.iso"),
		OverlayPath: filepath.Join(opts.WorkDir, "overlay.qcow2"),
	}
	if output != wantOutput {
		t.Errorf("Build() output = %#v, want %#v", output, wantOutput)
	}
	for name, path := range map[string]string{
		"base":     output.BasePath,
		"seed ISO": output.SeedISOPath,
		"overlay":  output.OverlayPath,
	} {
		info, statErr := os.Stat(path)
		if statErr != nil {
			t.Errorf("%s path %q: %v", name, path, statErr)
		} else if info.Size() == 0 {
			t.Errorf("%s path %q is empty", name, path)
		}
	}
	if got := hits.Load(); got != 1 {
		t.Errorf("base server hits = %d, want 1", got)
	}

	wantSeed, err := render.Render(input, render.Options{
		BuildPublicKey: opts.BuildPublicKey,
		InstanceID:     opts.InstanceID,
	})
	if err != nil {
		t.Fatalf("Render() error = %v", err)
	}
	files, _ := parseSeedISO(t, output.SeedISOPath)
	if !bytes.Equal(files["USER-DATA;1"], wantSeed.UserData) {
		t.Errorf("seed ISO user-data differs from rendered user-data")
	}
	if !bytes.Equal(files["META-DATA;1"], wantSeed.MetaData) {
		t.Errorf("seed ISO meta-data differs from rendered meta-data")
	}
	if _, exists := files["NETWORK-CONFIG;1"]; exists {
		t.Errorf("seed ISO unexpectedly contains network-config")
	}
	info := readOverlayInfo(t, qemuImg, output.OverlayPath)
	if info.BackingFilename != output.BasePath {
		t.Errorf("overlay backing file = %q, want %q", info.BackingFilename, output.BasePath)
	}
}

func TestBuildValidatesInput(t *testing.T) {
	tests := []struct {
		name      string
		mutate    func(*spec.VMSpec)
		cacheDir  string
		workDir   string
		wantError string
	}{
		{
			name:      "empty cache directory",
			mutate:    func(*spec.VMSpec) {},
			workDir:   "work",
			wantError: "cache directory is required",
		},
		{
			name:      "empty work directory",
			mutate:    func(*spec.VMSpec) {},
			cacheDir:  "cache",
			wantError: "work directory is required",
		},
		{
			name:      "unknown base image",
			mutate:    func(input *spec.VMSpec) { input.Base = "unknown-base" },
			cacheDir:  "cache",
			workDir:   "work",
			wantError: "unknown base image",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			input := validBuildSpec()
			tt.mutate(&input)
			output, err := build.Build(context.Background(), input, build.Options{
				CacheDir:       tt.cacheDir,
				WorkDir:        tt.workDir,
				BuildPublicKey: testPublicKey(2),
				InstanceID:     "i-build-test",
			})
			if err == nil || !strings.Contains(err.Error(), tt.wantError) {
				t.Fatalf("Build() error = %v, want error containing %q", err, tt.wantError)
			}
			if output != (build.Output{}) {
				t.Errorf("Build() returned partial output on error: %#v", output)
			}
		})
	}
}

func validBuildSpec() spec.VMSpec {
	return spec.VMSpec{
		Name: "build-test",
		Base: spec.SupportedBase,
		Resources: spec.Resources{
			CPUs:     1,
			MemoryMB: 512,
			DiskGB:   2,
		},
		Users:    []spec.User{{Name: "deploy"}},
		Firewall: spec.Firewall{Default: "deny"},
	}
}

func testPublicKey(fill byte) string {
	keyType := "ssh-ed25519"
	payload := make([]byte, 4+len(keyType)+4+32)
	binary.BigEndian.PutUint32(payload[:4], uint32(len(keyType)))
	copy(payload[4:], keyType)
	binary.BigEndian.PutUint32(payload[4+len(keyType):], 32)
	for i := 0; i < 32; i++ {
		payload[8+len(keyType)+i] = fill
	}
	return keyType + " " + base64.StdEncoding.EncodeToString(payload)
}
