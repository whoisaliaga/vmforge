package policy

import (
	"fmt"
	"os"
	"runtime"
	"strconv"
	"strings"
	"syscall"
)

const defaultProcMeminfoPath = "/proc/meminfo"

// Host describes the resources available on the machine running the build.
type Host struct {
	CPUs           int
	MemAvailableMB int
	DiskFreeGB     int
}

// TopologyLimits configures the whole-topology resource budget.
type TopologyLimits struct {
	MemoryReserveMB int
	CPUOvercommit   float64
	MaxNodes        int
	PerNode         Policy
}

// NodeResources is the resource request of one expanded node.
type NodeResources struct {
	Name     string
	CPUs     int
	MemoryMB int
	DiskGB   int
}

// DefaultTopologyLimits returns the v2 topology defaults.
func DefaultTopologyLimits() TopologyLimits {
	return TopologyLimits{
		MemoryReserveMB: 2048,
		CPUOvercommit:   1.0,
		MaxNodes:        16,
		PerNode:         Default(),
	}
}

// ReadHost measures the host CPUs, available memory, and free disk space in workDir.
func ReadHost(workDir string) (Host, error) {
	return readHost(workDir, defaultProcMeminfoPath)
}

func readHost(workDir, meminfoPath string) (Host, error) {
	memAvailableMB, err := readMemAvailableMB(meminfoPath)
	if err != nil {
		return Host{}, err
	}
	var stat syscall.Statfs_t
	if err := syscall.Statfs(workDir, &stat); err != nil {
		return Host{}, fmt.Errorf("policy: statfs %s: %w", workDir, err)
	}
	availableBytes := uint64(stat.Bavail) * uint64(stat.Bsize)
	return Host{
		CPUs:           runtime.NumCPU(),
		MemAvailableMB: memAvailableMB,
		DiskFreeGB:     int(availableBytes / (1024 * 1024 * 1024)),
	}, nil
}

func readMemAvailableMB(path string) (int, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, fmt.Errorf("policy: read %s: %w", path, err)
	}
	for _, line := range strings.Split(string(data), "\n") {
		if !strings.HasPrefix(line, "MemAvailable:") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			return 0, fmt.Errorf("policy: malformed MemAvailable entry in %s", path)
		}
		kilobytes, parseErr := strconv.ParseInt(fields[1], 10, 64)
		if parseErr != nil || kilobytes < 0 {
			return 0, fmt.Errorf("policy: malformed MemAvailable value in %s", path)
		}
		return int(kilobytes / 1024), nil
	}
	return 0, fmt.Errorf("policy: MemAvailable not found in %s", path)
}

// CheckTopology validates per-node limits and the aggregate topology budget
// against the host. Zero limits use their documented defaults.
func (p Policy) CheckTopology(nodes []NodeResources, host Host, limits TopologyLimits) []Violation {
	if limits.MemoryReserveMB == 0 {
		limits.MemoryReserveMB = 2048
	}
	if limits.CPUOvercommit <= 0 {
		limits.CPUOvercommit = 1.0
	}
	if limits.MaxNodes == 0 {
		limits.MaxNodes = 16
	}
	perNode := limits.PerNode
	if policyIsZero(perNode) {
		perNode = p
	}
	if policyIsZero(perNode) {
		perNode = Default()
	}

	var violations []Violation
	add := func(field, message, rule string) {
		violations = append(violations, Violation{Field: field, Message: message, Rule: rule})
	}

	totalCPUs := 0
	totalMemoryMB := 0
	totalDiskGB := 0
	for i, node := range nodes {
		totalCPUs += node.CPUs
		totalMemoryMB += node.MemoryMB
		totalDiskGB += node.DiskGB

		if perNode.MaxCPUs > 0 && node.CPUs > perNode.MaxCPUs {
			add(fmt.Sprintf("nodes[%d].cpus", i),
				fmt.Sprintf("node %q requires %d CPUs but per-node limit is %d", node.Name, node.CPUs, perNode.MaxCPUs),
				"max_cpus")
		}
		if perNode.MaxMemoryMB > 0 && node.MemoryMB > perNode.MaxMemoryMB {
			add(fmt.Sprintf("nodes[%d].memory_mb", i),
				fmt.Sprintf("node %q requires %d MB but per-node limit is %d MB", node.Name, node.MemoryMB, perNode.MaxMemoryMB),
				"max_memory_mb")
		}
		if perNode.MaxDiskGB > 0 && node.DiskGB > perNode.MaxDiskGB {
			add(fmt.Sprintf("nodes[%d].disk_gb", i),
				fmt.Sprintf("node %q requires %d GB but per-node limit is %d GB", node.Name, node.DiskGB, perNode.MaxDiskGB),
				"max_disk_gb")
		}
	}

	availableMemoryMB := host.MemAvailableMB - limits.MemoryReserveMB
	if totalMemoryMB > availableMemoryMB {
		add("resources.memory_mb",
			fmt.Sprintf("needs %d MB but only %d MB are available after a %d MB reserve", totalMemoryMB, availableMemoryMB, limits.MemoryReserveMB),
			"topology_memory")
	}

	availableCPUs := float64(host.CPUs) * limits.CPUOvercommit
	if float64(totalCPUs) > availableCPUs {
		add("resources.cpus",
			fmt.Sprintf("needs %d CPUs but only %g CPUs are available with %g overcommit", totalCPUs, availableCPUs, limits.CPUOvercommit),
			"topology_cpus")
	}

	if totalDiskGB > host.DiskFreeGB {
		add("resources.disk_gb",
			fmt.Sprintf("needs %d GB but only %d GB are available", totalDiskGB, host.DiskFreeGB),
			"topology_disk")
	}

	if len(nodes) > limits.MaxNodes {
		add("nodes",
			fmt.Sprintf("needs %d nodes but at most %d are allowed", len(nodes), limits.MaxNodes),
			"max_nodes")
	}

	return violations
}

func policyIsZero(p Policy) bool {
	return p.MaxCPUs == 0 && p.MaxMemoryMB == 0 && p.MaxDiskGB == 0 && len(p.AllowedPackages) == 0
}
