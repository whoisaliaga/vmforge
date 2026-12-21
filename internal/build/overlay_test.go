package build_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/whoisaliaga/vmforge/internal/build"
)

type overlayInfo struct {
	Format          string `json:"format"`
	BackingFilename string `json:"backing-filename"`
}

func TestCreateOverlay(t *testing.T) {
	qemuImg := requireQEMUImg(t)
	dir := t.TempDir()
	basePath := filepath.Join(dir, "base.qcow2")
	createQCOW2Base(t, qemuImg, basePath)
	overlayPath := filepath.Join(dir, "overlay.qcow2")

	if err := build.CreateOverlay(basePath, overlayPath); err != nil {
		t.Fatalf("CreateOverlay() error = %v", err)
	}
	info := readOverlayInfo(t, qemuImg, overlayPath)
	if info.Format != "qcow2" {
		t.Errorf("overlay format = %q, want qcow2", info.Format)
	}
	if info.BackingFilename != basePath {
		t.Errorf("overlay backing file = %q, want %q", info.BackingFilename, basePath)
	}
}

func TestCreateOverlayMissingQEMUImg(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	err := build.CreateOverlay("base.qcow2", "overlay.qcow2")
	if err == nil || !strings.Contains(err.Error(), "qemu-img") || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("CreateOverlay() error = %v, want clear missing qemu-img error", err)
	}
}

func TestCreateOverlaySurfacesStderr(t *testing.T) {
	dir := t.TempDir()
	fakeQEMUImg := filepath.Join(dir, "qemu-img")
	script := "#!/bin/sh\nprintf 'simulated qemu-img failure\\n' >&2\nexit 7\n"
	if err := os.WriteFile(fakeQEMUImg, []byte(script), 0o755); err != nil {
		t.Fatalf("create fake qemu-img: %v", err)
	}
	t.Setenv("PATH", dir)

	err := build.CreateOverlay("base.qcow2", "overlay.qcow2")
	if err == nil || !strings.Contains(err.Error(), "simulated qemu-img failure") {
		t.Fatalf("CreateOverlay() error = %v, want stderr in error", err)
	}
}

func requireQEMUImg(t *testing.T) string {
	t.Helper()
	path, err := exec.LookPath("qemu-img")
	if err != nil {
		t.Skip("qemu-img is not installed")
	}
	return path
}

func createQCOW2Base(t *testing.T, qemuImg, path string) {
	t.Helper()
	output, err := exec.Command(qemuImg, "create", "-f", "qcow2", path, "1M").CombinedOutput()
	if err != nil {
		t.Fatalf("create tiny qcow2 base: %v\n%s", err, output)
	}
}

func readOverlayInfo(t *testing.T, qemuImg, path string) overlayInfo {
	t.Helper()
	output, err := exec.Command(qemuImg, "info", "--output=json", path).CombinedOutput()
	if err != nil {
		t.Fatalf("inspect overlay: %v\n%s", err, output)
	}
	var info overlayInfo
	if err := json.Unmarshal(output, &info); err != nil {
		t.Fatalf("decode qemu-img info: %v\n%s", err, output)
	}
	return info
}
