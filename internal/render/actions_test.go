package render_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/whoisaliaga/vmforge/internal/catalog"
	"github.com/whoisaliaga/vmforge/internal/render"
)

func requirePython(t *testing.T) string {
	t.Helper()
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 is not available")
	}
	return python
}

func writeEmbeddedInterpreter(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "vmforge-actions.py")
	if err := os.WriteFile(path, render.InterpreterScript(), 0o755); err != nil {
		t.Fatalf("write interpreter: %v", err)
	}
	return path
}

func runInterpreter(t *testing.T, python, interpreterPath string, args ...string) (int, string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, python, append([]string{interpreterPath}, args...)...)
	output, err := command.CombinedOutput()
	if err == nil {
		return 0, string(output)
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode(), string(output)
	}
	t.Fatalf("run interpreter: %v: %s", err, output)
	return 0, ""
}

func validateJSONWithPython(t *testing.T, python, interpreterPath, document string) (int, string) {
	t.Helper()
	docPath := filepath.Join(t.TempDir(), "actions.json")
	if err := os.WriteFile(docPath, []byte(document), 0o600); err != nil {
		t.Fatalf("write actions document: %v", err)
	}
	return runInterpreter(t, python, interpreterPath, "--validate-only", docPath)
}

func marshalDocument(t *testing.T, document render.ActionsDocument) string {
	t.Helper()
	encoded, err := json.MarshalIndent(document, "", "  ")
	if err != nil {
		t.Fatalf("marshal actions document: %v", err)
	}
	return string(encoded)
}

