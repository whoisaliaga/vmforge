package build_test

import (
	"path/filepath"
	"testing"

	"github.com/whoisaliaga/vmforge/internal/build"
)

// qemu-img resolves a relative backing file against the overlay's directory, not
// the caller's, so a relative base path must be made absolute first.
func TestCreateOverlayResolvesRelativeBasePath(t *testing.T) {
	qemuImg := requireQEMUImg(t)
	baseDir := t.TempDir()
	createQCOW2Base(t, qemuImg, filepath.Join(baseDir, "base.qcow2"))
	overlayPath := filepath.Join(t.TempDir(), "overlay.qcow2")

	t.Chdir(baseDir)
	if err := build.CreateOverlay("base.qcow2", overlayPath); err != nil {
		t.Fatalf("CreateOverlay(relative base) error = %v", err)
	}
	info := readOverlayInfo(t, qemuImg, overlayPath)
	if want := filepath.Join(baseDir, "base.qcow2"); info.BackingFilename != want {
		t.Errorf("overlay backing file = %q, want absolute %q", info.BackingFilename, want)
	}
}
