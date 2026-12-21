package catalog_test

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/whoisaliaga/vmforge/internal/catalog"
)

const sourceSHA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
const checkSHA = "2222222222222222222222222222222222222222222222222222222222222222"
const otherSHA = "3333333333333333333333333333333333333333333333333333333333333333"

const validRoleYAML = `role: sample-role
version: 1
tier: curated
summary: Sample curated role
params:
  workers:
    type: int
    min: 1
    max: 8
    default: 3
  endpoint:
    type: string
    pattern: "^https://[a-z0-9.-]+$"
    default: "https://example.com"
  mode:
    type: enum
    values: [fast, safe]
    default: safe
  enabled:
    type: bool
    default: true
packages: [curl, ca-certificates]
sources:
  - id: app
    kind: archive
    url: https://github.com/example/app/releases/download/v1.0.0/app.tar.gz
    sha256: ` + sourceSHA + `
actions:
  - do: fetch_archive
    source: app
    dest: /opt/app
    strip_components: 1
  - do: write_template
    template: app.service
    dest: /etc/systemd/system/app.service
  - do: systemd_enable
    unit: app.service
  - do: user_create
    name: appuser
  - do: firewall_allow
    port: 443
    proto: tcp
expose:
  - port: 443
    proto: tcp
    name: https
provides:
  - name: app-api
    via: https
requires: [db]
checks:
  - kind: systemd_active
    unit: app.service
  - kind: tcp_listen
    port: 443
  - kind: http_get
    port: 443
    path: /health
    expect: [200, 204]
  - kind: file_sha256
    path: /opt/app/app
    sha256: ` + checkSHA + `
  - kind: cluster_members
`

func mapFS(files map[string]string) fstest.MapFS {
	fsys := fstest.MapFS{}
	for name, data := range files {
		fsys[name] = &fstest.MapFile{Data: []byte(data)}
	}
	return fsys
}

func loadRole(t *testing.T, yaml string, opts ...catalog.LoadOptions) (*catalog.Catalog, error) {
	t.Helper()
	return catalog.Load(mapFS(map[string]string{"roles/test.yaml": yaml}), opts...)
}

func replaceOnce(t *testing.T, input, old, replacement string) string {
	t.Helper()
	if !strings.Contains(input, old) {
		t.Fatalf("test mutation: %q not found in role YAML", old)
	}
	return strings.Replace(input, old, replacement, 1)
}

func TestLoadValidRole(t *testing.T) {
	cat, err := loadRole(t, validRoleYAML)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if got := cat.Names(); !reflect.DeepEqual(got, []string{"sample-role"}) {
		t.Fatalf("Names() = %v, want [sample-role]", got)
	}
	role, ok := cat.Get("sample-role")
	if !ok {
		t.Fatal("Get(sample-role) did not find the loaded role")
	}
	if role.Version != 1 || role.Tier != "curated" || role.Summary != "Sample curated role" {
		t.Fatalf("loaded role metadata = %#v", role)
	}
	if len(role.Sources) != 1 || role.Sources[0].ID != "app" || role.Sources[0].SHA256 != sourceSHA {
		t.Fatalf("loaded sources = %#v", role.Sources)
	}
	if len(role.Actions) != 5 || len(role.Expose) != 1 || len(role.Checks) != 5 {
		t.Fatalf("loaded actions/expose/checks counts = %d/%d/%d", len(role.Actions), len(role.Expose), len(role.Checks))
	}
	if _, ok := cat.Get("missing"); ok {
		t.Fatal("Get(missing) returned ok = true")
	}
}