func TestInterpreterValidateOnly(t *testing.T) {
	python := requirePython(t)
	interpreterPath := writeEmbeddedInterpreter(t)

	tests := []struct {
		name       string
		document   string
		wantStatus int
	}{
		{name: "empty actions", document: `{"actions":[]}`, wantStatus: 0},
		{
			name:       "valid firewall",
			document:   `{"actions":[{"do":"firewall_apply","default":"deny","allow":[{"port":22,"proto":"tcp"}]}]}`,
			wantStatus: 0,
		},
		{
			name:       "valid fetch",
			document:   `{"actions":[{"do":"fetch_archive","url":"https://github.com/a/b.tgz","sha256":"` + strings.Repeat("a", 64) + `","dest":"/opt/x","strip_components":1}]}`,
			wantStatus: 0,
		},
		{
			name:       "valid fetch_file",
			document:   `{"actions":[{"do":"fetch_file","url":"https://github.com/a/b.txt","sha256":"` + strings.Repeat("a", 64) + `","dest":"/opt/x/b.txt","mode":"0644"}]}`,
			wantStatus: 0,
		},
		{
			name:       "valid selfsigned_cert",
			document:   `{"actions":[{"do":"selfsigned_cert","cn":"probe.lab","cert":"/etc/vmforge/probe.crt","key":"/etc/vmforge/probe.key","days":30}]}`,
			wantStatus: 0,
		},
		{
			name:       "valid systemd_restart",
			document:   `{"actions":[{"do":"systemd_restart","unit":"node_exporter.service"}]}`,
			wantStatus: 0,
		},
		{name: "bad fetch_file mode", document: `{"actions":[{"do":"fetch_file","url":"https://github.com/a/b.txt","sha256":"` + strings.Repeat("a", 64) + `","dest":"/opt/x/b.txt","mode":"0777"}]}`, wantStatus: 1},
		{name: "bad selfsigned cn", document: `{"actions":[{"do":"selfsigned_cert","cn":"-probe.lab","cert":"/etc/vmforge/probe.crt","key":"/etc/vmforge/probe.key","days":30}]}`, wantStatus: 1},
		{name: "bad selfsigned days", document: `{"actions":[{"do":"selfsigned_cert","cn":"probe.lab","cert":"/etc/vmforge/probe.crt","key":"/etc/vmforge/probe.key","days":3651}]}`, wantStatus: 1},
		{name: "bad systemd_restart unit", document: `{"actions":[{"do":"systemd_restart","unit":"-x.service"}]}`, wantStatus: 1},
		{name: "fetch_file extra field", document: `{"actions":[{"do":"fetch_file","url":"https://github.com/a/b.txt","sha256":"` + strings.Repeat("a", 64) + `","dest":"/opt/x/b.txt","mode":"0644","strip_components":1}]}`, wantStatus: 1},
		{name: "selfsigned extra field", document: `{"actions":[{"do":"selfsigned_cert","cn":"probe.lab","cert":"/etc/vmforge/probe.crt","key":"/etc/vmforge/probe.key","days":30,"source":"x"}]}`, wantStatus: 1},
		{name: "systemd_restart extra field", document: `{"actions":[{"do":"systemd_restart","unit":"node_exporter.service","dest":"/opt/x"}]}`, wantStatus: 1},
		{name: "unknown action", document: `{"actions":[{"do":"shell","cmd":"id"}]}`, wantStatus: 1},
		{name: "unknown field", document: `{"actions":[{"do":"systemd_enable","unit":"x.service","extra":1}]}`, wantStatus: 1},
		{name: "bad unit", document: `{"actions":[{"do":"systemd_enable","unit":"Bad.service"}]}`, wantStatus: 1},
		{name: "bad sha", document: `{"actions":[{"do":"fetch_archive","url":"https://github.com/a/b.tgz","sha256":"abc","dest":"/opt/x"}]}`, wantStatus: 1},
		{name: "bad dest", document: `{"actions":[{"do":"fetch_archive","url":"https://github.com/a/b.tgz","sha256":"` + strings.Repeat("a", 64) + `","dest":"/opt/../etc"}]}`, wantStatus: 1},
		{name: "insecure url", document: `{"actions":[{"do":"fetch_archive","url":"http://github.com/a/b.tgz","sha256":"` + strings.Repeat("a", 64) + `","dest":"/opt/x"}]}`, wantStatus: 1},
		{name: "unknown host", document: `{"actions":[{"do":"fetch_archive","url":"https://example.com/a/b.tgz","sha256":"` + strings.Repeat("a", 64) + `","dest":"/opt/x"}]}`, wantStatus: 1},
		{name: "bad firewall port", document: `{"actions":[{"do":"firewall_apply","default":"deny","allow":[{"port":0,"proto":"tcp"}]}]}`, wantStatus: 1},
		{name: "unknown top-level field", document: `{"actions":[],"version":1}`, wantStatus: 1},
		{name: "malformed json", document: `{"actions":[`, wantStatus: 1},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			status, output := validateJSONWithPython(t, python, interpreterPath, tt.document)
			if status != tt.wantStatus {
				t.Errorf("--validate-only exit status = %d, want %d; output:\n%s", status, tt.wantStatus, output)
			}
		})
	}
}

func TestPythonInterpreterSelfTest(t *testing.T) {
	python := requirePython(t)
	interpreterPath := writeEmbeddedInterpreter(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, python, filepath.Join("testdata", "actions_selftest.py"), interpreterPath)
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("python self-test failed: %v\n%s", err, output)
	}
}

