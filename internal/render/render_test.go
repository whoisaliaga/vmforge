package render_test

import (
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/whoisaliaga/vmforge/internal/render"
	"github.com/whoisaliaga/vmforge/internal/spec"
	"gopkg.in/yaml.v3"
)

type renderedUserData struct {
	Hostname        string              `yaml:"hostname"`
	DisableRoot     bool                `yaml:"disable_root"`
	SSHPasswordAuth bool                `yaml:"ssh_pwauth"`
	Packages        []string            `yaml:"packages"`
	Users           []renderedUser      `yaml:"users"`
	WriteFiles      []renderedWriteFile `yaml:"write_files"`
	RunCmd          [][]string          `yaml:"runcmd"`
}

type renderedWriteFile struct {
	Path        string `yaml:"path"`
	Permissions string `yaml:"permissions"`
	Content     string `yaml:"content"`
}

type renderedActionsDocument struct {
	Actions []renderedAction `json:"actions"`
}

type renderedAction struct {
	Do              string                 `json:"do"`
	URL             string                 `json:"url"`
	SHA256          string                 `json:"sha256"`
	Dest            string                 `json:"dest"`
	Mode            string                 `json:"mode"`
	StripComponents int                    `json:"strip_components"`
	CN              string                 `json:"cn"`
	Cert            string                 `json:"cert"`
	Key             string                 `json:"key"`
	Days            int                    `json:"days"`
	Unit            string                 `json:"unit"`
	Default         string                 `json:"default"`
	Allow           []renderedFirewallRule `json:"allow"`
}

type renderedFirewallRule struct {
	Port  int    `json:"port"`
	Proto string `json:"proto"`
}

