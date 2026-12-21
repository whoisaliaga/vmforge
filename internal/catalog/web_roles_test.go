package catalog_test

import (
	"reflect"
	"strings"
	"testing"

	"github.com/whoisaliaga/vmforge/internal/catalog"
)

func TestDefaultCatalogContainsDockerHostRole(t *testing.T) {
	cat, err := catalog.Default()
	if err != nil {
		t.Fatalf("Default() error = %v", err)
	}
	role, ok := cat.Get("docker-host")
	if !ok {
		t.Fatalf("Default() catalog does not contain docker-host; names = %v", cat.Names())
	}
	if role.Version != 1 || role.Tier != "curated" || strings.TrimSpace(role.Summary) == "" {
		t.Fatalf("docker-host metadata = %#v", role)
	}
	if !reflect.DeepEqual(role.Packages, []string{"docker.io"}) {
		t.Errorf("docker-host packages = %v, want [docker.io]", role.Packages)
	}
	wantActions := []struct{ do, unit string }{{"systemd_enable", "docker.service"}}
	if len(role.Actions) != len(wantActions) {
		t.Fatalf("docker-host actions = %#v", role.Actions)
	}
	for i, want := range wantActions {
		if role.Actions[i].Do != want.do || role.Actions[i].Unit != want.unit {
			t.Errorf("docker-host actions[%d] = %#v, want do=%q unit=%q", i, role.Actions[i], want.do, want.unit)
		}
	}
	if len(role.Expose) != 0 {
		t.Errorf("docker-host expose = %#v, want none", role.Expose)
	}
	if len(role.Checks) != 1 || role.Checks[0].Kind != "systemd_active" || role.Checks[0].Unit != "docker.service" {
		t.Errorf("docker-host checks = %#v, want one systemd_active docker.service", role.Checks)
	}
}

func TestDefaultCatalogContainsNginxTLSRole(t *testing.T) {
	cat, err := catalog.Default()
	if err != nil {
		t.Fatalf("Default() error = %v", err)
	}
	role, ok := cat.Get("nginx-tls")
	if !ok {
		t.Fatalf("Default() catalog does not contain nginx-tls; names = %v", cat.Names())
	}
	if role.Version != 1 || role.Tier != "curated" || strings.TrimSpace(role.Summary) == "" {
		t.Fatalf("nginx-tls metadata = %#v", role)
	}
	if !reflect.DeepEqual(role.Packages, []string{"nginx"}) {
		t.Errorf("nginx-tls packages = %v, want [nginx]", role.Packages)
	}
	cnParam, ok := role.Params["cn"]
	if !ok || cnParam.Type != "string" || cnParam.Default != "localhost" || cnParam.Pattern == "" {
		t.Fatalf("nginx-tls cn param = %#v", role.Params["cn"])
	}
	if len(role.Expose) != 1 || role.Expose[0].Port != 443 || role.Expose[0].Proto != "tcp" || role.Expose[0].Name != "https" {
		t.Errorf("nginx-tls expose = %#v, want tcp/443 named https only", role.Expose)
	}
	if len(role.Provides) != 1 || role.Provides[0].Name != "web-https" || role.Provides[0].Via != "https" {
		t.Errorf("nginx-tls provides = %#v, want web-https via https", role.Provides)
	}

	var certCNParam, cert, key string
	var days int
	var installSrc, installDest, installMode string
	foundCert, foundInstall, foundTemplate := false, false, false
	for _, action := range role.Actions {
		switch action.Do {
		case "selfsigned_cert":
			foundCert = true
			certCNParam, cert, key, days = action.CNParam, action.Cert, action.Key, action.Days
		case "install_file":
			foundInstall = true
			installSrc, installDest, installMode = action.Src, action.Dest, action.Mode
		case "write_template":
			foundTemplate = true
		}
	}
	if !foundCert || certCNParam != "cn" || days != 365 {
		t.Errorf("nginx-tls selfsigned_cert = found %t cn_param %q days %d, want cn_param=cn days=365", foundCert, certCNParam, days)
	}
	if !strings.HasPrefix(cert, "/etc/nginx/tls/") || !strings.HasPrefix(key, "/etc/nginx/tls/") || cert == key {
		t.Errorf("nginx-tls cert/key = %q/%q, want distinct paths under /etc/nginx/tls/", cert, key)
	}
	if !foundTemplate {
		t.Error("nginx-tls has no write_template action for its nginx configuration")
	}
	if !foundInstall || installDest != "/etc/nginx/nginx.conf" || installMode != "0644" || !strings.HasPrefix(installSrc, "/") {
		t.Errorf("nginx-tls install_file = found %t src %q dest %q mode %q", foundInstall, installSrc, installDest, installMode)
	}

	wantChecks := []string{"systemd_active", "tcp_listen", "http_get"}
	if len(role.Checks) != len(wantChecks) {
		t.Fatalf("nginx-tls checks = %#v, want systemd_active, tcp_listen 443 and https http_get", role.Checks)
	}
	for i, want := range wantChecks {
		if role.Checks[i].Kind != want {
			t.Errorf("nginx-tls checks[%d].Kind = %q, want %q", i, role.Checks[i].Kind, want)
		}
	}
	if role.Checks[0].Unit != "nginx.service" {
		t.Errorf("nginx-tls systemd check = %#v", role.Checks[0])
	}
	if role.Checks[1].Port != 443 {
		t.Errorf("nginx-tls tcp_listen check = %#v", role.Checks[1])
	}
	httpCheck := role.Checks[2]
	if httpCheck.Scheme != "https" || httpCheck.Port != 443 || httpCheck.Path != "/" || !reflect.DeepEqual(httpCheck.Expect, []int{200}) {
		t.Errorf("nginx-tls http_get check = %#v, want https port 443 path / expect 200", httpCheck)
	}
	for _, exposed := range role.Expose {
		if exposed.Port == 80 {
			t.Error("nginx-tls must not expose port 80")
		}
	}

	resolved, err := role.Resolve(nil)
	if err != nil {
		t.Fatalf("nginx-tls Resolve(nil) error = %v", err)
	}
	if resolved.Params["cn"] != "localhost" {
		t.Errorf("nginx-tls default cn = %#v, want localhost", resolved.Params["cn"])
	}
	if _, err := role.Resolve(map[string]any{"cn": "web.example.com"}); err != nil {
		t.Errorf("nginx-tls rejected valid cn override: %v", err)
	}
	for _, bad := range []any{"-bad.example.com", "bad..example.com", "bad_name", "bad name", "", "a.", ".a", 42} {
		if _, err := role.Resolve(map[string]any{"cn": bad}); err == nil {
			t.Errorf("nginx-tls accepted invalid cn %#v", bad)
		}
	}
}

