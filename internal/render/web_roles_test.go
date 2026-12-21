package render_test

import (
	"reflect"
	"strings"
	"testing"

	"github.com/whoisaliaga/vmforge/internal/catalog"
	"github.com/whoisaliaga/vmforge/internal/render"
)

func TestFromRoleDockerHost(t *testing.T) {
	cat, err := catalog.Default()
	if err != nil {
		t.Fatalf("catalog.Default() error = %v", err)
	}
	role, ok := cat.Get("docker-host")
	if !ok {
		t.Fatalf("docker-host role missing; names = %v", cat.Names())
	}
	resolved, err := role.Resolve(nil)
	if err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}
	artifacts, err := render.FromRole(resolved, render.TemplateFS())
	if err != nil {
		t.Fatalf("FromRole() error = %v", err)
	}
	if !reflect.DeepEqual(artifacts.Packages, []string{"docker.io"}) {
		t.Errorf("packages = %v, want [docker.io]", artifacts.Packages)
	}
	wantActions := []render.Action{render.SystemdEnable{Do: "systemd_enable", Unit: "docker.service"}}
	if !reflect.DeepEqual(artifacts.Actions, wantActions) {
		t.Errorf("actions = %#v, want %#v", artifacts.Actions, wantActions)
	}
	if len(artifacts.Files) != 0 {
		t.Errorf("files = %#v, want none", artifacts.Files)
	}
}

func TestFromRoleNginxTLS(t *testing.T) {
	cat, err := catalog.Default()
	if err != nil {
		t.Fatalf("catalog.Default() error = %v", err)
	}
	role, ok := cat.Get("nginx-tls")
	if !ok {
		t.Fatalf("nginx-tls role missing; names = %v", cat.Names())
	}
	for _, tc := range []struct {
		name           string
		params         map[string]any
		wantServerName string
	}{
		{name: "default", params: nil, wantServerName: "localhost"},
		{name: "override", params: map[string]any{"cn": "web.example.com"}, wantServerName: "web.example.com"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resolved, err := role.Resolve(tc.params)
			if err != nil {
				t.Fatalf("Resolve() error = %v", err)
			}
			artifacts, err := render.FromRole(resolved, render.TemplateFS())
			if err != nil {
				t.Fatalf("FromRole() error = %v", err)
			}
			if !reflect.DeepEqual(artifacts.Packages, []string{"nginx"}) {
				t.Errorf("packages = %v, want [nginx]", artifacts.Packages)
			}
			if len(artifacts.Files) != 1 {
				t.Fatalf("files = %#v, want one staged nginx config", artifacts.Files)
			}
			file := artifacts.Files[0]
			if file.Path != "/etc/vmforge/staged/nginx.conf" || file.Mode != "0644" {
				t.Errorf("staged config metadata = path %q mode %q", file.Path, file.Mode)
			}
			content := string(file.Content)
			for _, want := range []string{
				"listen 443 ssl;",
				"server_name " + tc.wantServerName + ";",
				"ssl_certificate /etc/nginx/tls/server.crt;",
				"ssl_certificate_key /etc/nginx/tls/server.key;",
				"return 200",
			} {
				if !strings.Contains(content, want) {
					t.Errorf("nginx config template missing %q:\n%s", want, content)
				}
			}
			if strings.Contains(content, "listen 80") {
				t.Errorf("nginx config template listens on port 80:\n%s", content)
			}
			var certAction *render.SelfSignedCert
			var installAction *render.InstallFile
			var actions []string
			for i := range artifacts.Actions {
				actions = append(actions, "")
				switch action := artifacts.Actions[i].(type) {
				case render.SelfSignedCert:
					copy := action
					certAction = &copy
					actions[i] = action.Do
				case render.InstallFile:
					copy := action
					installAction = &copy
					actions[i] = action.Do
				case render.SystemdRestart:
					actions[i] = action.Do
				case render.SystemdEnable:
					actions[i] = action.Do
				default:
					t.Errorf("unexpected nginx-tls action %T", action)
				}
			}
			if certAction == nil || certAction.CN != tc.wantServerName || certAction.Days != 365 ||
				certAction.Cert != "/etc/nginx/tls/server.crt" || certAction.Key != "/etc/nginx/tls/server.key" {
				t.Errorf("selfsigned_cert action = %#v, want cn %q days 365 under /etc/nginx/tls/", certAction, tc.wantServerName)
			}
			if installAction == nil || installAction.Src != "/etc/vmforge/staged/nginx.conf" ||
				installAction.Dest != "/etc/nginx/nginx.conf" || installAction.Mode != "0644" {
				t.Errorf("install_file action = %#v", installAction)
			}
			wantOrder := []string{"selfsigned_cert", "install_file", "systemd_restart", "systemd_enable"}
			if !reflect.DeepEqual(actions, wantOrder) {
				t.Errorf("action order = %v, want %v", actions, wantOrder)
			}
			document := render.ActionsDocument{Actions: artifacts.Actions}
			if err := render.ValidateActions(document); err != nil {
				t.Fatalf("ValidateActions() error = %v", err)
			}
		})
	}
}

