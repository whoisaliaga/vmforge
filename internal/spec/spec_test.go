package spec_test

import (
	"strings"
	"testing"

	"github.com/whoisaliaga/vmforge/internal/spec"
)

const validPublicKey = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIAABAgMEBQYHCAkKCwwNDg8QERITFBUWFxgZGhscHR4f"

const validS4Example = `name: web-deploy
base: ubuntu-24.04
resources: { cpus: 2, memory_mb: 2048, disk_gb: 20 }
packages: [nginx, docker.io]
users:
  - name: deploy
    ssh_keys: ["` + validPublicKey + `"]
    sudo: false
services: [nginx, docker]
firewall:
  default: deny
  allow: [{ port: 22, proto: tcp }, { port: 443, proto: tcp }]
network:
  interfaces: [{ name: eth0, mode: dhcp }]
`

func validVMSpec() spec.VMSpec {
	return spec.VMSpec{
		Name: "web-deploy",
		Base: "ubuntu-24.04",
		Resources: spec.Resources{
			CPUs:     2,
			MemoryMB: 2048,
			DiskGB:   20,
		},
		Packages: []string{"nginx", "docker.io"},
		Users: []spec.User{{
			Name:    "deploy",
			SSHKeys: []string{validPublicKey},
			Sudo:    false,
		}},
		Services: []string{"nginx", "docker"},
		Firewall: spec.Firewall{
			Default: "deny",
			Allow: []spec.FirewallRule{
				{Port: 22, Proto: "tcp"},
				{Port: 443, Proto: "tcp"},
			},
		},
		Network: spec.Network{
			Interfaces: []spec.Interface{{Name: "eth0", Mode: "dhcp"}},
		},
	}
}

func TestParseAndValidateS4Example(t *testing.T) {
	got, parseErrors := spec.Parse([]byte(validS4Example))
	if len(parseErrors) != 0 {
		t.Fatalf("Parse() errors = %v", parseErrors)
	}
	if validationErrors := spec.Validate(got); len(validationErrors) != 0 {
		t.Fatalf("Validate() errors = %v", validationErrors)
	}
	if got.Name != "web-deploy" || got.Users[0].SSHKeys[0] != validPublicKey {
		t.Fatalf("Parse() did not preserve the S4 example: %#v", got)
	}
}

func TestParseJSON(t *testing.T) {
	input := `{"name":"json-vm","base":"ubuntu-24.04","resources":{"cpus":1,"memory_mb":256,"disk_gb":2},"users":[{"name":"deploy","ssh_keys":[],"sudo":false}],"firewall":{"default":"allow","allow":[]},"network":{"interfaces":[]}}`
	got, parseErrors := spec.Parse([]byte(input))
	if len(parseErrors) != 0 {
		t.Fatalf("Parse() errors = %v", parseErrors)
	}
	if validationErrors := spec.Validate(got); len(validationErrors) != 0 {
		t.Fatalf("Validate() errors = %v", validationErrors)
	}
}