func TestLoadHTTPGetSchemeValidation(t *testing.T) {
	const base = `role: scheme-probe
version: 1
tier: curated
summary: Scheme check role
checks:
  - kind: http_get
    scheme: https
    port: 443
    path: /
    expect: [200]
`
	if _, err := loadRole(t, base); err != nil {
		t.Fatalf("Load() rejected http_get scheme https: %v", err)
	}
	if _, err := loadRole(t, strings.Replace(base, "    scheme: https\n", "", 1)); err != nil {
		t.Fatalf("Load() rejected http_get without scheme (http default): %v", err)
	}
	if _, err := loadRole(t, strings.Replace(base, "scheme: https", "scheme: http", 1)); err != nil {
		t.Fatalf("Load() rejected http_get scheme http: %v", err)
	}
	for _, bad := range []string{"ftp", "HTTPS", "ssh"} {
		_, err := loadRole(t, strings.Replace(base, "scheme: https", "scheme: "+bad, 1))
		if err == nil {
			t.Fatalf("Load() accepted invalid http_get scheme %q", bad)
		}
		if !strings.Contains(err.Error(), "checks[0].scheme") || !strings.Contains(err.Error(), "http or https") {
			t.Errorf("Load() error = %v, want checks[0].scheme http or https", err)
		}
	}
	const otherKind = `role: scheme-probe
version: 1
tier: curated
summary: Scheme on another check
checks:
  - kind: tcp_listen
    port: 443
    scheme: https
`
	if _, err := loadRole(t, otherKind); err == nil || !strings.Contains(err.Error(), "not allowed") {
		t.Fatalf("Load() error = %v, want scheme not allowed on tcp_listen", err)
	}
}

