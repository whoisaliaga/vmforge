package pipeline

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
)

const bytesPerGiB = int64(1) << 30

// overlayResizeTarget decides whether an overlay must grow to honor the
// declared disk_gb budget. It never shrinks a base image larger than the spec.
func overlayResizeTarget(currentVirtualBytes int64, diskGB int) (int64, bool) {
	if diskGB <= 0 {
		return currentVirtualBytes, false
	}
	target := int64(diskGB) * bytesPerGiB
	if target <= currentVirtualBytes {
		return currentVirtualBytes, false
	}
	return target, true
}

// ensureOverlayDiskSize grows an overlay's virtual disk to the declared
// disk_gb so the guest root filesystem is not left nearly full (which makes
// cloud-init fail closed with ENOSPC on later as-built boots).
func ensureOverlayDiskSize(ctx context.Context, overlayPath string, diskGB int) error {
	if diskGB <= 0 {
		return nil
	}
	qemuImg, err := exec.LookPath("qemu-img")
	if err != nil {
		return fmt.Errorf("qemu-img not found in PATH: %w", err)
	}
	current, err := qcow2VirtualSize(ctx, qemuImg, overlayPath)
	if err != nil {
		return err
	}
	target, changed := overlayResizeTarget(current, diskGB)
	if !changed {
		return nil
	}
	command := exec.CommandContext(ctx, qemuImg, "resize", overlayPath, strconv.FormatInt(target, 10))
	output, err := command.CombinedOutput()
	if err != nil {
		message := strings.TrimSpace(string(output))
		if message == "" {
			return fmt.Errorf("resize qcow2 overlay to %d GB: %w", diskGB, err)
		}
		return fmt.Errorf("resize qcow2 overlay to %d GB: %w: %s", diskGB, err, message)
	}
	return nil
}

func qcow2VirtualSize(ctx context.Context, qemuImg, imagePath string) (int64, error) {
	command := exec.CommandContext(ctx, qemuImg, "info", "--output=json", imagePath)
	output, err := command.CombinedOutput()
	if err != nil {
		message := strings.TrimSpace(string(output))
		if message == "" {
			return 0, fmt.Errorf("inspect qcow2 image %s: %w", imagePath, err)
		}
		return 0, fmt.Errorf("inspect qcow2 image %s: %w: %s", imagePath, err, message)
	}
	var info struct {
		VirtualSize int64 `json:"virtual-size"`
	}
	if err := json.Unmarshal(output, &info); err != nil {
		return 0, fmt.Errorf("parse qemu-img info for %s: %w", imagePath, err)
	}
	if info.VirtualSize <= 0 {
		return 0, fmt.Errorf("parse qemu-img info for %s: non-positive virtual size %d", imagePath, info.VirtualSize)
	}
	return info.VirtualSize, nil
}