func TestValidateRules(t *testing.T) {
	tests := []struct {
		name        string
		mutate      func(*spec.VMSpec)
		wantField   string
		wantMessage string
	}{
		{name: "name required", mutate: func(s *spec.VMSpec) { s.Name = "" }, wantField: "name", wantMessage: "name is required"},
		{name: "base supported", mutate: func(s *spec.VMSpec) { s.Base = "debian-13" }, wantField: "base", wantMessage: "base must be ubuntu-24.04"},
		{name: "cpus minimum", mutate: func(s *spec.VMSpec) { s.Resources.CPUs = 0 }, wantField: "resources.cpus", wantMessage: "must be at least 1"},
		{name: "memory minimum", mutate: func(s *spec.VMSpec) { s.Resources.MemoryMB = 255 }, wantField: "resources.memory_mb", wantMessage: "must be at least 256 MB"},
		{name: "disk minimum", mutate: func(s *spec.VMSpec) { s.Resources.DiskGB = 1 }, wantField: "resources.disk_gb", wantMessage: "must be at least 2 GB"},
		{name: "users required", mutate: func(s *spec.VMSpec) { s.Users = nil }, wantField: "users", wantMessage: "at least one user is required"},
		{name: "package name", mutate: func(s *spec.VMSpec) { s.Packages[0] = "nginx;curl evil.example" }, wantField: "packages[0]", wantMessage: "must match ^[a-z0-9.+_-]+$"},
		{name: "service name", mutate: func(s *spec.VMSpec) { s.Services[0] = "nginx;reboot" }, wantField: "services[0]", wantMessage: "must match ^[a-z0-9.+_-]+$"},
		{name: "user name", mutate: func(s *spec.VMSpec) { s.Users[0].Name = "Deploy" }, wantField: "users[0].name", wantMessage: "must match ^[a-z_][a-z0-9_-]*$"},
		{name: "ssh key placeholder", mutate: func(s *spec.VMSpec) { s.Users[0].SSHKeys[0] = "<clave pública>" }, wantField: "users[0].ssh_keys[0]", wantMessage: "must be a valid SSH public key"},
		{name: "ssh key base64", mutate: func(s *spec.VMSpec) { s.Users[0].SSHKeys[0] = "ssh-ed25519 not-base64" }, wantField: "users[0].ssh_keys[0]", wantMessage: "must be a valid SSH public key"},
		{name: "ssh key payload type", mutate: func(s *spec.VMSpec) {
			s.Users[0].SSHKeys[0] = "ssh-rsa " + strings.TrimPrefix(validPublicKey, "ssh-ed25519 ")
		}, wantField: "users[0].ssh_keys[0]", wantMessage: "must be a valid SSH public key"},
		{name: "firewall default", mutate: func(s *spec.VMSpec) { s.Firewall.Default = "reject" }, wantField: "firewall.default", wantMessage: "must be deny or allow"},
		{name: "firewall port minimum", mutate: func(s *spec.VMSpec) { s.Firewall.Allow[0].Port = 0 }, wantField: "firewall.allow[0].port", wantMessage: "must be between 1 and 65535"},
		{name: "firewall port maximum", mutate: func(s *spec.VMSpec) { s.Firewall.Allow[0].Port = 65536 }, wantField: "firewall.allow[0].port", wantMessage: "must be between 1 and 65535"},
		{name: "firewall protocol", mutate: func(s *spec.VMSpec) { s.Firewall.Allow[0].Proto = "icmp" }, wantField: "firewall.allow[0].proto", wantMessage: "must be tcp or udp"},
		{name: "duplicate packages", mutate: func(s *spec.VMSpec) { s.Packages[1] = s.Packages[0] }, wantField: "packages[1]", wantMessage: "must not be duplicated"},
		{name: "duplicate services", mutate: func(s *spec.VMSpec) { s.Services[1] = s.Services[0] }, wantField: "services[1]", wantMessage: "must not be duplicated"},
		{name: "duplicate users", mutate: func(s *spec.VMSpec) { s.Users = append(s.Users, s.Users[0]) }, wantField: "users[1].name", wantMessage: "must not be duplicated"},
		{name: "duplicate ssh keys", mutate: func(s *spec.VMSpec) { s.Users[0].SSHKeys = append(s.Users[0].SSHKeys, s.Users[0].SSHKeys[0]) }, wantField: "users[0].ssh_keys[1]", wantMessage: "must not be duplicated"},
		{name: "duplicate firewall rules", mutate: func(s *spec.VMSpec) { s.Firewall.Allow[1] = s.Firewall.Allow[0] }, wantField: "firewall.allow[1]", wantMessage: "must not be duplicated"},
		{name: "duplicate interfaces", mutate: func(s *spec.VMSpec) { s.Network.Interfaces = append(s.Network.Interfaces, s.Network.Interfaces[0]) }, wantField: "network.interfaces[1].name", wantMessage: "must not be duplicated"},
		{name: "interface name required", mutate: func(s *spec.VMSpec) { s.Network.Interfaces[0].Name = "" }, wantField: "network.interfaces[0].name", wantMessage: "interface name is required"},
		{name: "interface mode", mutate: func(s *spec.VMSpec) { s.Network.Interfaces[0].Mode = "nat" }, wantField: "network.interfaces[0].mode", wantMessage: "must be dhcp or static"},
		{name: "static address required", mutate: func(s *spec.VMSpec) { s.Network.Interfaces[0].Mode = "static" }, wantField: "network.interfaces[0].address", wantMessage: "address is required when mode is static"},
		{name: "static address CIDR", mutate: func(s *spec.VMSpec) {
			s.Network.Interfaces[0].Mode = "static"
			s.Network.Interfaces[0].Address = "192.0.2.10"
		}, wantField: "network.interfaces[0].address", wantMessage: "must be a valid CIDR address"},
		{name: "optional DHCP address CIDR", mutate: func(s *spec.VMSpec) { s.Network.Interfaces[0].Address = "not-a-cidr" }, wantField: "network.interfaces[0].address", wantMessage: "must be a valid CIDR address"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			input := validVMSpec()
			tt.mutate(&input)
			got := spec.Validate(input)
			if len(got) != 1 {
				t.Fatalf("Validate() returned %d errors, want 1: %v", len(got), got)
			}
			if got[0].Field != tt.wantField || got[0].Message != tt.wantMessage {
				t.Fatalf("Validate() error = %#v, want field %q and message %q", got[0], tt.wantField, tt.wantMessage)
			}
		})
	}
}