func TestGoActionsValidationAndPythonCrossCheck(t *testing.T) {
	python := requirePython(t)
	interpreterPath := writeEmbeddedInterpreter(t)
	sha := strings.Repeat("a", 64)

	validDocuments := []render.ActionsDocument{
		{Actions: nil},
		{Actions: []render.Action{
			render.FirewallApply{
				Do:      "firewall_apply",
				Default: "deny",
				Allow:   []render.FirewallRule{{Port: 22, Proto: "tcp"}, {Port: 80, Proto: "tcp"}},
			},
		}},
		{Actions: []render.Action{
			render.FetchArchive{Do: "fetch_archive", URL: "https://github.com/a/b.tgz", SHA256: sha, Dest: "/opt/node_exporter", StripComponents: 1},
			render.SystemdEnable{Do: "systemd_enable", Unit: "node_exporter.service"},
		}},
		{Actions: []render.Action{
			render.FirewallApply{Do: "firewall_apply", Default: "allow", Allow: nil},
		}},
		{Actions: []render.Action{
			render.FetchFile{Do: "fetch_file", URL: "https://github.com/a/b.txt", SHA256: sha, Dest: "/opt/probe/b.txt", Mode: "0640"},
			render.SelfSignedCert{Do: "selfsigned_cert", CN: "probe.lab", Cert: "/etc/vmforge/probe.crt", Key: "/etc/vmforge/probe.key", Days: 30},
			render.SystemdRestart{Do: "systemd_restart", Unit: "node_exporter.service"},
		}},
	}
	for i, document := range validDocuments {
		if err := render.ValidateActions(document); err != nil {
			t.Fatalf("valid document %d failed Go validation: %v", i, err)
		}
		status, output := validateJSONWithPython(t, python, interpreterPath, marshalDocument(t, document))
		if status != 0 {
			t.Errorf("valid document %d failed Python --validate-only: status=%d output=%s", i, status, output)
		}
	}

	invalidDocuments := []struct {
		name      string
		document  render.ActionsDocument
		fragments []string
	}{
		{
			name: "http url",
			document: render.ActionsDocument{Actions: []render.Action{
				render.FetchArchive{Do: "fetch_archive", URL: "http://github.com/a/b.tgz", SHA256: sha, Dest: "/opt/x"},
			}},
			fragments: []string{"must use https"},
		},
		{
			name: "disallowed host",
			document: render.ActionsDocument{Actions: []render.Action{
				render.FetchArchive{Do: "fetch_archive", URL: "https://example.com/a/b.tgz", SHA256: sha, Dest: "/opt/x"},
			}},
			fragments: []string{"host", "not allowed"},
		},
		{
			name: "bad sha",
			document: render.ActionsDocument{Actions: []render.Action{
				render.FetchArchive{Do: "fetch_archive", URL: "https://github.com/a/b.tgz", SHA256: "ABC", Dest: "/opt/x"},
			}},
			fragments: []string{"sha256"},
		},
		{
			name: "bad dest traversal",
			document: render.ActionsDocument{Actions: []render.Action{
				render.FetchArchive{Do: "fetch_archive", URL: "https://github.com/a/b.tgz", SHA256: sha, Dest: "/opt/../etc"},
			}},
			fragments: []string{"dest", ".."},
		},
		{
			name: "strip out of range",
			document: render.ActionsDocument{Actions: []render.Action{
				render.FetchArchive{Do: "fetch_archive", URL: "https://github.com/a/b.tgz", SHA256: sha, Dest: "/opt/x", StripComponents: 4},
			}},
			fragments: []string{"strip_components"},
		},
		{
			name: "bad unit",
			document: render.ActionsDocument{Actions: []render.Action{
				render.SystemdEnable{Do: "systemd_enable", Unit: "Bad.service"},
			}},
			fragments: []string{"unit"},
		},
		{
			name: "bad firewall default",
			document: render.ActionsDocument{Actions: []render.Action{
				render.FirewallApply{Do: "firewall_apply", Default: "drop", Allow: []render.FirewallRule{}},
			}},
			fragments: []string{"default"},
		},
		{
			name: "bad firewall port",
			document: render.ActionsDocument{Actions: []render.Action{
				render.FirewallApply{Do: "firewall_apply", Default: "deny", Allow: []render.FirewallRule{{Port: 0, Proto: "tcp"}}},
			}},
			fragments: []string{"port"},
		},
		{
			name: "bad firewall proto",
			document: render.ActionsDocument{Actions: []render.Action{
				render.FirewallApply{Do: "firewall_apply", Default: "deny", Allow: []render.FirewallRule{{Port: 22, Proto: "icmp"}}},
			}},
			fragments: []string{"proto"},
		},
		{
			name: "wrong do tag",
			document: render.ActionsDocument{Actions: []render.Action{
				render.SystemdEnable{Do: "fetch_archive", Unit: "node_exporter.service"},
			}},
			fragments: []string{"do"},
		},
		{
			name: "fetch_file bad mode",
			document: render.ActionsDocument{Actions: []render.Action{
				render.FetchFile{Do: "fetch_file", URL: "https://github.com/a/b.txt", SHA256: sha, Dest: "/opt/probe/b.txt", Mode: "0777"},
			}},
			fragments: []string{"mode"},
		},
		{
			name: "fetch_file http url",
			document: render.ActionsDocument{Actions: []render.Action{
				render.FetchFile{Do: "fetch_file", URL: "http://github.com/a/b.txt", SHA256: sha, Dest: "/opt/probe/b.txt", Mode: "0644"},
			}},
			fragments: []string{"https"},
		},
		{
			name: "fetch_file disallowed host",
			document: render.ActionsDocument{Actions: []render.Action{
				render.FetchFile{Do: "fetch_file", URL: "https://example.com/a/b.txt", SHA256: sha, Dest: "/opt/probe/b.txt", Mode: "0644"},
			}},
			fragments: []string{"host", "not allowed"},
		},
		{
			name: "fetch_file bad sha",
			document: render.ActionsDocument{Actions: []render.Action{
				render.FetchFile{Do: "fetch_file", URL: "https://github.com/a/b.txt", SHA256: "ABC", Dest: "/opt/probe/b.txt", Mode: "0644"},
			}},
			fragments: []string{"sha256"},
		},
		{
			name: "fetch_file url with space",
			document: render.ActionsDocument{Actions: []render.Action{
				render.FetchFile{Do: "fetch_file", URL: "https://github.com/a b", SHA256: sha, Dest: "/opt/probe/b.txt", Mode: "0644"},
			}},
			fragments: []string{"url"},
		},
		{
			name: "fetch_file bad dest traversal",
			document: render.ActionsDocument{Actions: []render.Action{
				render.FetchFile{Do: "fetch_file", URL: "https://github.com/a/b.txt", SHA256: sha, Dest: "/opt/../etc", Mode: "0644"},
			}},
			fragments: []string{"dest", ".."},
		},
		{
			name: "selfsigned bad cn",
			document: render.ActionsDocument{Actions: []render.Action{
				render.SelfSignedCert{Do: "selfsigned_cert", CN: "-probe.lab", Cert: "/etc/vmforge/probe.crt", Key: "/etc/vmforge/probe.key", Days: 30},
			}},
			fragments: []string{"cn"},
		},
		{
			name: "selfsigned days low",
			document: render.ActionsDocument{Actions: []render.Action{
				render.SelfSignedCert{Do: "selfsigned_cert", CN: "probe.lab", Cert: "/etc/vmforge/probe.crt", Key: "/etc/vmforge/probe.key", Days: 0},
			}},
			fragments: []string{"days"},
		},
		{
			name: "selfsigned days high",
			document: render.ActionsDocument{Actions: []render.Action{
				render.SelfSignedCert{Do: "selfsigned_cert", CN: "probe.lab", Cert: "/etc/vmforge/probe.crt", Key: "/etc/vmforge/probe.key", Days: 3651},
			}},
			fragments: []string{"days"},
		},
		{
			name: "selfsigned relative cert",
			document: render.ActionsDocument{Actions: []render.Action{
				render.SelfSignedCert{Do: "selfsigned_cert", CN: "probe.lab", Cert: "etc/vmforge/probe.crt", Key: "/etc/vmforge/probe.key", Days: 30},
			}},
			fragments: []string{"cert"},
		},
		{
			name: "selfsigned key traversal",
			document: render.ActionsDocument{Actions: []render.Action{
				render.SelfSignedCert{Do: "selfsigned_cert", CN: "probe.lab", Cert: "/etc/vmforge/probe.crt", Key: "/etc/../probe.key", Days: 30},
			}},
			fragments: []string{"key", ".."},
		},
		{
			name: "systemd_restart bad unit",
			document: render.ActionsDocument{Actions: []render.Action{
				render.SystemdRestart{Do: "systemd_restart", Unit: "-x.service"},
			}},
			fragments: []string{"unit"},
		},
		{
			name: "fetch_file wrong do tag",
			document: render.ActionsDocument{Actions: []render.Action{
				render.FetchFile{Do: "fetch_archive", URL: "https://github.com/a/b.txt", SHA256: sha, Dest: "/opt/probe/b.txt", Mode: "0644"},
			}},
			fragments: []string{"do"},
		},
		{
			name: "selfsigned wrong do tag",
			document: render.ActionsDocument{Actions: []render.Action{
				render.SelfSignedCert{Do: "selfsigned_cert_v2", CN: "probe.lab", Cert: "/etc/vmforge/probe.crt", Key: "/etc/vmforge/probe.key", Days: 30},
			}},
			fragments: []string{"do"},
		},
		{
			name: "systemd_restart wrong do tag",
			document: render.ActionsDocument{Actions: []render.Action{
				render.SystemdRestart{Do: "fetch_archive", Unit: "node_exporter.service"},
			}},
			fragments: []string{"do"},
		},
		{
			name: "selfsigned cn trailing newline",
			document: render.ActionsDocument{Actions: []render.Action{
				render.SelfSignedCert{Do: "selfsigned_cert", CN: "probe.lab\n", Cert: "/etc/vmforge/probe.crt", Key: "/etc/vmforge/probe.key", Days: 30},
			}},
			fragments: []string{"cn"},
		},
		{
			name: "fetch_file dest trailing newline",
			document: render.ActionsDocument{Actions: []render.Action{
				render.FetchFile{Do: "fetch_file", URL: "https://github.com/a/b.txt", SHA256: sha, Dest: "/opt/probe/b.txt\n", Mode: "0644"},
			}},
			fragments: []string{"dest"},
		},
		{
			name: "systemd_restart unit trailing newline",
			document: render.ActionsDocument{Actions: []render.Action{
				render.SystemdRestart{Do: "systemd_restart", Unit: "node_exporter.service\n"},
			}},
			fragments: []string{"unit"},
		},
	}
	for _, tt := range invalidDocuments {
		t.Run(tt.name, func(t *testing.T) {
			err := render.ValidateActions(tt.document)
			if err == nil {
				t.Fatal("ValidateActions() = nil, want error")
			}
			for _, fragment := range tt.fragments {
				if !strings.Contains(err.Error(), fragment) {
					t.Errorf("ValidateActions() error = %q, want fragment %q", err, fragment)
				}
			}
			status, output := validateJSONWithPython(t, python, interpreterPath, marshalDocument(t, tt.document))
			if status != 1 {
				t.Errorf("Python --validate-only status = %d, want 1; output:\n%s", status, output)
			}
		})
	}
}

