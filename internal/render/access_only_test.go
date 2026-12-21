package render_test

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/whoisaliaga/vmforge/internal/render"
	"gopkg.in/yaml.v3"
)

func TestRenderAccessOnlyKeepsAccessAndEmptiesPackagesAndActions(t *testing.T) {
	input := validVMSpec()
	opts := validOptions()
	opts.AccessOnly = true
	opts.ExtraNICs = []render.NIC{{
		MAC:     "52:54:00:aa:00:00",
		Name:    "net0",
		Address: "10.10.0.10/24",
	}}
	opts.Role = &render.RoleArtifacts{
		Packages: []string{"prometheus-node-exporter"},
		Files: []render.File{{
			Path:    "/etc/systemd/system/demo.service",
			Mode:    "0644",
			Content: []byte("[Unit]\nDescription=Demo\n"),
		}},
		Actions: []render.Action{
			render.SystemdEnable{Do: "systemd_enable", Unit: "demo.service"},
		},
	}

	seed, err := render.Render(input, opts)
	if err != nil {
		t.Fatalf("Render() error = %v", err)
	}
	gotUserData := decodeUserData(t, seed.UserData)

	if gotUserData.Hostname != input.Name {
		t.Errorf("hostname = %q, want %q", gotUserData.Hostname, input.Name)
	}
	if len(gotUserData.Packages) != 0 {
		t.Errorf("packages = %#v, want empty in AccessOnly mode", gotUserData.Packages)
	}
	if len(gotUserData.WriteFiles) != 2 {
		t.Fatalf("write_files = %#v, want only interpreter and actions.json", gotUserData.WriteFiles)
	}
	if gotUserData.WriteFiles[0].Path != render.ActionsInterpreterPath || gotUserData.WriteFiles[0].Permissions != "0755" {
		t.Errorf("interpreter write_file = %#v", gotUserData.WriteFiles[0])
	}
	if gotUserData.WriteFiles[1].Path != render.ActionsDocumentPath || gotUserData.WriteFiles[1].Permissions != "0644" {
		t.Errorf("actions write_file = %#v", gotUserData.WriteFiles[1])
	}
	var document renderedActionsDocument
	if err := json.Unmarshal([]byte(gotUserData.WriteFiles[1].Content), &document); err != nil {
		t.Fatalf("actions.json is not valid JSON: %v\n%s", err, gotUserData.WriteFiles[1].Content)
	}
	if len(document.Actions) != 0 {
		t.Errorf("actions.json actions = %#v, want empty list", document.Actions)
	}
	if !strings.Contains(gotUserData.WriteFiles[1].Content, `"actions": []`) {
		t.Errorf("actions.json does not encode an empty list: %s", gotUserData.WriteFiles[1].Content)
	}

	wantRunCmd := [][]string{{render.ActionsInterpreterPath, render.ActionsDocumentPath}}
	if !reflect.DeepEqual(gotUserData.RunCmd, wantRunCmd) {
		t.Errorf("runcmd = %#v, want %#v", gotUserData.RunCmd, wantRunCmd)
	}

	wantUsers := []renderedUser{{
		Name:              "deploy",
		SSHAuthorizedKeys: []string{publicKey(1), opts.BuildPublicKey},
		Sudo:              false,
	}}
	if !reflect.DeepEqual(gotUserData.Users, wantUsers) {
		t.Errorf("users = %#v, want %#v", gotUserData.Users, wantUsers)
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
			"net0": {Addresses: []string{"10.10.0.10/24"}, Match: &renderedEthernetMatch{MACAddress: "52:54:00:aa:00:00"}, SetName: "net0"},
		},
	}
	if !reflect.DeepEqual(gotNetwork, wantNetwork) {
		t.Errorf("network-config = %#v, want %#v", gotNetwork, wantNetwork)
	}
}

func TestRenderAccessOnlyDoesNotChangeDefaultOutput(t *testing.T) {
	input := validVMSpec()
	opts := validOptions()
	opts.ExtraNICs = []render.NIC{{MAC: "52:54:00:aa:00:00", Name: "net0", Address: "10.10.0.10/24"}}
	opts.Role = &render.RoleArtifacts{
		Packages: []string{"prometheus-node-exporter"},
		Actions: []render.Action{
			render.SystemdEnable{Do: "systemd_enable", Unit: "node_exporter.service"},
		},
	}
	seed, err := render.Render(input, opts)
	if err != nil {
		t.Fatalf("Render() error = %v", err)
	}
	got := decodeUserData(t, seed.UserData)
	if len(got.Packages) == 0 {
		t.Fatal("default Render() packages = empty, want role/spec packages")
	}
	if len(decodeWriteFileListActions(t, got.WriteFiles)) != 2 {
		t.Fatalf("default Render() actions = %#v, want role action and firewall_apply", decodeWriteFileListActions(t, got.WriteFiles))
	}
}