type renderedUser struct {
	Name              string   `yaml:"name"`
	SSHAuthorizedKeys []string `yaml:"ssh_authorized_keys"`
	Sudo              any      `yaml:"sudo"`
	Groups            []string `yaml:"groups"`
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

	gotUserData := decodeUserData(t, seed.UserData)
	if gotUserData.Hostname != "web-deploy" || !gotUserData.DisableRoot || gotUserData.SSHPasswordAuth {
		t.Errorf("user-data base fields = %#v", gotUserData)
	}
	if !reflect.DeepEqual(gotUserData.Packages, []string{"nginx", "docker.io"}) {
		t.Errorf("packages = %#v", gotUserData.Packages)
	}
	wantUsers := []renderedUser{{
		Name:              "deploy",
		SSHAuthorizedKeys: []string{publicKey(1), opts.BuildPublicKey},
		Sudo:              false,
	}}
	if !reflect.DeepEqual(gotUserData.Users, wantUsers) {
		t.Errorf("users = %#v, want %#v", gotUserData.Users, wantUsers)
	}
	wantRunCmd := [][]string{{"/usr/local/sbin/vmforge-actions", "/etc/vmforge/actions.json"}}
	if !reflect.DeepEqual(gotUserData.RunCmd, wantRunCmd) {
		t.Errorf("runcmd = %#v, want exactly %#v", gotUserData.RunCmd, wantRunCmd)
	}
	assertWriteFiles(t, gotUserData.WriteFiles)
	wantActions := []renderedAction{{
		Do:      "firewall_apply",
		Default: "deny",
		Allow: []renderedFirewallRule{
			{Port: 22, Proto: "tcp"},
			{Port: 443, Proto: "tcp"},
		},
	}}
	if gotActions := decodeWriteFileActions(t, gotUserData.WriteFiles); !reflect.DeepEqual(gotActions, wantActions) {
		t.Errorf("actions.json = %#v, want %#v", gotActions, wantActions)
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

func assertWriteFiles(t *testing.T, files []renderedWriteFile) {
	t.Helper()
	if len(files) != 2 {
		t.Fatalf("write_files = %#v, want interpreter and actions.json", files)
	}
	if files[0].Path != "/usr/local/sbin/vmforge-actions" || files[0].Permissions != "0755" {
		t.Errorf("interpreter write_file = %#v", files[0])
	}
	if !strings.HasPrefix(files[0].Content, "#!") || !strings.Contains(files[0].Content, "vmforge-actions") {
		t.Errorf("interpreter write_file content does not look like the interpreter: %q", files[0].Content)
	}
	if files[1].Path != "/etc/vmforge/actions.json" || files[1].Permissions != "0644" {
		t.Errorf("actions write_file = %#v", files[1])
	}
}

func decodeWriteFileActions(t *testing.T, files []renderedWriteFile) []renderedAction {
	t.Helper()
	assertWriteFiles(t, files)
	var document renderedActionsDocument
	if err := json.Unmarshal([]byte(files[1].Content), &document); err != nil {
		t.Fatalf("actions.json is not valid JSON: %v\n%s", err, files[1].Content)
	}
	return document.Actions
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
		{Name: "admin", SSHAuthorizedKeys: []string{publicKey(3), opts.BuildPublicKey}, Sudo: "ALL=(ALL) NOPASSWD:ALL", Groups: []string{"sudo"}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("users = %#v, want %#v", got, want)
	}
}

func TestRenderFirewallAction(t *testing.T) {
	tests := []struct {
		name     string
		firewall spec.Firewall
		want     []renderedAction
	}{
		{
			name:     "default allow without rules",
			firewall: spec.Firewall{Default: "allow"},
			want: []renderedAction{{
				Do:      "firewall_apply",
				Default: "allow",
				Allow:   []renderedFirewallRule{},
			}},
		},
		{
			name: "exact ordered allow rules",
			firewall: spec.Firewall{Default: "deny", Allow: []spec.FirewallRule{
				{Port: 53, Proto: "udp"},
				{Port: 8080, Proto: "tcp"},
			}},
			want: []renderedAction{{
				Do:      "firewall_apply",
				Default: "deny",
				Allow: []renderedFirewallRule{
					{Port: 53, Proto: "udp"},
					{Port: 8080, Proto: "tcp"},
				},
			}},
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
			gotUserData := decodeUserData(t, seed.UserData)
			if got := decodeWriteFileActions(t, gotUserData.WriteFiles); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("actions = %#v, want %#v", got, tt.want)
			}
			if strings.Contains(string(seed.UserData), "ufw ") {
				t.Errorf("user-data still contains ufw runcmd entries:\n%s", seed.UserData)
			}
			wantRunCmd := [][]string{{"/usr/local/sbin/vmforge-actions", "/etc/vmforge/actions.json"}}
			if !reflect.DeepEqual(gotUserData.RunCmd, wantRunCmd) {
				t.Errorf("runcmd = %#v, want %#v", gotUserData.RunCmd, wantRunCmd)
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
	want := [][]string{{"/usr/local/sbin/vmforge-actions", "/etc/vmforge/actions.json"}}

	seed, err := render.Render(input, opts)
	if err != nil {
		t.Fatalf("Render() error = %v", err)
	}
	gotUserData := decodeUserData(t, seed.UserData)
	if !reflect.DeepEqual(gotUserData.RunCmd, want) {
		t.Fatalf("runcmd = %#v, want exactly %#v", gotUserData.RunCmd, want)
	}
	assertWriteFiles(t, gotUserData.WriteFiles)
	commandSurface := strings.Join([]string{
		strings.Join(gotUserData.RunCmd[0], " "),
		gotUserData.WriteFiles[1].Content,
	}, "\n")
	for _, freeText := range []string{input.Packages[0], input.Users[0].SSHKeys[0], opts.BuildPublicKey} {
		if strings.Contains(commandSurface, freeText) {
			t.Errorf("runcmd/actions.json contains free-text spec value %q", freeText)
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

func TestRenderExtraNICs(t *testing.T) {
	input := validVMSpec()
	opts := validOptions()
	opts.ExtraNICs = []render.NIC{
		{MAC: "52:54:00:aa:00:00", Name: "eth1", Address: "10.10.0.10/24"},
		{MAC: "52:54:00:aa:00:01", Name: "eth2", Address: "10.20.0.11/24"},
	}

	seed, err := render.Render(input, opts)
	if err != nil {
		t.Fatalf("Render() error = %v", err)
	}
	var got renderedNetwork
	if err := yaml.Unmarshal(seed.NetworkConfig, &got); err != nil {
		t.Fatalf("network-config is not valid YAML: %v\n%s", err, seed.NetworkConfig)
	}
	want := renderedNetwork{
		Version: 2,
		Ethernets: map[string]renderedEthernet{
			"eth0": {DHCP4: true, Match: &renderedEthernetMatch{MACAddress: "52:54:00:12:34:56"}, SetName: "eth0"},
			"eth1": {
				Addresses: []string{"10.10.0.10/24"},
				Match:     &renderedEthernetMatch{MACAddress: "52:54:00:aa:00:00"},
				SetName:   "eth1",
			},
			"eth2": {
				Addresses: []string{"10.20.0.11/24"},
				Match:     &renderedEthernetMatch{MACAddress: "52:54:00:aa:00:01"},
				SetName:   "eth2",
			},
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("network-config = %#v, want %#v", got, want)
	}

	var raw struct {
		Ethernets map[string]map[string]any `yaml:"ethernets"`
	}
	if err := yaml.Unmarshal(seed.NetworkConfig, &raw); err != nil {
		t.Fatalf("network-config is not valid YAML: %v", err)
	}
	for _, name := range []string{"eth1", "eth2"} {
		if _, exists := raw.Ethernets[name]["dhcp4"]; exists {
			t.Errorf("extra interface %s unexpectedly sets dhcp4: %v", name, raw.Ethernets[name])
		}
	}
}

func TestRenderExtraNICValidation(t *testing.T) {
	tests := []struct {
		name      string
		nics      []render.NIC
		wantError string
	}{
		{
			name:      "name starts with digit",
			nics:      []render.NIC{{MAC: "52:54:00:aa:00:00", Name: "1eth", Address: "10.10.0.10/24"}},
			wantError: "extraNICs[0].name",
		},
		{
			name:      "name with uppercase",
			nics:      []render.NIC{{MAC: "52:54:00:aa:00:00", Name: "Eth1", Address: "10.10.0.10/24"}},
			wantError: "extraNICs[0].name",
		},
		{
			name:      "name too long",
			nics:      []render.NIC{{MAC: "52:54:00:aa:00:00", Name: "abcdefghijklmnop", Address: "10.10.0.10/24"}},
			wantError: "extraNICs[0].name",
		},
		{
			name:      "name with hyphen",
			nics:      []render.NIC{{MAC: "52:54:00:aa:00:00", Name: "eth-1", Address: "10.10.0.10/24"}},
			wantError: "extraNICs[0].name",
		},
		{
			name:      "invalid MAC",
			nics:      []render.NIC{{MAC: "not-a-mac", Name: "eth1", Address: "10.10.0.10/24"}},
			wantError: "extraNICs[0].mac",
		},
		{
			name:      "MAC with wrong length",
			nics:      []render.NIC{{MAC: "52:54:00:aa:00", Name: "eth1", Address: "10.10.0.10/24"}},
			wantError: "extraNICs[0].mac",
		},
		{
			name:      "address without prefix",
			nics:      []render.NIC{{MAC: "52:54:00:aa:00:00", Name: "eth1", Address: "10.10.0.10"}},
			wantError: "extraNICs[0].address",
		},
		{
			name:      "IPv6 address",
			nics:      []render.NIC{{MAC: "52:54:00:aa:00:00", Name: "eth1", Address: "fd00::10/64"}},
			wantError: "extraNICs[0].address",
		},
		{
			name:      "invalid address",
			nics:      []render.NIC{{MAC: "52:54:00:aa:00:00", Name: "eth1", Address: "10.10.0.999/24"}},
			wantError: "extraNICs[0].address",
		},
		{
			name:      "management interface name reused",
			nics:      []render.NIC{{MAC: "52:54:00:aa:00:00", Name: "eth0", Address: "10.10.0.10/24"}},
			wantError: "extraNICs[0].name",
		},
		{
			name: "duplicate extra interface name",
			nics: []render.NIC{
				{MAC: "52:54:00:aa:00:00", Name: "eth1", Address: "10.10.0.10/24"},
				{MAC: "52:54:00:aa:00:01", Name: "eth1", Address: "10.10.0.11/24"},
			},
			wantError: "extraNICs[1].name",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			opts := validOptions()
			opts.ExtraNICs = tt.nics
			seed, err := render.Render(validVMSpec(), opts)
			if err == nil || !strings.Contains(err.Error(), tt.wantError) {
				t.Fatalf("Render() error = %v, want error containing %q", err, tt.wantError)
			}
			if seed.UserData != nil || seed.MetaData != nil || seed.NetworkConfig != nil {
				t.Errorf("Render() returned partial seed on error: %#v", seed)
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