func TestRenderedActionsPassPythonValidation(t *testing.T) {
	python := requirePython(t)
	interpreterPath := writeEmbeddedInterpreter(t)
	seed, err := render.Render(validVMSpec(), validOptions())
	if err != nil {
		t.Fatalf("Render() error = %v", err)
	}
	files := decodeUserData(t, seed.UserData).WriteFiles
	if len(files) != 2 {
		t.Fatalf("write_files = %#v", files)
	}
	status, output := validateJSONWithPython(t, python, interpreterPath, files[1].Content)
	if status != 0 {
		t.Errorf("rendered actions.json failed Python --validate-only: status=%d output=%s", status, output)
	}
}

func TestFromRoleNodeExporter(t *testing.T) {
	cat, err := catalog.Default()
	if err != nil {
		t.Fatalf("catalog.Default() error = %v", err)
	}
	role, ok := cat.Get("node-exporter")
	if !ok {
		t.Fatalf("node-exporter role missing; names = %v", cat.Names())
	}
	resolved, err := role.Resolve(nil)
	if err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}
	artifacts, err := render.FromRole(resolved, render.TemplateFS())
	if err != nil {
		t.Fatalf("FromRole() error = %v", err)
	}
	if len(artifacts.Packages) != 0 {
		t.Errorf("packages = %#v, want none", artifacts.Packages)
	}
	wantActions := []render.Action{
		render.FetchArchive{
			Do:              "fetch_archive",
			URL:             "https://github.com/prometheus/node_exporter/releases/download/v1.8.2/node_exporter-1.8.2.linux-amd64.tar.gz",
			SHA256:          "6809dd0b3ec45fd6e992c19071d6b5253aed3ead7bf0686885a51d85c6643c66",
			Dest:            "/opt/node_exporter",
			StripComponents: 1,
		},
		render.SystemdEnable{Do: "systemd_enable", Unit: "node_exporter.service"},
	}
	if !reflect.DeepEqual(artifacts.Actions, wantActions) {
		t.Errorf("actions = %#v, want %#v", artifacts.Actions, wantActions)
	}
	if len(artifacts.Files) != 1 {
		t.Fatalf("files = %#v, want one systemd unit", artifacts.Files)
	}
	file := artifacts.Files[0]
	if file.Path != "/etc/systemd/system/node_exporter.service" || file.Mode != "0644" {
		t.Errorf("file metadata = path %q mode %q", file.Path, file.Mode)
	}
	for _, want := range []string{
		"DynamicUser=yes",
		"ExecStart=/opt/node_exporter/node_exporter",
		"Restart=on-failure",
		"WantedBy=multi-user.target",
	} {
		if !strings.Contains(string(file.Content), want) {
			t.Errorf("template output missing %q:\n%s", want, file.Content)
		}
	}

	document := render.ActionsDocument{Actions: artifacts.Actions}
	if err := render.ValidateActions(document); err != nil {
		t.Fatalf("ValidateActions() error = %v", err)
	}
	python := requirePython(t)
	interpreterPath := writeEmbeddedInterpreter(t)
	status, output := validateJSONWithPython(t, python, interpreterPath, marshalDocument(t, document))
	if status != 0 {
		t.Errorf("node-exporter actions failed Python --validate-only: status=%d output=%s", status, output)
	}
}