func TestLoadValidationRules(t *testing.T) {
	tests := []struct {
		name        string
		mutate      func(*testing.T, string) string
		wantField   string
		wantMessage string
	}{
		{
			name:        "unknown field",
			mutate:      func(_ *testing.T, y string) string { return y + "runcmd: [curl evil.example]\n" },
			wantField:   "$",
			wantMessage: "not found",
		},
		{
			name: "bad role regex",
			mutate: func(t *testing.T, y string) string {
				return replaceOnce(t, y, "role: sample-role", "role: Sample_Role")
			},
			wantField:   "role",
			wantMessage: "must match",
		},
		{
			name: "bad role version",
			mutate: func(t *testing.T, y string) string {
				return replaceOnce(t, y, "version: 1", "version: 0")
			},
			wantField:   "version",
			wantMessage: "at least 1",
		},
		{
			name: "tier local rejected",
			mutate: func(t *testing.T, y string) string {
				return replaceOnce(t, y, "tier: curated", "tier: local")
			},
			wantField:   "tier",
			wantMessage: "curated",
		},
		{
			name: "empty summary",
			mutate: func(t *testing.T, y string) string {
				return replaceOnce(t, y, "summary: Sample curated role", `summary: ""`)
			},
			wantField:   "summary",
			wantMessage: "required",
		},
		{
			name: "bad package name",
			mutate: func(t *testing.T, y string) string {
				return replaceOnce(t, y, "packages: [curl, ca-certificates]", `packages: ["bad;curl"]`)
			},
			wantField:   "packages[0]",
			wantMessage: "must match",
		},
		{
			name: "http source URL",
			mutate: func(t *testing.T, y string) string {
				return replaceOnce(t, y, "https://github.com/example/app/releases/download/v1.0.0/app.tar.gz", "http://github.com/example/app/releases/download/v1.0.0/app.tar.gz")
			},
			wantField:   "sources[0].url",
			wantMessage: "https",
		},
		{
			name: "host not allowed",
			mutate: func(t *testing.T, y string) string {
				return replaceOnce(t, y, "https://github.com/example/app/releases/download/v1.0.0/app.tar.gz", "https://evil.example/app.tar.gz")
			},
			wantField:   "sources[0].url",
			wantMessage: "host",
		},
		{
			name: "bad sha256",
			mutate: func(t *testing.T, y string) string {
				return replaceOnce(t, y, sourceSHA, strings.ToUpper(sourceSHA))
			},
			wantField:   "sources[0].sha256",
			wantMessage: "64 lowercase hex",
		},
		{
			name: "duplicate source ids",
			mutate: func(t *testing.T, y string) string {
				block := "  - id: app\n    kind: archive\n    url: https://github.com/example/other.tar.gz\n    sha256: " + otherSHA + "\n"
				return replaceOnce(t, y, "actions:\n", block+"actions:\n")
			},
			wantField:   "sources[1].id",
			wantMessage: "duplicated",
		},
		{
			name: "string param without pattern",
			mutate: func(t *testing.T, y string) string {
				return replaceOnce(t, y, "    pattern: \"^https://[a-z0-9.-]+$\"\n", "")
			},
			wantField:   "params.endpoint.pattern",
			wantMessage: "required",
		},
		{
			name: "string param invalid pattern",
			mutate: func(t *testing.T, y string) string {
				return replaceOnce(t, y, "pattern: \"^https://[a-z0-9.-]+$\"", `pattern: "["`)
			},
			wantField:   "params.endpoint.pattern",
			wantMessage: "regex",
		},
		{
			name: "unknown action",
			mutate: func(t *testing.T, y string) string {
				return replaceOnce(t, y, "do: fetch_archive", "do: shell")
			},
			wantField:   "actions[0].do",
			wantMessage: "unknown",
		},
		{
			name: "missing source reference",
			mutate: func(t *testing.T, y string) string {
				return replaceOnce(t, y, "source: app", "source: missing")
			},
			wantField:   "actions[0].source",
			wantMessage: "unknown source",
		},
		{
			name: "relative dest",
			mutate: func(t *testing.T, y string) string {
				return replaceOnce(t, y, "dest: /opt/app", "dest: opt/app")
			},
			wantField:   "actions[0].dest",
			wantMessage: "must match",
		},
		{
			name: "parent dest segment",
			mutate: func(t *testing.T, y string) string {
				return replaceOnce(t, y, "dest: /opt/app", "dest: /opt/../etc")
			},
			wantField:   "actions[0].dest",
			wantMessage: "..",
		},
		{
			name: "bad systemd unit",
			mutate: func(t *testing.T, y string) string {
				return replaceOnce(t, y, "unit: app.service", "unit: app")
			},
			wantField:   "actions[2].unit",
			wantMessage: "must match",
		},
		{
			name: "strip components too large",
			mutate: func(t *testing.T, y string) string {
				return replaceOnce(t, y, "strip_components: 1", "strip_components: 4")
			},
			wantField:   "actions[0].strip_components",
			wantMessage: "between 0 and 3",
		},
		{
			name: "bad expose port",
			mutate: func(t *testing.T, y string) string {
				return replaceOnce(t, y, "  - port: 443\n    proto: tcp\n    name: https", "  - port: 0\n    proto: tcp\n    name: https")
			},
			wantField:   "expose[0].port",
			wantMessage: "between 1 and 65535",
		},
		{
			name: "bad expose protocol",
			mutate: func(t *testing.T, y string) string {
				return replaceOnce(t, y, "  - port: 443\n    proto: tcp\n    name: https", "  - port: 443\n    proto: icmp\n    name: https")
			},
			wantField:   "expose[0].proto",
			wantMessage: "tcp or udp",
		},
		{
			name: "plain string provides rejected",
			mutate: func(t *testing.T, y string) string {
				return replaceOnce(t, y, "provides:\n  - name: app-api\n    via: https", "provides: [app-api]")
			},
			wantField:   "$",
			wantMessage: "cannot unmarshal",
		},
		{
			name: "bad capability name",
			mutate: func(t *testing.T, y string) string {
				return replaceOnce(t, y, "  - name: app-api\n    via: https", "  - name: App_API\n    via: https")
			},
			wantField:   "provides[0].name",
			wantMessage: "must match",
		},
		{
			name: "provide via unknown expose",
			mutate: func(t *testing.T, y string) string {
				return replaceOnce(t, y, "    via: https", "    via: missing")
			},
			wantField:   "provides[0].via",
			wantMessage: "expose",
		},
		{
			name: "duplicate provided capability names",
			mutate: func(t *testing.T, y string) string {
				return replaceOnce(t, y, "provides:\n  - name: app-api\n    via: https\n", "provides:\n  - name: app-api\n    via: https\n  - name: app-api\n    via: https\n")
			},
			wantField:   "provides[1].name",
			wantMessage: "duplicated",
		},
		{
			name: "http_get path must be absolute",
			mutate: func(t *testing.T, y string) string {
				return replaceOnce(t, y, "path: /health", "path: health")
			},
			wantField:   "checks[2].path",
			wantMessage: "start with /",
		},
		{
			name: "http_get path must not contain whitespace",
			mutate: func(t *testing.T, y string) string {
				return replaceOnce(t, y, "path: /health", `path: "/health x"`)
			},
			wantField:   "checks[2].path",
			wantMessage: "whitespace",
		},
		{
			name: "http_get method must be GET",
			mutate: func(t *testing.T, y string) string {
				return replaceOnce(t, y, "  - kind: http_get\n    port: 443\n", "  - kind: http_get\n    method: POST\n    port: 443\n")
			},
			wantField:   "checks[2].method",
			wantMessage: "GET",
		},
		{
			name: "http_get expect status range",
			mutate: func(t *testing.T, y string) string {
				return replaceOnce(t, y, "expect: [200, 204]", "expect: [99]")
			},
			wantField:   "checks[2].expect[0]",
			wantMessage: "HTTP status",
		},
		{
			name: "tcp_listen port range",
			mutate: func(t *testing.T, y string) string {
				return replaceOnce(t, y, "  - kind: tcp_listen\n    port: 443", "  - kind: tcp_listen\n    port: 0")
			},
			wantField:   "checks[1].port",
			wantMessage: "between 1 and 65535",
		},
		{
			name: "file_sha256 bad hash",
			mutate: func(t *testing.T, y string) string {
				return replaceOnce(t, y, checkSHA, "short")
			},
			wantField:   "checks[3].sha256",
			wantMessage: "64 lowercase hex",
		},
		{
			name: "bad git commit",
			mutate: func(t *testing.T, y string) string {
				block := "sources:\n  - id: repo\n    kind: git\n    url: https://github.com/example/repo.git\n    commit: main\nactions:\n  - do: git_checkout\n    source: repo\n    dest: /opt/repo\n"
				start := strings.Index(y, "sources:\n")
				end := strings.Index(y, "expose:\n")
				return y[:start] + block + y[end:]
			},
			wantField:   "sources[0].commit",
			wantMessage: "40 or 64",
		},
		{
			name: "apt repo fingerprint required",
			mutate: func(t *testing.T, y string) string {
				block := "sources:\n  - id: apt\n    kind: apt_repo\n    url: https://github.com/example/apt-repo\nactions: []\n"
				start := strings.Index(y, "sources:\n")
				end := strings.Index(y, "expose:\n")
				return y[:start] + block + y[end:]
			},
			wantField:   "sources[0].fingerprint",
			wantMessage: "required",
		},
		{
			name: "int param default out of range",
			mutate: func(t *testing.T, y string) string {
				return replaceOnce(t, y, "    max: 8\n    default: 3", "    max: 8\n    default: 9")
			},
			wantField:   "params.workers.default",
			wantMessage: "between 1 and 8",
		},
		{
			name: "enum without values",
			mutate: func(t *testing.T, y string) string {
				return replaceOnce(t, y, "    type: enum\n    values: [fast, safe]\n    default: safe", "    type: enum\n    default: safe")
			},
			wantField:   "params.mode.values",
			wantMessage: "required",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			input := tt.mutate(t, validRoleYAML)
			_, err := loadRole(t, input)
			if err == nil {
				t.Fatal("Load() succeeded, want validation error")
			}
			var validationErrors catalog.ValidationErrors
			if !errors.As(err, &validationErrors) {
				t.Fatalf("Load() error type = %T, want catalog.ValidationErrors: %v", err, err)
			}
			found := false
			for _, item := range validationErrors {
				if item.Field == tt.wantField && strings.Contains(item.Message, tt.wantMessage) {
					found = true
				}
			}
			if !found {
				t.Fatalf("Load() errors = %#v, want field %q with message containing %q", validationErrors, tt.wantField, tt.wantMessage)
			}
		})
	}
}

