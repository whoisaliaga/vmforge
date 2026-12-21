package policy_test

import (
	"testing"

	"github.com/whoisaliaga/vmforge/internal/policy"
	"github.com/whoisaliaga/vmforge/internal/spec"
)

const testPublicKey = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIAABAgMEBQYHCAkKCwwNDg8QERITFBUWFxgZGhscHR4f"

func validSpec() spec.VMSpec {
	return spec.VMSpec{
		Name:      "web-deploy",
		Base:      "ubuntu-24.04",
		Resources: spec.Resources{CPUs: 2, MemoryMB: 2048, DiskGB: 20},
		Packages:  []string{"nginx", "docker.io"},
		Users:     []spec.User{{Name: "deploy", SSHKeys: []string{testPublicKey}}},
		Services:  []string{"nginx"},
		Firewall: spec.Firewall{
			Default: "deny",
			Allow:   []spec.FirewallRule{{Port: 443, Proto: "tcp"}},
		},
		Network: spec.Network{Interfaces: []spec.Interface{{Name: "eth0", Mode: "dhcp"}}},
	}
}

func TestDefaults(t *testing.T) {
	got := policy.Default()
	if got.MaxCPUs != 8 || got.MaxMemoryMB != 16384 || got.MaxDiskGB != 100 {
		t.Fatalf("Default() = %#v, want 8 CPUs, 16384 MB, 100 GB", got)
	}
	if violations := got.Check(validSpec()); len(violations) != 0 {
		t.Fatalf("Default().Check(valid) = %v", violations)
	}
}

func TestResourceLimits(t *testing.T) {
	tests := []struct {
		name      string
		mutate    func(*spec.VMSpec)
		wantField string
		wantRule  string
	}{
		{name: "CPUs", mutate: func(s *spec.VMSpec) { s.Resources.CPUs = 9 }, wantField: "resources.cpus", wantRule: "max_cpus"},
		{name: "memory", mutate: func(s *spec.VMSpec) { s.Resources.MemoryMB = 16385 }, wantField: "resources.memory_mb", wantRule: "max_memory_mb"},
		{name: "disk", mutate: func(s *spec.VMSpec) { s.Resources.DiskGB = 101 }, wantField: "resources.disk_gb", wantRule: "max_disk_gb"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			input := validSpec()
			tt.mutate(&input)
			got := policy.Default().Check(input)
			if len(got) != 1 || got[0].Field != tt.wantField || got[0].Rule != tt.wantRule || got[0].Message == "" {
				t.Fatalf("Check() = %#v, want one %q violation at %q", got, tt.wantRule, tt.wantField)
			}
		})
	}
}

func TestResourceLimitsAllowExactMaxima(t *testing.T) {
	input := validSpec()
	input.Resources = spec.Resources{CPUs: 8, MemoryMB: 16384, DiskGB: 100}
	if got := policy.Default().Check(input); len(got) != 0 {
		t.Fatalf("Check() rejected exact resource maxima: %v", got)
	}
}

func TestFirewallMustDefaultToDeny(t *testing.T) {
	input := validSpec()
	input.Firewall.Default = "allow"
	got := policy.Default().Check(input)
	want := policy.Violation{Field: "firewall.default", Message: "firewall default must be deny", Rule: "firewall_default_deny"}
	if len(got) != 1 || got[0] != want {
		t.Fatalf("Check() = %#v, want %#v", got, want)
	}
}

func TestPackageAllowlist(t *testing.T) {
	tests := []struct {
		name           string
		allowed        []string
		wantViolations int
	}{
		{name: "nil allows schema-valid packages", allowed: nil, wantViolations: 0},
		{name: "empty allows schema-valid packages", allowed: []string{}, wantViolations: 0},
		{name: "all listed packages allowed", allowed: []string{"nginx", "docker.io", "curl"}, wantViolations: 0},
		{name: "unlisted package rejected", allowed: []string{"nginx"}, wantViolations: 1},
		{name: "all unlisted packages rejected", allowed: []string{"curl"}, wantViolations: 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := policy.Default()
			p.AllowedPackages = tt.allowed
			got := p.Check(validSpec())
			if len(got) != tt.wantViolations {
				t.Fatalf("Check() returned %d violations, want %d: %v", len(got), tt.wantViolations, got)
			}
			for _, violation := range got {
				if violation.Rule != "package_allowlist" || violation.Message == "" {
					t.Fatalf("Check() violation = %#v, want structured package_allowlist violation", violation)
				}
			}
		})
	}
}