func TestFromRoleParamsNeverReachActions(t *testing.T) {
	role := catalog.Role{
		Role:    "demo",
		Version: 1,
		Tier:    catalog.TierCurated,
		Summary: "demo role",
		Params: map[string]catalog.Param{
			"label": {Type: "string", Pattern: `^.+$`},
		},
		Sources: []catalog.Source{{
			ID:     "archive",
			Kind:   "archive",
			URL:    "https://github.com/example/archive.tar.gz",
			SHA256: strings.Repeat("b", 64),
		}},
		Actions: []catalog.Action{
			{Do: "fetch_archive", Source: "archive", Dest: "/opt/demo", StripComponents: 0},
			{Do: "write_template", Template: "demo.tmpl", Dest: "/etc/demo.conf"},
			{Do: "systemd_enable", Unit: "demo.service"},
		},
	}
	hostile := `"; touch /tmp/pwn; echo $(id) ` + "`id`"
	resolved, err := role.Resolve(map[string]any{"label": hostile})
	if err != nil {
		t.Fatalf("Resolve() with data-only string error = %v", err)
	}
	templates := fstest.MapFS{
		"demo.tmpl": &fstest.MapFile{Data: []byte("label={{ .label }}\n")},
	}
	artifacts, err := render.FromRole(resolved, templates)
	if err != nil {
		t.Fatalf("FromRole() error = %v", err)
	}
	if len(artifacts.Files) != 1 || string(artifacts.Files[0].Content) != "label="+hostile+"\n" {
		t.Errorf("template file = %#v, want the parameter rendered only as data", artifacts.Files)
	}
	encodedActions := marshalDocument(t, render.ActionsDocument{Actions: artifacts.Actions})
	if strings.Contains(encodedActions, hostile) || strings.Contains(encodedActions, "touch /tmp/pwn") {
		t.Errorf("free-text parameter leaked into actions.json: %s", encodedActions)
	}
	for _, action := range artifacts.Actions {
		encodedAction, err := json.Marshal(action)
		if err != nil {
			t.Fatalf("marshal action: %v", err)
		}
		if strings.Contains(string(encodedAction), hostile) || strings.Contains(string(encodedAction), "touch /tmp/pwn") {
			t.Errorf("free-text parameter leaked into action %T: %s", action, encodedAction)
		}
	}

	restrictive := role
	restrictive.Params = map[string]catalog.Param{
		"label": {Type: "string", Pattern: `^[a-z]+$`},
	}
	if _, err := restrictive.Resolve(map[string]any{"label": hostile}); err == nil {
		t.Error("Resolve() accepted shell metacharacters for a restrictive string parameter")
	}

	templatesMissing := fstest.MapFS{
		"demo.tmpl": &fstest.MapFile{Data: []byte("label={{ .missing }}\n")},
	}
	if _, err := render.FromRole(resolved, templatesMissing); err == nil {
		t.Error("FromRole() succeeded with missing template key despite missingkey=error")
	}

	unsupported := role
	unsupported.Actions = []catalog.Action{{Do: "user_create", Name: "deploy"}}
	unsupportedResolved, err := unsupported.Resolve(map[string]any{"label": hostile})
	if err != nil {
		t.Fatalf("Resolve() for unsupported action role error = %v", err)
	}
	if _, err := render.FromRole(unsupportedResolved, templates); err == nil {
		t.Error("FromRole() accepted an unsupported role action")
	}
}