func TestLoadRejectsMultipleDocuments(t *testing.T) {
	_, err := loadRole(t, validRoleYAML+"---\nrole: smuggled\nversion: 1\ntier: curated\nsummary: x\n")
	var validationErrors catalog.ValidationErrors
	if !errors.As(err, &validationErrors) {
		t.Fatalf("Load() error = %v, want catalog.ValidationErrors", err)
	}
	if len(validationErrors) != 1 || validationErrors[0].Field != "$" || !strings.Contains(validationErrors[0].Message, "only one") {
		t.Fatalf("Load() errors = %#v, want one multiple-document error", validationErrors)
	}
}

func TestAllowedSourceHostsOption(t *testing.T) {
	yaml := replaceOnce(t, validRoleYAML, "https://github.com/example/app/releases/download/v1.0.0/app.tar.gz", "https://mirror.internal/app.tar.gz")

	if _, err := loadRole(t, yaml); err == nil {
		t.Fatal("Load() accepted a host outside the default allowlist")
	}
	if _, err := loadRole(t, yaml, catalog.LoadOptions{AllowedSourceHosts: []string{"mirror.internal"}}); err != nil {
		t.Fatalf("Load() rejected an explicitly allowed host: %v", err)
	}
	if _, err := loadRole(t, yaml, catalog.LoadOptions{AllowedSourceHosts: []string{}}); err == nil {
		t.Fatal("Load() accepted a source with an empty explicit allowlist")
	}
}

