package render_test

import (
	"encoding/base64"
	"encoding/binary"
	"reflect"
	"strings"
	"testing"

	"github.com/judainho/vmforge/internal/render"
	"github.com/judainho/vmforge/internal/spec"
	"gopkg.in/yaml.v3"
)

type renderedUserData struct {
	Hostname        string         `yaml:"hostname"`
	DisableRoot     bool           `yaml:"disable_root"`
	SSHPasswordAuth bool           `yaml:"ssh_pwauth"`
	Packages        []string       `yaml:"packages"`
	Users           []renderedUser `yaml:"users"`
	RunCmd          []string       `yaml:"runcmd"`
}

type renderedUser struct {
	Name              string   `yaml:"name"`
	SSHAuthorizedKeys []string `yaml:"ssh_authorized_keys"`
	Sudo              any      `yaml:"sudo"`
}

type renderedMetaData struct {
	InstanceID    string `yaml:"instance-id"`
	LocalHostname string `yaml:"local-hostname"`
}

type renderedNetwork struct {
	Version   int                         `yaml:"version"`
	Ethernets map[string]renderedEthernet `yaml:"ethernets"`
}

type renderedEthernet struct {
	DHCP4     bool                   `yaml:"dhcp4"`
	Addresses []string               `yaml:"addresses"`
	Match     *renderedEthernetMatch `yaml:"match"`
	SetName   string                 `yaml:"set-name"`
}

type renderedEthernetMatch struct {
	MACAddress string `yaml:"macaddress"`
}

func publicKey(fill byte) string {
	keyType := "ssh-ed25519"
	payload := make([]byte, 4+len(keyType)+4+32)
	binary.BigEndian.PutUint32(payload[:4], uint32(len(keyType)))
	copy(payload[4:], keyType)
	binary.BigEndian.PutUint32(payload[4+len(keyType):], 32)
	for i := 0; i < 32; i++ {
		payload[8+len(keyType)+i] = fill
	}
	return keyType + " " + base64.StdEncoding.EncodeToString(payload)
}