func TestUnitRegexRejectsLeadingPunctuation(t *testing.T) {
	python := requirePython(t)
	interpreterPath := writeEmbeddedInterpreter(t)
	for _, unit := range []string{"-x.service", "--now.service", ".hidden.service", "_private.service", "@template.service"} {
		document := render.ActionsDocument{Actions: []render.Action{
			render.SystemdEnable{Do: "systemd_enable", Unit: unit},
		}}
		if err := render.ValidateActions(document); err == nil {
			t.Errorf("Go accepted systemd unit %q with a non-alphanumeric first character", unit)
		}
		status, output := validateJSONWithPython(t, python, interpreterPath, marshalDocument(t, document))
		if status != 1 {
			t.Errorf("Python accepted systemd unit %q: status=%d output=%s", unit, status, output)
		}
	}
}

func TestActionURLValidationMatchesPython(t *testing.T) {
	python := requirePython(t)
	interpreterPath := writeEmbeddedInterpreter(t)
	sha := strings.Repeat("a", 64)
	invalid := []string{
		"http://github.com/a/b.tgz",
		"https://evil.example/a/b.tgz",
		"https://github.com@evil.example/a/b.tgz",
	}
	for _, raw := range invalid {
		if _, err := url.Parse(raw); err != nil {
			t.Fatalf("test URL %q does not parse: %v", raw, err)
		}
		document := render.ActionsDocument{Actions: []render.Action{
			render.FetchArchive{Do: "fetch_archive", URL: raw, SHA256: sha, Dest: "/opt/x"},
		}}
		if err := render.ValidateActions(document); err == nil {
			t.Errorf("Go accepted invalid URL %q", raw)
		}
		status, output := validateJSONWithPython(t, python, interpreterPath, marshalDocument(t, document))
		if status != 1 {
			t.Errorf("Python accepted invalid URL %q: status=%d output=%s", raw, status, output)
		}
	}
}

