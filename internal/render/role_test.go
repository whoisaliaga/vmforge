package render_test

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/whoisaliaga/vmforge/internal/render"
)

func decodeWriteFileListActions(t *testing.T, files []renderedWriteFile) []renderedAction {
	t.Helper()
	if len(files) < 2 || files[1].Path != "/etc/vmforge/actions.json" {
		t.Fatalf("write_files = %#v, want interpreter and actions.json first", files)
	}
	var document renderedActionsDocument
	if err := json.Unmarshal([]byte(files[1].Content), &document); err != nil {
		t.Fatalf("actions.json is not valid JSON: %v\n%s", err, files[1].Content)
	}
	return document.Actions
}

func TestRenderMergesRoleArtifacts(t *testing.T) {
	input := validVMSpec()
	opts := validOptions()
	roleFileContent := "[Unit]\nDescription=Demo\n"
	opts.Role = &render.RoleArtifacts{
		Packages: []string{"docker.io", "prometheus-node-exporter", "nginx"},
		Files: []render.File{{
			Path:    "/etc/systemd/system/demo.service",
			Mode:    "0644",
			Content: []byte(roleFileContent),
		}},
		Actions: []render.Action{
			render.SystemdEnable{Do: "systemd_enable", Unit: "demo.service"},
			render.FetchArchive{
				Do:              "fetch_archive",
				URL:             "https://github.com/example/demo.tar.gz",
				SHA256:          strings.Repeat("a", 64),
				Dest:            "/opt/demo",
				StripComponents: 1,
			},
		},
	}

	seed, err := render.Render(input, opts)
	if err != nil {
		t.Fatalf("Render() error = %v", err)
	}
	gotUserData := decodeUserData(t, seed.UserData)

	wantPackages := []string{"nginx", "docker.io", "prometheus-node-exporter"}
	if !reflect.DeepEqual(gotUserData.Packages, wantPackages) {
		t.Errorf("packages = %#v, want merged and deduplicated %#v", gotUserData.Packages, wantPackages)
	}

	if len(gotUserData.WriteFiles) != 3 {
		t.Fatalf("write_files = %#v, want interpreter, actions.json and one role file", gotUserData.WriteFiles)
	}
	if gotUserData.WriteFiles[0].Path != "/usr/local/sbin/vmforge-actions" || gotUserData.WriteFiles[0].Permissions != "0755" {
		t.Errorf("interpreter write_file = %#v", gotUserData.WriteFiles[0])
	}
	roleFile := gotUserData.WriteFiles[2]
	if roleFile.Path != "/etc/systemd/system/demo.service" || roleFile.Permissions != "0644" || roleFile.Content != roleFileContent {
		t.Errorf("role write_file = %#v, want path/mode/content from RoleArtifacts", roleFile)
	}

	wantActions := []renderedAction{
		{Do: "systemd_enable", Unit: "demo.service"},
		{
			Do:              "fetch_archive",
			URL:             "https://github.com/example/demo.tar.gz",
			SHA256:          strings.Repeat("a", 64),
			Dest:            "/opt/demo",
			StripComponents: 1,
		},
		{
			Do:      "firewall_apply",
			Default: "deny",
			Allow: []renderedFirewallRule{
				{Port: 22, Proto: "tcp"},
				{Port: 443, Proto: "tcp"},
			},
		},
	}
	if gotActions := decodeWriteFileListActions(t, gotUserData.WriteFiles); !reflect.DeepEqual(gotActions, wantActions) {
		t.Errorf("actions.json = %#v, want role actions before firewall_apply %#v", gotActions, wantActions)
	}

	wantRunCmd := [][]string{{"/usr/local/sbin/vmforge-actions", "/etc/vmforge/actions.json"}}
	if !reflect.DeepEqual(gotUserData.RunCmd, wantRunCmd) {
		t.Errorf("runcmd = %#v, want exactly %#v", gotUserData.RunCmd, wantRunCmd)
	}
	for _, freeText := range []string{roleFileContent, "demo.service", "/opt/demo", input.Packages[0]} {
		if strings.Contains(strings.Join(gotUserData.RunCmd[0], " "), freeText) {
			t.Errorf("runcmd contains free text %q: %#v", freeText, gotUserData.RunCmd)
		}
	}
}

func TestRenderNewRoleActionsBeforeFirewall(t *testing.T) {
	opts := validOptions()
	sha := strings.Repeat("d", 64)
	opts.Role = &render.RoleArtifacts{
		Actions: []render.Action{
			render.FetchFile{Do: "fetch_file", URL: "https://github.com/example/file.txt", SHA256: sha, Dest: "/opt/probe/file.txt", Mode: "0600"},
			render.SelfSignedCert{Do: "selfsigned_cert", CN: "probe.lab", Cert: "/etc/vmforge/probe.crt", Key: "/etc/vmforge/probe.key", Days: 30},
			render.SystemdRestart{Do: "systemd_restart", Unit: "demo.service"},
		},
	}
	seed, err := render.Render(validVMSpec(), opts)
	if err != nil {
		t.Fatalf("Render() error = %v", err)
	}
	gotActions := decodeWriteFileListActions(t, decodeUserData(t, seed.UserData).WriteFiles)
	wantActions := []renderedAction{
		{Do: "fetch_file", URL: "https://github.com/example/file.txt", SHA256: sha, Dest: "/opt/probe/file.txt", Mode: "0600"},
		{Do: "selfsigned_cert", CN: "probe.lab", Cert: "/etc/vmforge/probe.crt", Key: "/etc/vmforge/probe.key", Days: 30},
		{Do: "systemd_restart", Unit: "demo.service"},
		{Do: "firewall_apply", Default: "deny", Allow: []renderedFirewallRule{{Port: 22, Proto: "tcp"}, {Port: 443, Proto: "tcp"}}},
	}
	if !reflect.DeepEqual(gotActions, wantActions) {
		t.Errorf("actions.json = %#v, want new role actions in role order before firewall_apply %#v", gotActions, wantActions)
	}
}

func TestRenderedRoleActionsPassPythonValidation(t *testing.T) {
	python := requirePython(t)
	interpreterPath := writeEmbeddedInterpreter(t)
	opts := validOptions()
	opts.Role = &render.RoleArtifacts{
		Actions: []render.Action{
			render.SystemdEnable{Do: "systemd_enable", Unit: "node_exporter.service"},
		},
	}
	seed, err := render.Render(validVMSpec(), opts)
	if err != nil {
		t.Fatalf("Render() error = %v", err)
	}
	files := decodeUserData(t, seed.UserData).WriteFiles
	if len(files) != 2 {
		t.Fatalf("write_files = %#v, want interpreter and actions.json", files)
	}
	status, output := validateJSONWithPython(t, python, interpreterPath, files[1].Content)
	if status != 0 {
		t.Errorf("rendered role actions.json failed Python --validate-only: status=%d output=%s", status, output)
	}
}

func TestRenderRejectsInvalidRoleActions(t *testing.T) {
	opts := validOptions()
	opts.Role = &render.RoleArtifacts{
		Actions: []render.Action{
			render.SystemdEnable{Do: "systemd_enable", Unit: "-x.service"},
		},
	}
	seed, err := render.Render(validVMSpec(), opts)
	if err == nil || !strings.Contains(err.Error(), "render actions") {
		t.Fatalf("Render() error = %v, want render actions validation error", err)
	}
	if seed.UserData != nil || seed.MetaData != nil || seed.NetworkConfig != nil {
		t.Errorf("Render() returned partial seed on error: %#v", seed)
	}
}
