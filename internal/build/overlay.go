package build

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
)

// CreateOverlay creates a qcow2 overlay backed by basePath.
func CreateOverlay(basePath, overlayPath string) error {
	qemuImg, err := exec.LookPath("qemu-img")
	if err != nil {
		return fmt.Errorf("qemu-img not found in PATH: %w", err)
	}
	// qemu-img resolves a relative backing file against the overlay's directory,
	// not the caller's working directory, so always pass an absolute path.
	absBase, err := filepath.Abs(basePath)
	if err != nil {
		return fmt.Errorf("resolve base image path: %w", err)
	}
	command := exec.Command(qemuImg, "create", "-f", "qcow2", "-b", absBase, "-F", "qcow2", overlayPath)
	output, err := command.CombinedOutput()
	if err != nil {
		message := strings.TrimSpace(string(output))
		if message == "" {
			return fmt.Errorf("create qcow2 overlay: %w", err)
		}
		return fmt.Errorf("create qcow2 overlay: %w: %s", err, message)
	}
	return nil
}