func TestRoleResolve(t *testing.T) {
	cat, err := loadRole(t, validRoleYAML)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	role, ok := cat.Get("sample-role")
	if !ok {
		t.Fatal("Get(sample-role) failed")
	}

	resolved, err := role.Resolve(nil)
	if err != nil {
		t.Fatalf("Resolve(nil) error = %v", err)
	}
	wantDefaults := map[string]any{
		"workers":  3,
		"endpoint": "https://example.com",
		"mode":     "safe",
		"enabled":  true,
	}
	if !reflect.DeepEqual(resolved.Params, wantDefaults) {
		t.Fatalf("Resolve(nil).Params = %#v, want %#v", resolved.Params, wantDefaults)
	}
	if resolved.Role.Role != "sample-role" {
		t.Fatalf("Resolve(nil).Role = %#v", resolved.Role.Role)
	}

	overridden, err := role.Resolve(map[string]any{
		"workers":  7,
		"endpoint": "https://other.example",
		"mode":     "fast",
		"enabled":  false,
	})
	if err != nil {
		t.Fatalf("Resolve(overrides) error = %v", err)
	}
	wantOverrides := map[string]any{
		"workers":  7,
		"endpoint": "https://other.example",
		"mode":     "fast",
		"enabled":  false,
	}
	if !reflect.DeepEqual(overridden.Params, wantOverrides) {
		t.Fatalf("Resolve(overrides).Params = %#v, want %#v", overridden.Params, wantOverrides)
	}

	tests := []struct {
		name        string
		params      map[string]any
		wantField   string
		wantMessage string
	}{
		{name: "abort wrong type", params: map[string]any{"workers": "3"}, wantField: "params.workers", wantMessage: "integer"},
		{name: "abort below min", params: map[string]any{"workers": 0}, wantField: "params.workers", wantMessage: "at least 1"},
		{name: "abort above max", params: map[string]any{"workers": 9}, wantField: "params.workers", wantMessage: "not exceed 8"},
		{name: "string regex mismatch", params: map[string]any{"endpoint": "http://example.com"}, wantField: "params.endpoint", wantMessage: "must match"},
		{name: "string wrong type", params: map[string]any{"endpoint": 5}, wantField: "params.endpoint", wantMessage: "string"},
		{name: "enum not member", params: map[string]any{"mode": "turbo"}, wantField: "params.mode", wantMessage: "one of"},
		{name: "enum wrong type", params: map[string]any{"mode": 1}, wantField: "params.mode", wantMessage: "string"},
		{name: "bool wrong type", params: map[string]any{"enabled": "yes"}, wantField: "params.enabled", wantMessage: "boolean"},
		{name: "unknown parameter", params: map[string]any{"extra": 1}, wantField: "params.extra", wantMessage: "unknown"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := role.Resolve(tt.params)
			if err == nil {
				t.Fatal("Resolve() succeeded, want error")
			}
			var validationErrors catalog.ValidationErrors
			if !errors.As(err, &validationErrors) {
				t.Fatalf("Resolve() error type = %T, want catalog.ValidationErrors: %v", err, err)
			}
			found := false
			for _, item := range validationErrors {
				if item.Field == tt.wantField && strings.Contains(item.Message, tt.wantMessage) {
					found = true
				}
			}
			if !found {
				t.Fatalf("Resolve() errors = %#v, want field %q with message containing %q", validationErrors, tt.wantField, tt.wantMessage)
			}
		})
	}
}

