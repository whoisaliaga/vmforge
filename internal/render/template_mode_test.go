package render_test

import (
	"strings"
	"testing"
	"testing/fstest"

	"github.com/whoisaliaga/vmforge/internal/catalog"
	"github.com/whoisaliaga/vmforge/internal/render"
	"github.com/whoisaliaga/vmforge/internal/topology"
)

func modeRole(mode string) catalog.Role {
	role := templateContextRole()
	role.Actions = []catalog.Action{{Do: "write_template", Template: "node.tmpl", Dest: "/etc/node.conf", Mode: mode}}
	return role
}

func renderModeRole(t *testing.T, mode, source string) (render.RoleArtifacts, error) {
	t.Helper()
	resolved, err := modeRole(mode).Resolve(nil)
	if err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}
	templates := fstest.MapFS{"node.tmpl": &fstest.MapFile{Data: []byte(source)}}
	ctx := topology.TemplateContext{
		Params:  map[string]any{"label": "edge"},
		Secrets: map[string]string{"shared_token": "deadbeef"},
	}
	return render.FromRole(resolved, templates, ctx)
}

func TestFromRoleWritesTemplateWithRequestedMode(t *testing.T) {
	for _, mode := range []string{"0644", "0640", "0600"} {
		artifacts, err := renderModeRole(t, mode, "label={{ .Params.label }}\n")
		if err != nil {
			t.Fatalf("mode %s: FromRole() error = %v", mode, err)
		}
		if got := artifacts.Files[0].Mode; got != mode {
			t.Errorf("mode %s: file mode = %q", mode, got)
		}
	}
}

func TestFromRoleDefaultTemplateModeStaysWorldReadableWithoutSecrets(t *testing.T) {
	artifacts, err := renderModeRole(t, "", "label={{ .Params.label }}\n")
	if err != nil {
		t.Fatalf("FromRole() error = %v", err)
	}
	if got := artifacts.Files[0].Mode; got != "0644" {
		t.Errorf("default file mode = %q, want 0644 (existing roles unchanged)", got)
	}
}

func TestFromRoleRejectsWorldReadableTemplateThatUsesSecrets(t *testing.T) {
	uses := map[string]string{
		"direct":    `token={{ index .Secrets "shared_token" }}`,
		"field":     `token={{ .Secrets.shared_token }}`,
		"in if":     `{{ if .Params.label }}token={{ index .Secrets "shared_token" }}{{ end }}`,
		"in range":  `{{ range .Peers }}x{{ end }}{{ range $k, $v := .Secrets }}{{ $k }}={{ $v }}{{ end }}`,
		"in with":   `{{ with .Secrets }}{{ index . "shared_token" }}{{ end }}`,
		"variable":  `{{ $t := .Secrets.shared_token }}token={{ $t }}`,
		"in else":   `{{ if .Peers }}none{{ else }}{{ .Secrets.shared_token }}{{ end }}`,
		"in define": `{{ define "t" }}{{ .Secrets.shared_token }}{{ end }}{{ template "t" . }}`,
	}
	for name, source := range uses {
		for _, mode := range []string{"", "0644"} {
			_, err := renderModeRole(t, mode, source)
			if err == nil {
				t.Errorf("%s (mode %q): expected the world-readable secret template to be rejected", name, mode)
				continue
			}
			for _, want := range []string{"scrape-conf", "node.tmpl", ".Secrets", "0644"} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("%s (mode %q): error %q does not mention %q", name, mode, err, want)
				}
			}
		}
	}
}

func TestFromRoleAllowsSecretTemplateWithRestrictedMode(t *testing.T) {
	for _, mode := range []string{"0600", "0640"} {
		artifacts, err := renderModeRole(t, mode, `token={{ .Secrets.shared_token }}`)
		if err != nil {
			t.Fatalf("mode %s: FromRole() error = %v", mode, err)
		}
		if got := artifacts.Files[0].Mode; got != mode {
			t.Errorf("mode %s: file mode = %q", mode, got)
		}
		if got := string(artifacts.Files[0].Content); got != "token=deadbeef" {
			t.Errorf("mode %s: content = %q", mode, got)
		}
	}
}

func TestFromRoleDoesNotFlagTheWordSecretsInPlainText(t *testing.T) {
	_, err := renderModeRole(t, "", "# Secrets are never written here\nlabel={{ .Params.label }}\n")
	if err != nil {
		t.Fatalf("plain-text mention of Secrets must not trigger the rule: %v", err)
	}
}
