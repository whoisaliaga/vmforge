package pipeline

import (
	"context"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestOverlayResizeTargetGrowsOnlyWhenSpecIsLarger(t *testing.T) {
	const base = int64(3758096384) // 3.5 GiB measured base image virtual size
	tests := []struct {
		name    string
		current int64
		diskGB  int
		want    int64
		changed bool
	}{
		{name: "grow to spec", current: base, diskGB: 10, want: 10 * bytesPerGiB, changed: true},
		{name: "equal is no-op", current: 10 * bytesPerGiB, diskGB: 10, want: 10 * bytesPerGiB, changed: false},
		{name: "never shrink", current: 10 * bytesPerGiB, diskGB: 2, want: 10 * bytesPerGiB, changed: false},
		{name: "zero disables resize", current: base, diskGB: 0, want: base, changed: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, changed := overlayResizeTarget(tt.current, tt.diskGB)
			if got != tt.want || changed != tt.changed {
				t.Fatalf("overlayResizeTarget(%d, %d) = (%d, %t), want (%d, %t)", tt.current, tt.diskGB, got, changed, tt.want, tt.changed)
			}
		})
	}
}

func TestEnsureOverlayDiskSizeGrowsQcow2WithoutShrinking(t *testing.T) {
	qemuImg, err := exec.LookPath("qemu-img")
	if err != nil {
		t.Skip("qemu-img not available")
	}
	overlayPath := filepath.Join(t.TempDir(), "overlay.qcow2")
	if output, err := exec.Command(qemuImg, "create", "-f", "qcow2", overlayPath, "1G").CombinedOutput(); err != nil {
		t.Fatalf("qemu-img create: %v: %s", err, output)
	}
	if err := ensureOverlayDiskSize(context.Background(), overlayPath, 2); err != nil {
		t.Fatalf("ensureOverlayDiskSize(2) error = %v", err)
	}
	size, err := qcow2VirtualSize(context.Background(), qemuImg, overlayPath)
	if err != nil {
		t.Fatalf("qcow2VirtualSize() error = %v", err)
	}
	if size != 2*bytesPerGiB {
		t.Fatalf("virtual size after grow = %d, want %d", size, 2*bytesPerGiB)
	}
	if err := ensureOverlayDiskSize(context.Background(), overlayPath, 1); err != nil {
		t.Fatalf("ensureOverlayDiskSize(1) error = %v", err)
	}
	size, err = qcow2VirtualSize(context.Background(), qemuImg, overlayPath)
	if err != nil {
		t.Fatalf("qcow2VirtualSize() error = %v", err)
	}
	if size != 2*bytesPerGiB {
		t.Fatalf("virtual size after smaller spec = %d, want unchanged %d", size, 2*bytesPerGiB)
	}
}