func TestRoleResolveRequiresParamWithoutDefault(t *testing.T) {
	const yaml = `role: required-param
version: 1
tier: curated
summary: Requires a parameter
params:
  token:
    type: string
    pattern: "^[a-z]+$"
`
	cat, err := loadRole(t, yaml)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	role, _ := cat.Get("required-param")
	if _, err := role.Resolve(nil); err == nil || !strings.Contains(err.Error(), "required") {
		t.Fatalf("Resolve(nil) error = %v, want required parameter error", err)
	}
}

func TestSummaryStableAndOrdered(t *testing.T) {
	const alpha = `role: alpha
version: 1
tier: curated
summary: Alpha role
params:
  count:
    type: int
    min: 1
    max: 4
    default: 2
  name:
    type: string
    pattern: "^[a-z]+$"
expose:
  - port: 80
    proto: tcp
    name: http
provides:
  - name: api
    via: http
`
	const zeta = `role: zeta
version: 2
tier: curated
summary: Zeta role
requires: [api]
expose:
  - port: 9000
    proto: tcp
    name: metrics
provides:
  - name: zeta-api
    via: metrics
`
	fsys := mapFS(map[string]string{
		"roles/b-zeta.yaml":  zeta,
		"roles/a-alpha.yaml": alpha,
	})
	first, err := catalog.Load(fsys)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	second, err := catalog.Load(fsys)
	if err != nil {
		t.Fatalf("second Load() error = %v", err)
	}
	if first.Summary() != second.Summary() {
		t.Fatalf("Summary() is not stable:\nfirst:\n%s\nsecond:\n%s", first.Summary(), second.Summary())
	}
	want := strings.Join([]string{
		"role alpha (version 1)",
		"summary: Alpha role",
		"params:",
		`  count: int[1..4] default=2`,
		`  name: string pattern="^[a-z]+$"`,
		"provides: api via tcp/80(http)",
		"requires: none",
		"expose: tcp/80(http)",
		"",
		"role zeta (version 2)",
		"summary: Zeta role",
		"params: none",
		"provides: zeta-api via tcp/9000(metrics)",
		"requires: api",
		"expose: tcp/9000(metrics)",
		"",
	}, "\n")
	if got := first.Summary(); got != want {
		t.Fatalf("Summary() =\n%s\nwant:\n%s", got, want)
	}
}

func TestSummarySortsMultipleProvidesWithPorts(t *testing.T) {
	const yaml = `role: multi
version: 1
tier: curated
summary: Multi capability role
expose:
  - port: 443
    proto: tcp
    name: https
  - port: 53
    proto: udp
    name: dns
provides:
  - name: zeta
    via: https
  - name: alpha
    via: dns
`
	cat, err := loadRole(t, yaml)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if !strings.Contains(cat.Summary(), "provides: alpha via udp/53(dns), zeta via tcp/443(https)") {
		t.Fatalf("Summary() does not include sorted provides with ports:\n%s", cat.Summary())
	}
}