func validVMSpec() spec.VMSpec {
	return spec.VMSpec{
		Name: "web-deploy",
		Base: spec.SupportedBase,
		Resources: spec.Resources{
			CPUs:     2,
			MemoryMB: 2048,
			DiskGB:   20,
		},
		Packages: []string{"nginx", "docker.io"},
		Users: []spec.User{{
			Name:    "deploy",
			SSHKeys: []string{publicKey(1)},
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

func validOptions() render.Options {
	return render.Options{BuildPublicKey: publicKey(2), InstanceID: "i-test-0001"}
}

func decodeUserData(t *testing.T, data []byte) renderedUserData {
	t.Helper()
	if !strings.HasPrefix(string(data), "#cloud-config\n") {
		t.Fatalf("user-data does not start with #cloud-config: %q", data)
	}
	var got renderedUserData
	if err := yaml.Unmarshal(data, &got); err != nil {
		t.Fatalf("user-data is not valid YAML: %v\n%s", err, data)
	}
	return got
}

func TestRenderS4Example(t *testing.T) {
	input := validVMSpec()
	opts := validOptions()

	seed, err := render.Render(input, opts)
	if err != nil {
		t.Fatalf("Render() error = %v", err)
	}

	wantUserData := renderedUserData{
		Hostname:        "web-deploy",
		DisableRoot:     true,
		SSHPasswordAuth: false,
		Packages:        []string{"nginx", "docker.io"},
		Users: []renderedUser{{
			Name:              "deploy",
			SSHAuthorizedKeys: []string{publicKey(1), opts.BuildPublicKey},
			Sudo:              false,
		}},
		RunCmd: []string{
			"ufw default deny incoming",
			"ufw default allow outgoing",
			"ufw allow 22/tcp",
			"ufw allow 443/tcp",
			"ufw --force enable",
		},
	}
	if got := decodeUserData(t, seed.UserData); !reflect.DeepEqual(got, wantUserData) {
		t.Errorf("user-data = %#v, want %#v", got, wantUserData)
	}

	var gotMetaData renderedMetaData
	if err := yaml.Unmarshal(seed.MetaData, &gotMetaData); err != nil {
		t.Fatalf("meta-data is not valid YAML: %v\n%s", err, seed.MetaData)
	}
	wantMetaData := renderedMetaData{InstanceID: opts.InstanceID, LocalHostname: input.Name}
	if !reflect.DeepEqual(gotMetaData, wantMetaData) {
		t.Errorf("meta-data = %#v, want %#v", gotMetaData, wantMetaData)
	}

	var gotNetwork renderedNetwork
	if err := yaml.Unmarshal(seed.NetworkConfig, &gotNetwork); err != nil {
		t.Fatalf("network-config is not valid YAML: %v\n%s", err, seed.NetworkConfig)
	}
	wantNetwork := renderedNetwork{
		Version: 2,
		Ethernets: map[string]renderedEthernet{
			"eth0": {DHCP4: true, Match: &renderedEthernetMatch{MACAddress: "52:54:00:12:34:56"}, SetName: "eth0"},
		},
	}
	if !reflect.DeepEqual(gotNetwork, wantNetwork) {
		t.Errorf("network-config = %#v, want %#v", gotNetwork, wantNetwork)
	}
}

func TestRenderInjectsBuildKeyAndMapsSudo(t *testing.T) {
	input := validVMSpec()
	opts := validOptions()
	input.Users = []spec.User{
		{Name: "deploy", SSHKeys: []string{publicKey(1), opts.BuildPublicKey}, Sudo: false},
		{Name: "admin", SSHKeys: []string{publicKey(3)}, Sudo: true},
	}

	seed, err := render.Render(input, opts)
	if err != nil {
		t.Fatalf("Render() error = %v", err)
	}
	got := decodeUserData(t, seed.UserData).Users
	want := []renderedUser{
		{Name: "deploy", SSHAuthorizedKeys: []string{publicKey(1), opts.BuildPublicKey}, Sudo: false},
		{Name: "admin", SSHAuthorizedKeys: []string{publicKey(3), opts.BuildPublicKey}, Sudo: "ALL=(ALL) NOPASSWD:ALL"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("users = %#v, want %#v", got, want)
	}
}

func TestRenderFirewallRunCmd(t *testing.T) {
	tests := []struct {
		name     string
		firewall spec.Firewall
		want     []string
	}{
		{
			name:     "default allow without rules",
			firewall: spec.Firewall{Default: "allow"},
			want: []string{
				"ufw default allow incoming",
				"ufw default allow outgoing",
				"ufw --force enable",
			},
		},
		{
			name: "exact ordered allow rules",
			firewall: spec.Firewall{Default: "deny", Allow: []spec.FirewallRule{
				{Port: 53, Proto: "udp"},
				{Port: 8080, Proto: "tcp"},
			}},
			want: []string{
				"ufw default deny incoming",
				"ufw default allow outgoing",
				"ufw allow 53/udp",
				"ufw allow 8080/tcp",
				"ufw --force enable",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			input := validVMSpec()
			input.Firewall = tt.firewall
			seed, err := render.Render(input, validOptions())
			if err != nil {
				t.Fatalf("Render() error = %v", err)
			}
			if got := decodeUserData(t, seed.UserData).RunCmd; !reflect.DeepEqual(got, tt.want) {
				t.Errorf("runcmd = %#v, want %#v", got, tt.want)
			}
		})
	}
}

func TestRenderRunCmdExcludesFreeText(t *testing.T) {
	input := validVMSpec()
	input.Packages = []string{"foo.bar-baz+1"}
	input.Users[0].SSHKeys = []string{publicKey(1) + " declared-comment"}
	opts := validOptions()
	opts.BuildPublicKey += " build-comment"
	want := []string{
		"ufw default deny incoming",
		"ufw default allow outgoing",
		"ufw allow 22/tcp",
		"ufw allow 443/tcp",
		"ufw --force enable",
	}

	seed, err := render.Render(input, opts)
	if err != nil {
		t.Fatalf("Render() error = %v", err)
	}
	got := decodeUserData(t, seed.UserData).RunCmd
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("runcmd = %#v, want exactly %#v", got, want)
	}
	commands := strings.Join(got, "\n")
	for _, freeText := range []string{input.Packages[0], input.Users[0].SSHKeys[0], opts.BuildPublicKey} {
		if strings.Contains(commands, freeText) {
			t.Errorf("runcmd contains free-text spec value %q", freeText)
		}
	}
}

func TestRenderPackagesOmittedWhenEmpty(t *testing.T) {
	input := validVMSpec()
	input.Packages = nil
	seed, err := render.Render(input, validOptions())
	if err != nil {
		t.Fatalf("Render() error = %v", err)
	}
	var got map[string]any
	if err := yaml.Unmarshal(seed.UserData, &got); err != nil {
		t.Fatalf("user-data is not valid YAML: %v", err)
	}
	if _, exists := got["packages"]; exists {
		t.Errorf("packages key is present for an empty package list: %s", seed.UserData)
	}
}

func TestRenderNetwork(t *testing.T) {
	tests := []struct {
		name       string
		interfaces []spec.Interface
		want       *renderedNetwork
	}{
		{name: "none", interfaces: nil, want: nil},
		{
			name:       "dhcp",
			interfaces: []spec.Interface{{Name: "eth0", Mode: "dhcp"}},
			want: &renderedNetwork{Version: 2, Ethernets: map[string]renderedEthernet{
				"eth0": {DHCP4: true, Match: &renderedEthernetMatch{MACAddress: "52:54:00:12:34:56"}, SetName: "eth0"},
			}},
		},
		{
			name: "static",
			interfaces: []spec.Interface{
				{Name: "eth0", Mode: "static", Address: "192.0.2.10/24"},
				{Name: "eth1", Mode: "dhcp"},
			},
			want: &renderedNetwork{Version: 2, Ethernets: map[string]renderedEthernet{
				"eth0": {Addresses: []string{"192.0.2.10/24"}},
				"eth1": {DHCP4: true},
			}},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			input := validVMSpec()
			input.Network.Interfaces = tt.interfaces
			seed, err := render.Render(input, validOptions())
			if err != nil {
				t.Fatalf("Render() error = %v", err)
			}
			if tt.want == nil {
				if seed.NetworkConfig != nil {
					t.Fatalf("NetworkConfig = %q, want nil", seed.NetworkConfig)
				}
				return
			}
			var got renderedNetwork
			if err := yaml.Unmarshal(seed.NetworkConfig, &got); err != nil {
				t.Fatalf("network-config is not valid YAML: %v", err)
			}
			if !reflect.DeepEqual(got, *tt.want) {
				t.Errorf("network-config = %#v, want %#v", got, *tt.want)
			}
		})
	}
}

func TestRenderRejectsInvalidInput(t *testing.T) {
	tests := []struct {
		name      string
		mutate    func(*spec.VMSpec)
		opts      render.Options
		wantError string
	}{
		{
			name:      "invalid spec",
			mutate:    func(input *spec.VMSpec) { input.Resources.CPUs = 0 },
			opts:      validOptions(),
			wantError: "invalid VM spec",
		},
		{
			name:      "invalid DNS name",
			mutate:    func(input *spec.VMSpec) { input.Name = "Web_Deploy" },
			opts:      validOptions(),
			wantError: "name: must match ^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$",
		},
		{
			name:      "empty build public key",
			mutate:    func(input *spec.VMSpec) {},
			opts:      render.Options{InstanceID: "i-test-0001"},
			wantError: "build public key is required",
		},
		{
			name:      "invalid build public key",
			mutate:    func(input *spec.VMSpec) {},
			opts:      render.Options{BuildPublicKey: "not-a-key", InstanceID: "i-test-0001"},
			wantError: "invalid build public key",
		},
		{
			name:      "empty instance ID",
			mutate:    func(input *spec.VMSpec) {},
			opts:      render.Options{BuildPublicKey: publicKey(2)},
			wantError: "instance ID is required",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			input := validVMSpec()
			tt.mutate(&input)
			seed, err := render.Render(input, tt.opts)
			if err == nil || !strings.Contains(err.Error(), tt.wantError) {
				t.Fatalf("Render() error = %v, want error containing %q", err, tt.wantError)
			}
			if seed.UserData != nil || seed.MetaData != nil || seed.NetworkConfig != nil {
				t.Errorf("Render() returned partial seed on error: %#v", seed)
			}
		})
	}
}
