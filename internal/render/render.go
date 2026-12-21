// Package render converts a validated VM specification into NoCloud seed files.
package render

import (
	"fmt"
	"net"
	"regexp"

	"github.com/whoisaliaga/vmforge/internal/spec"
	"gopkg.in/yaml.v3"
)

var (
	extraNICNamePattern = regexp.MustCompile(`^[a-z][a-z0-9]{0,14}$`)
	macPattern          = regexp.MustCompile(`^[0-9a-f]{2}(:[0-9a-f]{2}){5}$`)
	managementNICMAC    = "52:54:00:12:34:56"
)

// NIC describes one additional static network interface for a VM.
type NIC struct {
	MAC     string
	Name    string
	Address string // IPv4 CIDR, for example 10.10.0.10/24.
}

// Options contains build-time values that are not part of the VM specification.
// Role optionally supplies the artifacts compiled from a catalog role; they are
// merged into the node seed (packages, template files, typed actions).
type Options struct {
	BuildPublicKey string
	InstanceID     string
	ExtraNICs      []NIC
	Role           *RoleArtifacts
	// AccessOnly renders a verification-only seed: hostname, users, build
	// key, network-config and the actions interpreter are kept, but packages
	// are omitted, no role files are written, and actions.json has an empty
	// actions list so the interpreter still writes actions.ok. The existing
	// image keeps installed packages, services, and firewall state.
	AccessOnly bool
}

// Seed contains the cloud-init NoCloud seed file contents.
type Seed struct {
	UserData      []byte
	MetaData      []byte
	NetworkConfig []byte
}

type userData struct {
	Hostname        string      `yaml:"hostname"`
	DisableRoot     bool        `yaml:"disable_root"`
	SSHPasswordAuth bool        `yaml:"ssh_pwauth"`
	Packages        []string    `yaml:"packages,omitempty"`
	Users           []user      `yaml:"users"`
	WriteFiles      []writeFile `yaml:"write_files"`
	RunCmd          [][]string  `yaml:"runcmd"`
}

type writeFile struct {
	Path        string `yaml:"path"`
	Permissions string `yaml:"permissions"`
	Content     string `yaml:"content"`
}

type user struct {
	Name              string   `yaml:"name"`
	SSHAuthorizedKeys []string `yaml:"ssh_authorized_keys"`
	Sudo              any      `yaml:"sudo"`
	Groups            []string `yaml:"groups,omitempty"`
}

type metaData struct {
	InstanceID    string `yaml:"instance-id"`
	LocalHostname string `yaml:"local-hostname"`
}

type networkConfig struct {
	Version   int                 `yaml:"version"`
	Ethernets map[string]ethernet `yaml:"ethernets"`
}

type ethernet struct {
	DHCP4     bool           `yaml:"dhcp4,omitempty"`
	Addresses []string       `yaml:"addresses,omitempty"`
	Match     *ethernetMatch `yaml:"match,omitempty"`
	SetName   string         `yaml:"set-name,omitempty"`
}

type ethernetMatch struct {
	MACAddress string `yaml:"macaddress"`
}