func TestLoadInstallFileActionValidation(t *testing.T) {
	const roleYAML = `role: file-installer
version: 1
tier: curated
summary: Install a staged file
actions:
  - do: install_file
    src: /etc/vmforge/staged/app.conf
    dest: /etc/app/app.conf
    mode: "0644"
`
	cat, err := loadRole(t, roleYAML)
	if err != nil {
		t.Fatalf("Load() rejected valid install_file action: %v", err)
	}
	role, _ := cat.Get("file-installer")
	action := role.Actions[0]
	if action.Do != "install_file" || action.Src != "/etc/vmforge/staged/app.conf" || action.Dest != "/etc/app/app.conf" || action.Mode != "0644" {
		t.Errorf("install_file action = %#v", action)
	}
	for _, mode := range []string{"0644", "0755", "0600", "0640"} {
		input := strings.Replace(roleYAML, `mode: "0644"`, `mode: "`+mode+`"`, 1)
		if _, err := loadRole(t, input); err != nil {
			t.Errorf("Load() rejected install_file mode %q: %v", mode, err)
		}
	}
	tests := []struct {
		name        string
		mutate      func(string) string
		wantField   string
		wantMessage string
	}{
		{
			name: "relative src",
			mutate: func(y string) string {
				return strings.Replace(y, "src: /etc/vmforge/staged/app.conf", "src: etc/vmforge/staged/app.conf", 1)
			},
			wantField:   "actions[0].src",
			wantMessage: "must match",
		},
		{
			name: "traversal src",
			mutate: func(y string) string {
				return strings.Replace(y, "src: /etc/vmforge/staged/app.conf", "src: /etc/../app.conf", 1)
			},
			wantField:   "actions[0].src",
			wantMessage: "..",
		},
		{
			name: "relative dest",
			mutate: func(y string) string {
				return strings.Replace(y, "dest: /etc/app/app.conf", "dest: etc/app/app.conf", 1)
			},
			wantField:   "actions[0].dest",
			wantMessage: "must match",
		},
		{
			name: "traversal dest",
			mutate: func(y string) string {
				return strings.Replace(y, "dest: /etc/app/app.conf", "dest: /etc/../app.conf", 1)
			},
			wantField:   "actions[0].dest",
			wantMessage: "..",
		},
		{
			name:        "bad mode",
			mutate:      func(y string) string { return strings.Replace(y, `mode: "0644"`, `mode: "0777"`, 1) },
			wantField:   "actions[0].mode",
			wantMessage: "must be one of",
		},
		{
			name:        "missing src",
			mutate:      func(y string) string { return strings.Replace(y, "    src: /etc/vmforge/staged/app.conf\n", "", 1) },
			wantField:   "actions[0].src",
			wantMessage: "must match",
		},
		{
			name:        "extra field",
			mutate:      func(y string) string { return strings.Replace(y, `mode: "0644"`, "mode: \"0644\"\n    source: app", 1) },
			wantField:   "actions[0]",
			wantMessage: "not allowed",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := loadRole(t, tt.mutate(roleYAML))
			if err == nil {
				t.Fatal("Load() accepted an invalid install_file action")
			}
			if !strings.Contains(err.Error(), tt.wantField) || !strings.Contains(err.Error(), tt.wantMessage) {
				t.Fatalf("Load() error = %v, want field %q message %q", err, tt.wantField, tt.wantMessage)
			}
		})
	}
}

func TestLoadSelfSignedCertCNParamValidation(t *testing.T) {
	const base = `role: cert-role
version: 1
tier: curated
summary: Cert role with parameterized CN
params:
  cn:
    type: string
    pattern: "^[a-z.]+$"
    default: localhost
  count:
    type: int
    default: 2
actions:
  - do: selfsigned_cert
    cn_param: cn
    cert: /etc/tls/server.crt
    key: /etc/tls/server.key
    days: 365
`
	if _, err := loadRole(t, base); err != nil {
		t.Fatalf("Load() rejected valid selfsigned_cert cn_param: %v", err)
	}
	unknown := strings.Replace(base, "cn_param: cn", "cn_param: missing", 1)
	if _, err := loadRole(t, unknown); err == nil || !strings.Contains(err.Error(), "actions[0].cn_param") {
		t.Fatalf("Load() error = %v, want actions[0].cn_param unknown parameter", err)
	}
	nonString := strings.Replace(base, "cn_param: cn", "cn_param: count", 1)
	if _, err := loadRole(t, nonString); err == nil || !strings.Contains(err.Error(), "actions[0].cn_param") {
		t.Fatalf("Load() error = %v, want actions[0].cn_param string parameter error", err)
	}
	both := strings.Replace(base, "    cn_param: cn\n", "    cn: literal.lab\n    cn_param: cn\n", 1)
	if _, err := loadRole(t, both); err == nil || !strings.Contains(err.Error(), "mutually exclusive") {
		t.Fatalf("Load() error = %v, want mutually exclusive cn/cn_param error", err)
	}
	onTemplate := `role: cert-role
version: 1
tier: curated
summary: Cert role
params:
  cn:
    type: string
    pattern: "^[a-z.]+$"
actions:
  - do: write_template
    template: app.tmpl
    dest: /etc/app.conf
    cn_param: cn
`
	if _, err := loadRole(t, onTemplate); err == nil || !strings.Contains(err.Error(), "not allowed") {
		t.Fatalf("Load() error = %v, want cn_param not allowed on write_template", err)
	}
}