func TestFromRoleSelfSignedCertCNParam(t *testing.T) {
	role := catalog.Role{
		Role:    "cert-role",
		Version: 1,
		Tier:    catalog.TierCurated,
		Summary: "cert role",
		Params: map[string]catalog.Param{
			"cn": {Type: "string", Pattern: `^[a-z.]+$`, Default: "localhost"},
		},
		Actions: []catalog.Action{{
			Do:      "selfsigned_cert",
			CNParam: "cn",
			Cert:    "/etc/tls/server.crt",
			Key:     "/etc/tls/server.key",
			Days:    365,
		}},
	}
	resolved, err := role.Resolve(map[string]any{"cn": "web.example.com"})
	if err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}
	artifacts, err := render.FromRole(resolved, render.TemplateFS())
	if err != nil {
		t.Fatalf("FromRole() error = %v", err)
	}
	want := render.SelfSignedCert{Do: "selfsigned_cert", CN: "web.example.com", Cert: "/etc/tls/server.crt", Key: "/etc/tls/server.key", Days: 365}
	if len(artifacts.Actions) != 1 || !reflect.DeepEqual(artifacts.Actions[0], want) {
		t.Errorf("actions = %#v, want %#v", artifacts.Actions, want)
	}

	missing := role
	missing.Actions = []catalog.Action{{Do: "selfsigned_cert", CNParam: "missing", Cert: "/etc/tls/server.crt", Key: "/etc/tls/server.key", Days: 365}}
	missingResolved, err := missing.Resolve(nil)
	if err != nil {
		t.Fatalf("Resolve(missing) error = %v", err)
	}
	if _, err := render.FromRole(missingResolved, render.TemplateFS()); err == nil || !strings.Contains(err.Error(), "missing") {
		t.Fatalf("FromRole(cn_param missing) error = %v, want unknown parameter error", err)
	}

	badPattern := role
	badPattern.Params = map[string]catalog.Param{"cn": {Type: "string", Pattern: `^.+$`, Default: "localhost"}}
	badResolved, err := badPattern.Resolve(map[string]any{"cn": "-bad host-"})
	if err != nil {
		t.Fatalf("Resolve(bad) error = %v", err)
	}
	if _, err := render.FromRole(badResolved, render.TemplateFS()); err == nil || !strings.Contains(err.Error(), "cn") {
		t.Fatalf("FromRole(cn_param invalid value) error = %v, want cn validation error", err)
	}
}

func TestInstallFileActionValidationMatchesPython(t *testing.T) {
	python := requirePython(t)
	interpreterPath := writeEmbeddedInterpreter(t)
	valid := render.ActionsDocument{Actions: []render.Action{
		render.InstallFile{Do: "install_file", Src: "/etc/vmforge/staged/nginx.conf", Dest: "/etc/nginx/nginx.conf", Mode: "0644"},
		render.InstallFile{Do: "install_file", Src: "/etc/vmforge/staged/token", Dest: "/etc/app/token", Mode: "0600"},
	}}
	if err := render.ValidateActions(valid); err != nil {
		t.Fatalf("ValidateActions(valid install_file) error = %v", err)
	}
	if status, output := validateJSONWithPython(t, python, interpreterPath, marshalDocument(t, valid)); status != 0 {
		t.Errorf("Python --validate-only rejected valid install_file: status=%d output=%s", status, output)
	}

	invalid := []struct {
		name      string
		action    render.InstallFile
		fragments []string
	}{
		{name: "wrong do", action: render.InstallFile{Do: "install_file_v2", Src: "/staged", Dest: "/dest", Mode: "0644"}, fragments: []string{"do"}},
		{name: "relative src", action: render.InstallFile{Do: "install_file", Src: "staged/x", Dest: "/dest", Mode: "0644"}, fragments: []string{"src"}},
		{name: "src traversal", action: render.InstallFile{Do: "install_file", Src: "/etc/../x", Dest: "/dest", Mode: "0644"}, fragments: []string{"src", ".."}},
		{name: "relative dest", action: render.InstallFile{Do: "install_file", Src: "/staged", Dest: "dest/x", Mode: "0644"}, fragments: []string{"dest"}},
		{name: "dest traversal", action: render.InstallFile{Do: "install_file", Src: "/staged", Dest: "/etc/../dest", Mode: "0644"}, fragments: []string{"dest", ".."}},
		{name: "bad mode", action: render.InstallFile{Do: "install_file", Src: "/staged", Dest: "/dest", Mode: "0777"}, fragments: []string{"mode"}},
		{name: "missing mode", action: render.InstallFile{Do: "install_file", Src: "/staged", Dest: "/dest"}, fragments: []string{"mode"}},
		{name: "src newline", action: render.InstallFile{Do: "install_file", Src: "/staged\n", Dest: "/dest", Mode: "0644"}, fragments: []string{"src"}},
		{name: "dest newline", action: render.InstallFile{Do: "install_file", Src: "/staged", Dest: "/dest\n", Mode: "0644"}, fragments: []string{"dest"}},
	}
	for _, tt := range invalid {
		t.Run(tt.name, func(t *testing.T) {
			document := render.ActionsDocument{Actions: []render.Action{tt.action}}
			err := render.ValidateActions(document)
			if err == nil {
				t.Fatal("ValidateActions() = nil, want error")
			}
			for _, fragment := range tt.fragments {
				if !strings.Contains(err.Error(), fragment) {
					t.Errorf("ValidateActions() error = %q, want fragment %q", err, fragment)
				}
			}
			status, output := validateJSONWithPython(t, python, interpreterPath, marshalDocument(t, document))
			if status != 1 {
				t.Errorf("Python --validate-only status = %d, want 1; output=%s", status, output)
			}
		})
	}
}
