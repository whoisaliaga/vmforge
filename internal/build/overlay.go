package build

import (
	"fmt"
	"os/exec"
	"strings"
)

// CreateOverlay creates a qcow2 overlay backed by basePath.
func CreateOverlay(basePath, overlayPath string) error {
	qemuImg, err := exec.LookPath("qemu-img")
	if err != nil {
		return fmt.Errorf("qemu-img not found in PATH: %w", err)
	}
	command := exec.Command(qemuImg, "create", "-f", "qcow2", "-b", basePath, "-F", "qcow2", overlayPath)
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
