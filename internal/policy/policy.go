// Package policy applies security and resource policies to valid VM specs.
package policy

import (
	"fmt"

	"github.com/whoisaliaga/vmforge/internal/spec"
)

// Policy configures package and resource restrictions.
type Policy struct {
	AllowedPackages []string
	MaxCPUs         int
	MaxMemoryMB     int
	MaxDiskGB       int
}

// Violation identifies a policy rule rejected for a specific spec field.
type Violation struct {
	Field   string `json:"field"`
	Message string `json:"message"`
	Rule    string `json:"rule"`
}

// Default returns the v1 resource limits and an unrestricted package allowlist.
func Default() Policy {
	return Policy{
		MaxCPUs:     8,
		MaxMemoryMB: 16384,
		MaxDiskGB:   100,
	}
}

// Check returns every policy violation in deterministic spec order.
func (p Policy) Check(input spec.VMSpec) []Violation {
	var violations []Violation
	add := func(field, message, rule string) {
		violations = append(violations, Violation{Field: field, Message: message, Rule: rule})
	}

	if input.Resources.CPUs > p.MaxCPUs {
		add("resources.cpus", fmt.Sprintf("must not exceed %d CPUs", p.MaxCPUs), "max_cpus")
	}
	if input.Resources.MemoryMB > p.MaxMemoryMB {
		add("resources.memory_mb", fmt.Sprintf("must not exceed %d MB", p.MaxMemoryMB), "max_memory_mb")
	}
	if input.Resources.DiskGB > p.MaxDiskGB {
		add("resources.disk_gb", fmt.Sprintf("must not exceed %d GB", p.MaxDiskGB), "max_disk_gb")
	}
	if input.Firewall.Default != "deny" {
		add("firewall.default", "firewall default must be deny", "firewall_default_deny")
	}

	if len(p.AllowedPackages) > 0 {
		allowed := make(map[string]struct{}, len(p.AllowedPackages))
		for _, name := range p.AllowedPackages {
			allowed[name] = struct{}{}
		}
		for i, name := range input.Packages {
			if _, ok := allowed[name]; !ok {
				add(fmt.Sprintf("packages[%d]", i), "package is not in the allowed package list", "package_allowlist")
			}
		}
	}

	return violations
}