func TestDefaultCatalogContainsNodeExporter(t *testing.T) {
	cat, err := catalog.Default()
	if err != nil {
		t.Fatalf("Default() error = %v", err)
	}
	role, ok := cat.Get("node-exporter")
	if !ok {
		t.Fatalf("Default() catalog does not contain node-exporter; names = %v", cat.Names())
	}
	if role.Version != 1 || role.Tier != "curated" {
		t.Fatalf("node-exporter metadata = version %d tier %q", role.Version, role.Tier)
	}
	if len(role.Sources) != 1 {
		t.Fatalf("node-exporter sources = %#v", role.Sources)
	}
	source := role.Sources[0]
	if source.ID != "node-exporter" || source.Kind != "archive" ||
		source.URL != "https://github.com/prometheus/node_exporter/releases/download/v1.8.2/node_exporter-1.8.2.linux-amd64.tar.gz" ||
		source.SHA256 != "6809dd0b3ec45fd6e992c19071d6b5253aed3ead7bf0686885a51d85c6643c66" {
		t.Fatalf("node-exporter source = %#v", source)
	}
	if len(role.Actions) != 3 {
		t.Fatalf("node-exporter actions = %#v", role.Actions)
	}
	if role.Actions[0].Do != "fetch_archive" || role.Actions[0].Source != "node-exporter" || role.Actions[0].Dest != "/opt/node_exporter" || role.Actions[0].StripComponents != 1 {
		t.Fatalf("fetch_archive action = %#v", role.Actions[0])
	}
	if role.Actions[1].Do != "write_template" || role.Actions[1].Template != "node-exporter.service" || role.Actions[1].Dest != "/etc/systemd/system/node_exporter.service" {
		t.Fatalf("write_template action = %#v", role.Actions[1])
	}
	if role.Actions[2].Do != "systemd_enable" || role.Actions[2].Unit != "node_exporter.service" {
		t.Fatalf("systemd_enable action = %#v", role.Actions[2])
	}
	if len(role.Expose) != 1 || role.Expose[0] != (catalog.Expose{Port: 9100, Proto: "tcp", Name: "metrics"}) {
		t.Fatalf("node-exporter expose = %#v", role.Expose)
	}
	if !reflect.DeepEqual(role.Provides, []catalog.Provide{{Name: "metrics-endpoint", Via: "metrics"}}) || len(role.Requires) != 0 {
		t.Fatalf("node-exporter capabilities = provides %v requires %v", role.Provides, role.Requires)
	}
	if len(role.Checks) != 3 {
		t.Fatalf("node-exporter checks = %#v", role.Checks)
	}
	if role.Checks[0].Kind != "systemd_active" || role.Checks[0].Unit != "node_exporter.service" {
		t.Fatalf("systemd check = %#v", role.Checks[0])
	}
	if role.Checks[1].Kind != "tcp_listen" || role.Checks[1].Port != 9100 {
		t.Fatalf("tcp check = %#v", role.Checks[1])
	}
	if role.Checks[2].Kind != "http_get" || role.Checks[2].Port != 9100 || role.Checks[2].Path != "/metrics" || !reflect.DeepEqual(role.Checks[2].Expect, []int{200}) {
		t.Fatalf("http check = %#v", role.Checks[2])
	}
	if !strings.Contains(cat.Summary(), "role node-exporter (version 1)") || !strings.Contains(cat.Summary(), "provides: metrics-endpoint via tcp/9100(metrics)") {
		t.Fatalf("Summary() does not describe node-exporter:\n%s", cat.Summary())
	}
}

const newActionsRoleYAML = `role: new-actions
version: 1
tier: curated
summary: New typed actions role
sources:
  - id: checksums
    kind: file
    url: https://github.com/prometheus/node_exporter/releases/download/v1.8.2/sha256sums.txt
    sha256: ` + sourceSHA + `
  - id: app
    kind: archive
    url: https://github.com/example/app/releases/download/v1.0.0/app.tar.gz
    sha256: ` + otherSHA + `
actions:
  - do: fetch_file
    source: checksums
    dest: /opt/probe/sha256sums.txt
    mode: "0644"
  - do: selfsigned_cert
    cn: probe.lab
    cert: /etc/vmforge/probe.crt
    key: /etc/vmforge/probe.key
    days: 30
  - do: fetch_archive
    source: app
    dest: /opt/app
    strip_components: 1
  - do: systemd_restart
    unit: app.service
`