func TestValidateNameDNSLabel(t *testing.T) {
	tests := []struct {
		name  string
		value string
		valid bool
	}{
		{name: "single character", value: "a", valid: true},
		{name: "S4 example", value: "web-deploy", valid: true},
		{name: "digits", value: "0web-1", valid: true},
		{name: "maximum length", value: strings.Repeat("a", 63), valid: true},
		{name: "uppercase", value: "Web-deploy", valid: false},
		{name: "underscore", value: "web_deploy", valid: false},
		{name: "leading hyphen", value: "-web", valid: false},
		{name: "trailing hyphen", value: "web-", valid: false},
		{name: "too long", value: strings.Repeat("a", 64), valid: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			input := validVMSpec()
			input.Name = tt.value
			got := spec.Validate(input)
			if tt.valid {
				if len(got) != 0 {
					t.Fatalf("Validate() rejected valid DNS label %q: %v", tt.value, got)
				}
				return
			}
			wantMessage := "must match ^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$"
			if len(got) != 1 || got[0].Field != "name" || got[0].Message != wantMessage {
				t.Fatalf("Validate() errors = %#v, want name DNS-label error", got)
			}
		})
	}
}

func TestValidateResourceAndPortBoundaries(t *testing.T) {
	input := validVMSpec()
	input.Resources = spec.Resources{CPUs: 1, MemoryMB: 256, DiskGB: 2}
	input.Firewall.Allow = []spec.FirewallRule{{Port: 1, Proto: "tcp"}, {Port: 65535, Proto: "udp"}}
	if got := spec.Validate(input); len(got) != 0 {
		t.Fatalf("Validate() rejected valid boundaries: %v", got)
	}
}

func TestParseRejectsUnknownFields(t *testing.T) {
	tests := []struct {
		name  string
		input string
	}{
		{name: "YAML command", input: validS4Example + "runcmd: [curl evil.example]\n"},
		{name: "nested YAML field", input: strings.Replace(validS4Example, "resources: { cpus: 2,", "resources: { command: reboot, cpus: 2,", 1)},
		{name: "JSON command", input: `{"name":"json-vm","base":"ubuntu-24.04","resources":{"cpus":1,"memory_mb":256,"disk_gb":2},"firewall":{"default":"deny"},"runcmd":["reboot"]}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, got := spec.Parse([]byte(tt.input))
			if len(got) != 1 || got[0].Field != "$" || !strings.Contains(got[0].Message, "not found") {
				t.Fatalf("Parse() errors = %#v, want one structured unknown-field error", got)
			}
		})
	}
}

func TestParseRejectsMultipleDocuments(t *testing.T) {
	_, got := spec.Parse([]byte(validS4Example + "---\nname: smuggled\n"))
	if len(got) != 1 || got[0].Field != "$" || got[0].Message != "only one YAML or JSON document is allowed" {
		t.Fatalf("Parse() errors = %#v, want one multiple-document error", got)
	}
}
