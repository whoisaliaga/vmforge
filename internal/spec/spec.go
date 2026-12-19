// Package spec defines and validates the declarative VM specification.
package spec

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"
)

const SupportedBase = "ubuntu-24.04"

var (
	dnsLabelPattern    = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	packageNamePattern = regexp.MustCompile(`^[a-z0-9.+_-]+$`)
	userNamePattern    = regexp.MustCompile(`^[a-z_][a-z0-9_-]*$`)
)

// VMSpec is the complete declarative input accepted by vmforge.
type VMSpec struct {
	Name      string    `yaml:"name" json:"name"`
	Base      string    `yaml:"base" json:"base"`
	Resources Resources `yaml:"resources" json:"resources"`
	Packages  []string  `yaml:"packages" json:"packages"`
	Users     []User    `yaml:"users" json:"users"`
	Services  []string  `yaml:"services" json:"services"`
	Firewall  Firewall  `yaml:"firewall" json:"firewall"`
	Network   Network   `yaml:"network" json:"network"`
}

// Resources describes the virtual hardware requested for a VM.
type Resources struct {
	CPUs     int `yaml:"cpus" json:"cpus"`
	MemoryMB int `yaml:"memory_mb" json:"memory_mb"`
	DiskGB   int `yaml:"disk_gb" json:"disk_gb"`
}

// User describes a local account and its authorized SSH public keys.
type User struct {
	Name    string   `yaml:"name" json:"name"`
	SSHKeys []string `yaml:"ssh_keys" json:"ssh_keys"`
	Sudo    bool     `yaml:"sudo" json:"sudo"`
}

// Firewall describes the default policy and explicitly allowed ports.
type Firewall struct {
	Default string         `yaml:"default" json:"default"`
	Allow   []FirewallRule `yaml:"allow" json:"allow"`
}

// FirewallRule permits one TCP or UDP port.
type FirewallRule struct {
	Port  int    `yaml:"port" json:"port"`
	Proto string `yaml:"proto" json:"proto"`
}

// Network contains the VM's network interface declarations.
type Network struct {
	Interfaces []Interface `yaml:"interfaces" json:"interfaces"`
}

// Interface describes one DHCP or static network interface.
type Interface struct {
	Name    string `yaml:"name" json:"name"`
	Mode    string `yaml:"mode" json:"mode"`
	Address string `yaml:"address" json:"address,omitempty"`
}

// ValidationError identifies one invalid field in a specification.
type ValidationError struct {
	Field   string `json:"field"`
	Message string `json:"message"`
}

func (e ValidationError) Error() string {
	if e.Field == "" {
		return e.Message
	}
	return fmt.Sprintf("%s: %s", e.Field, e.Message)
}

// Parse decodes exactly one YAML or JSON document and rejects unknown fields.
func Parse(data []byte) (VMSpec, []ValidationError) {
	var parsed VMSpec
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)

	if err := decoder.Decode(&parsed); err != nil {
		if err == io.EOF {
			return VMSpec{}, []ValidationError{{Field: "$", Message: "document is empty"}}
		}
		return VMSpec{}, []ValidationError{{Field: "$", Message: err.Error()}}
	}

	var extra any
	err := decoder.Decode(&extra)
	switch {
	case err == nil:
		return VMSpec{}, []ValidationError{{Field: "$", Message: "only one YAML or JSON document is allowed"}}
	case err != io.EOF:
		return VMSpec{}, []ValidationError{{Field: "$", Message: err.Error()}}
	}

	return parsed, nil
}