// Render validates input and opts, then renders cloud-init seed file contents.
func Render(input spec.VMSpec, opts Options) (Seed, error) {
	if validationErrors := spec.Validate(input); len(validationErrors) != 0 {
		return Seed{}, fmt.Errorf("invalid VM spec: %v", validationErrors)
	}
	if opts.BuildPublicKey == "" {
		return Seed{}, fmt.Errorf("build public key is required")
	}
	if !spec.ValidSSHPublicKey(opts.BuildPublicKey) {
		return Seed{}, fmt.Errorf("invalid build public key")
	}
	if opts.InstanceID == "" {
		return Seed{}, fmt.Errorf("instance ID is required")
	}
	if err := validateExtraNICs(input, opts.ExtraNICs); err != nil {
		return Seed{}, err
	}

	users := make([]user, 0, len(input.Users))
	for _, declaredUser := range input.Users {
		keys := make([]string, 0, len(declaredUser.SSHKeys)+1)
		seen := make(map[string]struct{}, len(declaredUser.SSHKeys)+1)
		for _, key := range declaredUser.SSHKeys {
			if _, exists := seen[key]; exists {
				continue
			}
			seen[key] = struct{}{}
			keys = append(keys, key)
		}
		if _, exists := seen[opts.BuildPublicKey]; !exists {
			keys = append(keys, opts.BuildPublicKey)
		}

		var sudo any = false
		var groups []string
		if declaredUser.Sudo {
			sudo = "ALL=(ALL) NOPASSWD:ALL"
			// The sudoers rule grants the capability; group membership is what the
			// verifier observes (`id -nG`) and what `sudo: true` means to an operator.
			groups = []string{"sudo"}
		}
		users = append(users, user{
			Name:              declaredUser.Name,
			SSHAuthorizedKeys: keys,
			Sudo:              sudo,
			Groups:            groups,
		})
	}

	firewallRules := make([]FirewallRule, 0, len(input.Firewall.Allow))
	for _, rule := range input.Firewall.Allow {
		firewallRules = append(firewallRules, FirewallRule{Port: rule.Port, Proto: rule.Proto})
	}
	actions := make([]Action, 0, 1)
	if !opts.AccessOnly {
		if opts.Role != nil {
			actions = append(actions, opts.Role.Actions...)
		}
		actions = append(actions, FirewallApply{Do: "firewall_apply", Default: input.Firewall.Default, Allow: firewallRules})
	}
	actionsDocument := ActionsDocument{Actions: actions}
	if err := actionsDocument.Validate(); err != nil {
		return Seed{}, fmt.Errorf("render actions: %w", err)
	}
	actionsJSON, err := encodeActionsDocument(actionsDocument)
	if err != nil {
		return Seed{}, fmt.Errorf("render actions: %w", err)
	}
	writeFiles := []writeFile{
		{
			Path:        ActionsInterpreterPath,
			Permissions: actionsInterpreterMode,
			Content:     string(InterpreterScript()),
		},
		{
			Path:        ActionsDocumentPath,
			Permissions: actionsDocumentMode,
			Content:     string(actionsJSON),
		},
	}
	if !opts.AccessOnly && opts.Role != nil {
		for _, file := range opts.Role.Files {
			writeFiles = append(writeFiles, writeFile{
				Path:        file.Path,
				Permissions: file.Mode,
				Content:     string(file.Content),
			})
		}
	}
	runCmd := [][]string{{ActionsInterpreterPath, ActionsDocumentPath}}

	var packages []string
	if !opts.AccessOnly {
		packages = mergePackages(input.Packages, opts.Role)
	}
	encodedUserData, err := yaml.Marshal(userData{
		Hostname:        input.Name,
		DisableRoot:     true,
		SSHPasswordAuth: false,
		Packages:        packages,
		Users:           users,
		WriteFiles:      writeFiles,
		RunCmd:          runCmd,
	})
	if err != nil {
		return Seed{}, fmt.Errorf("render user-data: %w", err)
	}

	encodedMetaData, err := yaml.Marshal(metaData{
		InstanceID:    opts.InstanceID,
		LocalHostname: input.Name,
	})
	if err != nil {
		return Seed{}, fmt.Errorf("render meta-data: %w", err)
	}

	seed := Seed{
		UserData: append([]byte("#cloud-config\n"), encodedUserData...),
		MetaData: encodedMetaData,
	}
	if len(input.Network.Interfaces) == 0 && len(opts.ExtraNICs) == 0 {
		return seed, nil
	}

	ethernets := make(map[string]ethernet, len(input.Network.Interfaces)+len(opts.ExtraNICs))
	for _, iface := range input.Network.Interfaces {
		config := ethernet{}
		if iface.Mode == "dhcp" {
			config.DHCP4 = true
		} else {
			config.Addresses = []string{iface.Address}
		}
		if len(input.Network.Interfaces) == 1 {
			// Match the runner NIC's QEMU default MAC address and apply the
			// interface name declared in the spec instead of a kernel name such as ens3.
			config.Match = &ethernetMatch{MACAddress: managementNICMAC}
			config.SetName = iface.Name
		}
		ethernets[iface.Name] = config
	}
	for _, nic := range opts.ExtraNICs {
		ethernets[nic.Name] = ethernet{
			Addresses: []string{nic.Address},
			Match:     &ethernetMatch{MACAddress: nic.MAC},
			SetName:   nic.Name,
		}
	}
	seed.NetworkConfig, err = yaml.Marshal(networkConfig{Version: 2, Ethernets: ethernets})
	if err != nil {
		return Seed{}, fmt.Errorf("render network-config: %w", err)
	}
	return seed, nil
}

func mergePackages(specPackages []string, role *RoleArtifacts) []string {
	var merged []string
	seen := make(map[string]struct{}, len(specPackages))
	appendUnique := func(packages []string) {
		for _, name := range packages {
			if _, exists := seen[name]; exists {
				continue
			}
			seen[name] = struct{}{}
			merged = append(merged, name)
		}
	}
	appendUnique(specPackages)
	if role != nil {
		appendUnique(role.Packages)
	}
	return merged
}

func validateExtraNICs(input spec.VMSpec, nics []NIC) error {
	usedNames := make(map[string]struct{}, len(input.Network.Interfaces)+len(nics))
	for _, iface := range input.Network.Interfaces {
		usedNames[iface.Name] = struct{}{}
	}
	usedMACs := make(map[string]struct{}, len(nics)+1)
	usedMACs[managementNICMAC] = struct{}{}
	for i, nic := range nics {
		prefix := fmt.Sprintf("extraNICs[%d]", i)
		if !extraNICNamePattern.MatchString(nic.Name) {
			return fmt.Errorf("%s.name: must match ^[a-z][a-z0-9]{0,14}$", prefix)
		}
		if _, exists := usedNames[nic.Name]; exists {
			return fmt.Errorf("%s.name: must not be duplicated", prefix)
		}
		usedNames[nic.Name] = struct{}{}
		if !macPattern.MatchString(nic.MAC) {
			return fmt.Errorf("%s.mac: must be a lowercase colon-separated MAC address", prefix)
		}
		if _, exists := usedMACs[nic.MAC]; exists {
			return fmt.Errorf("%s.mac: must not be duplicated", prefix)
		}
		usedMACs[nic.MAC] = struct{}{}
		if err := validateIPv4CIDR(nic.Address); err != nil {
			return fmt.Errorf("%s.address: %w", prefix, err)
		}
	}
	return nil
}

func validateIPv4CIDR(value string) error {
	ip, _, err := net.ParseCIDR(value)
	if err != nil || ip.To4() == nil {
		return fmt.Errorf("must be a valid IPv4 CIDR")
	}
	return nil
}
