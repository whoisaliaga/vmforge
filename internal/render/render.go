// Package render converts a validated VM specification into NoCloud seed files.
package render

import (
	"fmt"

	"github.com/judainho/vmforge/internal/spec"
	"gopkg.in/yaml.v3"
)

// Options contains build-time values that are not part of the VM specification.
type Options struct {
	BuildPublicKey string
	InstanceID     string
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
		if declaredUser.Sudo {
			sudo = "ALL=(ALL) NOPASSWD:ALL"
		}
		users = append(users, user{
			Name:              declaredUser.Name,
			SSHAuthorizedKeys: keys,
			Sudo:              sudo,
		})
	}

	firewallRules := make([]FirewallRule, 0, len(input.Firewall.Allow))
	for _, rule := range input.Firewall.Allow {
		firewallRules = append(firewallRules, FirewallRule{Port: rule.Port, Proto: rule.Proto})
	}
	actionsDocument := ActionsDocument{Actions: []Action{
		FirewallApply{Do: "firewall_apply", Default: input.Firewall.Default, Allow: firewallRules},
	}}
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
	runCmd := [][]string{{ActionsInterpreterPath, ActionsDocumentPath}}

	encodedUserData, err := yaml.Marshal(userData{
		Hostname:        input.Name,
		DisableRoot:     true,
		SSHPasswordAuth: false,
		Packages:        append([]string(nil), input.Packages...),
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
	if len(input.Network.Interfaces) == 0 {
		return seed, nil
	}

	ethernets := make(map[string]ethernet, len(input.Network.Interfaces))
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
			config.Match = &ethernetMatch{MACAddress: "52:54:00:12:34:56"}
			config.SetName = iface.Name
		}
		ethernets[iface.Name] = config
	}
	seed.NetworkConfig, err = yaml.Marshal(networkConfig{Version: 2, Ethernets: ethernets})
	if err != nil {
		return Seed{}, fmt.Errorf("render network-config: %w", err)
	}
	return seed, nil
}