// Validate checks every schema invariant and returns all discovered errors.
func Validate(input VMSpec) []ValidationError {
	var errors []ValidationError
	add := func(field, message string) {
		errors = append(errors, ValidationError{Field: field, Message: message})
	}

	if input.Name == "" {
		add("name", "name is required")
	} else if !dnsLabelPattern.MatchString(input.Name) {
		add("name", "must match ^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$")
	}
	if input.Base != SupportedBase {
		add("base", "base must be "+SupportedBase)
	}
	if input.Resources.CPUs < 1 {
		add("resources.cpus", "must be at least 1")
	}
	if input.Resources.MemoryMB < 256 {
		add("resources.memory_mb", "must be at least 256 MB")
	}
	if input.Resources.DiskGB < 2 {
		add("resources.disk_gb", "must be at least 2 GB")
	}

	validateUniqueNames(input.Packages, "packages", packageNamePattern, add)
	validateUniqueNames(input.Services, "services", packageNamePattern, add)

	if len(input.Users) == 0 {
		add("users", "at least one user is required")
	}
	userNames := make(map[string]struct{}, len(input.Users))
	for i, user := range input.Users {
		prefix := fmt.Sprintf("users[%d]", i)
		if !userNamePattern.MatchString(user.Name) {
			add(prefix+".name", "must match ^[a-z_][a-z0-9_-]*$")
		}
		if _, exists := userNames[user.Name]; exists {
			add(prefix+".name", "must not be duplicated")
		} else {
			userNames[user.Name] = struct{}{}
		}

		sshKeys := make(map[string]struct{}, len(user.SSHKeys))
		for j, key := range user.SSHKeys {
			field := fmt.Sprintf("%s.ssh_keys[%d]", prefix, j)
			if !ValidSSHPublicKey(key) {
				add(field, "must be a valid SSH public key")
			}
			if _, exists := sshKeys[key]; exists {
				add(field, "must not be duplicated")
			} else {
				sshKeys[key] = struct{}{}
			}
		}
	}

	if input.Firewall.Default != "deny" && input.Firewall.Default != "allow" {
		add("firewall.default", "must be deny or allow")
	}
	firewallRules := make(map[[2]any]struct{}, len(input.Firewall.Allow))
	for i, rule := range input.Firewall.Allow {
		prefix := fmt.Sprintf("firewall.allow[%d]", i)
		if rule.Port < 1 || rule.Port > 65535 {
			add(prefix+".port", "must be between 1 and 65535")
		}
		if rule.Proto != "tcp" && rule.Proto != "udp" {
			add(prefix+".proto", "must be tcp or udp")
		}
		key := [2]any{rule.Port, rule.Proto}
		if _, exists := firewallRules[key]; exists {
			add(prefix, "must not be duplicated")
		} else {
			firewallRules[key] = struct{}{}
		}
	}

	interfaceNames := make(map[string]struct{}, len(input.Network.Interfaces))
	for i, iface := range input.Network.Interfaces {
		prefix := fmt.Sprintf("network.interfaces[%d]", i)
		if iface.Name == "" {
			add(prefix+".name", "interface name is required")
		}
		if _, exists := interfaceNames[iface.Name]; exists {
			add(prefix+".name", "must not be duplicated")
		} else {
			interfaceNames[iface.Name] = struct{}{}
		}
		if iface.Mode != "dhcp" && iface.Mode != "static" {
			add(prefix+".mode", "must be dhcp or static")
		}
		if iface.Mode == "static" && iface.Address == "" {
			add(prefix+".address", "address is required when mode is static")
		} else if iface.Address != "" {
			if _, _, err := net.ParseCIDR(iface.Address); err != nil {
				add(prefix+".address", "must be a valid CIDR address")
			}
		}
	}

	return errors
}

func validateUniqueNames(values []string, prefix string, pattern *regexp.Regexp, add func(string, string)) {
	seen := make(map[string]struct{}, len(values))
	for i, value := range values {
		field := fmt.Sprintf("%s[%d]", prefix, i)
		if !pattern.MatchString(value) {
			add(field, "must match ^[a-z0-9.+_-]+$")
		}
		if _, exists := seen[value]; exists {
			add(field, "must not be duplicated")
		} else {
			seen[value] = struct{}{}
		}
	}
}

// ValidDNSLabel reports whether value matches the DNS label rule used for VM names.
func ValidDNSLabel(value string) bool {
	return dnsLabelPattern.MatchString(value)
}

// ValidSSHPublicKey reports whether key contains a supported SSH public key.
func ValidSSHPublicKey(key string) bool {
	fields := strings.Fields(key)
	if len(fields) < 2 {
		return false
	}

	switch fields[0] {
	case "ssh-ed25519", "ssh-rsa",
		"ecdsa-sha2-nistp256", "ecdsa-sha2-nistp384", "ecdsa-sha2-nistp521",
		"sk-ssh-ed25519@openssh.com", "sk-ecdsa-sha2-nistp256@openssh.com":
	default:
		return false
	}

	payload, err := base64.StdEncoding.DecodeString(fields[1])
	if err != nil {
		return false
	}
	reader := sshWireReader{data: payload}
	payloadType, ok := reader.readString()
	if !ok || string(payloadType) != fields[0] {
		return false
	}
	return validSSHKeyMaterial(fields[0], &reader)
}

func validSSHKeyMaterial(keyType string, reader *sshWireReader) bool {
	readString := func(minLength int) ([]byte, bool) {
		value, ok := reader.readString()
		return value, ok && len(value) >= minLength
	}
	readECDSA := func(curve string, pointLength int) bool {
		curveName, ok := readString(1)
		if !ok || string(curveName) != curve {
			return false
		}
		point, ok := readString(pointLength)
		return ok && len(point) == pointLength && point[0] == 4
	}

	var ok bool
	switch keyType {
	case "ssh-ed25519":
		var key []byte
		key, ok = readString(32)
		ok = ok && len(key) == 32
	case "ssh-rsa":
		_, ok = readString(1)
		if ok {
			_, ok = readString(1)
		}
	case "ecdsa-sha2-nistp256":
		ok = readECDSA("nistp256", 65)
	case "ecdsa-sha2-nistp384":
		ok = readECDSA("nistp384", 97)
	case "ecdsa-sha2-nistp521":
		ok = readECDSA("nistp521", 133)
	case "sk-ssh-ed25519@openssh.com":
		var key []byte
		key, ok = readString(32)
		if ok {
			ok = len(key) == 32
		}
		if ok {
			_, ok = readString(1)
		}
	case "sk-ecdsa-sha2-nistp256@openssh.com":
		ok = readECDSA("nistp256", 65)
		if ok {
			_, ok = readString(1)
		}
	}
	return ok && len(reader.data) == 0
}

type sshWireReader struct {
	data []byte
}

func (r *sshWireReader) readString() ([]byte, bool) {
	if len(r.data) < 4 {
		return nil, false
	}
	length := int(binary.BigEndian.Uint32(r.data[:4]))
	r.data = r.data[4:]
	if length < 0 || length > len(r.data) {
		return nil, false
	}
	value := r.data[:length]
	r.data = r.data[length:]
	return value, true
}