func TestFromRoleNewActions(t *testing.T) {
	role := catalog.Role{
		Role:    "probe",
		Version: 1,
		Tier:    catalog.TierCurated,
		Summary: "probe role",
		Sources: []catalog.Source{
			{ID: "checksums", Kind: "file", URL: "https://github.com/prometheus/node_exporter/releases/download/v1.8.2/sha256sums.txt", SHA256: strings.Repeat("b", 64)},
			{ID: "archive", Kind: "archive", URL: "https://github.com/example/archive.tar.gz", SHA256: strings.Repeat("c", 64)},
		},
		Actions: []catalog.Action{
			{Do: "fetch_file", Source: "checksums", Dest: "/opt/probe/sha256sums.txt", Mode: "0644"},
			{Do: "selfsigned_cert", CN: "probe.lab", Cert: "/etc/vmforge/probe.crt", Key: "/etc/vmforge/probe.key", Days: 30},
			{Do: "fetch_archive", Source: "archive", Dest: "/opt/demo", StripComponents: 1},
			{Do: "systemd_restart", Unit: "demo.service"},
			{Do: "systemd_enable", Unit: "demo.service"},
		},
	}
	resolved, err := role.Resolve(nil)
	if err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}
	artifacts, err := render.FromRole(resolved, render.TemplateFS())
	if err != nil {
		t.Fatalf("FromRole() error = %v", err)
	}
	wantActions := []render.Action{
		render.FetchFile{Do: "fetch_file", URL: "https://github.com/prometheus/node_exporter/releases/download/v1.8.2/sha256sums.txt", SHA256: strings.Repeat("b", 64), Dest: "/opt/probe/sha256sums.txt", Mode: "0644"},
		render.SelfSignedCert{Do: "selfsigned_cert", CN: "probe.lab", Cert: "/etc/vmforge/probe.crt", Key: "/etc/vmforge/probe.key", Days: 30},
		render.FetchArchive{Do: "fetch_archive", URL: "https://github.com/example/archive.tar.gz", SHA256: strings.Repeat("c", 64), Dest: "/opt/demo", StripComponents: 1},
		render.SystemdRestart{Do: "systemd_restart", Unit: "demo.service"},
		render.SystemdEnable{Do: "systemd_enable", Unit: "demo.service"},
	}
	if !reflect.DeepEqual(artifacts.Actions, wantActions) {
		t.Errorf("actions = %#v, want %#v", artifacts.Actions, wantActions)
	}
	document := render.ActionsDocument{Actions: artifacts.Actions}
	if err := render.ValidateActions(document); err != nil {
		t.Fatalf("ValidateActions() error = %v", err)
	}
	python := requirePython(t)
	interpreterPath := writeEmbeddedInterpreter(t)
	status, output := validateJSONWithPython(t, python, interpreterPath, marshalDocument(t, document))
	if status != 0 {
		t.Errorf("new role actions failed Python --validate-only: status=%d output=%s", status, output)
	}

	broken := role
	broken.Actions = []catalog.Action{{Do: "fetch_file", Source: "archive", Dest: "/opt/probe/b.txt", Mode: "0644"}}
	brokenResolved, err := broken.Resolve(nil)
	if err != nil {
		t.Fatalf("Resolve() for broken role error = %v", err)
	}
	brokenArtifacts, brokenErr := render.FromRole(brokenResolved, render.TemplateFS())
	if brokenErr == nil {
		t.Error("FromRole() accepted fetch_file with an archive source")
	} else if !strings.Contains(brokenErr.Error(), "kind file") {
		t.Errorf("FromRole(fetch_file with archive source) error = %v, want kind file", brokenErr)
	}
	if len(brokenArtifacts.Actions) != 0 {
		t.Errorf("FromRole() returned actions for an invalid fetch_file: %#v", brokenArtifacts.Actions)
	}
}