func TestLoadNewActionsSupported(t *testing.T) {
	cat, err := loadRole(t, newActionsRoleYAML)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	role, ok := cat.Get("new-actions")
	if !ok {
		t.Fatal("Get(new-actions) failed")
	}
	if len(role.Sources) != 2 || role.Sources[0].Kind != "file" || role.Sources[0].SHA256 != sourceSHA {
		t.Fatalf("sources = %#v", role.Sources)
	}
	if len(role.Actions) != 4 {
		t.Fatalf("actions = %#v, want 4", role.Actions)
	}
	if got := role.Actions[0]; got.Do != "fetch_file" || got.Source != "checksums" || got.Dest != "/opt/probe/sha256sums.txt" || got.Mode != "0644" {
		t.Errorf("fetch_file action = %#v", got)
	}
	if got := role.Actions[1]; got.Do != "selfsigned_cert" || got.CN != "probe.lab" || got.Cert != "/etc/vmforge/probe.crt" || got.Key != "/etc/vmforge/probe.key" || got.Days != 30 {
		t.Errorf("selfsigned_cert action = %#v", got)
	}
	if got := role.Actions[3]; got.Do != "systemd_restart" || got.Unit != "app.service" {
		t.Errorf("systemd_restart action = %#v", got)
	}
	for _, mode := range []string{"0644", "0755", "0600", "0640"} {
		input := replaceOnce(t, newActionsRoleYAML, `mode: "0644"`, `mode: "`+mode+`"`)
		if _, err := loadRole(t, input); err != nil {
			t.Errorf("Load() rejected valid fetch_file mode %q: %v", mode, err)
		}
	}
	wantSummary := strings.Join([]string{
		"role new-actions (version 1)",
		"summary: New typed actions role",
		"params: none",
		"provides: none",
		"requires: none",
		"expose: none",
		"",
	}, "\n")
	if got := cat.Summary(); got != wantSummary {
		t.Errorf("Summary() =\n%s\nwant:\n%s", got, wantSummary)
	}
}

func TestLoadNewActionsValidationRules(t *testing.T) {
	tests := []struct {
		name        string
		mutate      func(*testing.T, string) string
		wantField   string
		wantMessage string
	}{
		{
			name: "file source bad sha",
			mutate: func(t *testing.T, y string) string {
				return replaceOnce(t, y, "sha256: "+sourceSHA, "sha256: "+strings.ToUpper(sourceSHA))
			},
			wantField:   "sources[0].sha256",
			wantMessage: "64 lowercase hex",
		},
		{
			name: "file source commit not allowed",
			mutate: func(t *testing.T, y string) string {
				return replaceOnce(t, y, "    sha256: "+sourceSHA+"\n", "    sha256: "+sourceSHA+"\n    commit: "+strings.Repeat("a", 40)+"\n")
			},
			wantField:   "sources[0].commit",
			wantMessage: "not allowed",
		},
		{
			name: "file source fingerprint not allowed",
			mutate: func(t *testing.T, y string) string {
				return replaceOnce(t, y, "    sha256: "+sourceSHA+"\n", "    sha256: "+sourceSHA+"\n    fingerprint: abc\n")
			},
			wantField:   "sources[0].fingerprint",
			wantMessage: "not allowed",
		},
		{
			name: "file source must be referenced by fetch_file",
			mutate: func(t *testing.T, y string) string {
				block := "  - do: fetch_file\n    source: checksums\n    dest: /opt/probe/sha256sums.txt\n    mode: \"0644\"\n"
				return replaceOnce(t, y, block, "")
			},
			wantField:   "sources[0].id",
			wantMessage: "referenced by a fetch_file",
		},
		{
			name: "fetch_file wrong source kind",
			mutate: func(t *testing.T, y string) string {
				return replaceOnce(t, y, "source: checksums", "source: app")
			},
			wantField:   "actions[0].source",
			wantMessage: "kind file",
		},
		{
			name: "fetch_file unknown source",
			mutate: func(t *testing.T, y string) string {
				return replaceOnce(t, y, "source: checksums", "source: missing")
			},
			wantField:   "actions[0].source",
			wantMessage: "unknown source",
		},
		{
			name: "fetch_archive wrong source kind",
			mutate: func(t *testing.T, y string) string {
				return replaceOnce(t, y, "source: app", "source: checksums")
			},
			wantField:   "actions[2].source",
			wantMessage: "kind archive",
		},
		{
			name: "fetch_file relative dest",
			mutate: func(t *testing.T, y string) string {
				return replaceOnce(t, y, "dest: /opt/probe/sha256sums.txt", "dest: opt/probe/sha256sums.txt")
			},
			wantField:   "actions[0].dest",
			wantMessage: "must match",
		},
		{
			name: "fetch_file traversal dest",
			mutate: func(t *testing.T, y string) string {
				return replaceOnce(t, y, "dest: /opt/probe/sha256sums.txt", "dest: /opt/../etc")
			},
			wantField:   "actions[0].dest",
			wantMessage: "..",
		},
		{
			name: "fetch_file bad mode",
			mutate: func(t *testing.T, y string) string {
				return replaceOnce(t, y, `mode: "0644"`, `mode: "0777"`)
			},
			wantField:   "actions[0].mode",
			wantMessage: "must be one of",
		},
		{
			name: "fetch_file rejects strip_components",
			mutate: func(t *testing.T, y string) string {
				return replaceOnce(t, y, "    mode: \"0644\"\n", "    mode: \"0644\"\n    strip_components: 1\n")
			},
			wantField:   "actions[0]",
			wantMessage: "not allowed",
		},
		{
			name: "selfsigned bad cn",
			mutate: func(t *testing.T, y string) string {
				return replaceOnce(t, y, "cn: probe.lab", "cn: -probe.lab")
			},
			wantField:   "actions[1].cn",
			wantMessage: "must match",
		},
		{
			name: "selfsigned days low",
			mutate: func(t *testing.T, y string) string {
				return replaceOnce(t, y, "days: 30", "days: 0")
			},
			wantField:   "actions[1].days",
			wantMessage: "between 1 and 3650",
		},
		{
			name: "selfsigned days high",
			mutate: func(t *testing.T, y string) string {
				return replaceOnce(t, y, "days: 30", "days: 3651")
			},
			wantField:   "actions[1].days",
			wantMessage: "between 1 and 3650",
		},
		{
			name: "selfsigned relative cert",
			mutate: func(t *testing.T, y string) string {
				return replaceOnce(t, y, "cert: /etc/vmforge/probe.crt", "cert: etc/vmforge/probe.crt")
			},
			wantField:   "actions[1].cert",
			wantMessage: "must match",
		},
		{
			name: "selfsigned traversal key",
			mutate: func(t *testing.T, y string) string {
				return replaceOnce(t, y, "key: /etc/vmforge/probe.key", "key: /etc/../probe.key")
			},
			wantField:   "actions[1].key",
			wantMessage: "..",
		},
		{
			name: "selfsigned rejects source field",
			mutate: func(t *testing.T, y string) string {
				return replaceOnce(t, y, "    cn: probe.lab\n", "    source: checksums\n    cn: probe.lab\n")
			},
			wantField:   "actions[1]",
			wantMessage: "not allowed",
		},
		{
			name: "systemd_restart bad unit",
			mutate: func(t *testing.T, y string) string {
				return replaceOnce(t, y, "unit: app.service", "unit: -x.service")
			},
			wantField:   "actions[3].unit",
			wantMessage: "must match",
		},
		{
			name: "systemd_restart rejects dest field",
			mutate: func(t *testing.T, y string) string {
				return replaceOnce(t, y, "    unit: app.service\n", "    unit: app.service\n    dest: /opt/x\n")
			},
			wantField:   "actions[3]",
			wantMessage: "not allowed",
		},
		{
			name: "new action unknown field",
			mutate: func(t *testing.T, y string) string {
				return replaceOnce(t, y, "    days: 30\n", "    days: 30\n    extra: 1\n")
			},
			wantField:   "$",
			wantMessage: "not found",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			input := tt.mutate(t, newActionsRoleYAML)
			_, err := loadRole(t, input)
			if err == nil {
				t.Fatal("Load() succeeded, want validation error")
			}
			var validationErrors catalog.ValidationErrors
			if !errors.As(err, &validationErrors) {
				t.Fatalf("Load() error type = %T, want catalog.ValidationErrors: %v", err, err)
			}
			found := false
			for _, item := range validationErrors {
				if item.Field == tt.wantField && strings.Contains(item.Message, tt.wantMessage) {
					found = true
				}
			}
			if !found {
				t.Fatalf("Load() errors = %#v, want field %q with message containing %q", validationErrors, tt.wantField, tt.wantMessage)
			}
		})
	}
}

func TestLoadRejectsEmptyCatalog(t *testing.T) {
	if _, err := catalog.Load(fstest.MapFS{}); err == nil {
		t.Fatal("Load() succeeded on an empty filesystem")
	}
}
