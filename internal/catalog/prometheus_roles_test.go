package catalog_test

import (
	"reflect"
	"strings"
	"testing"

	"github.com/whoisaliaga/vmforge/internal/catalog"
)

// Pinned from https://github.com/prometheus/prometheus/releases/download/v3.17.0/sha256sums.txt
// (downloaded and hashed with sha256sum; the tarball line matches).
const prometheusTarballSHA = "9a73a05033c76ccec9dba2285eabdd897d347186908fa79417356f915fdb9427"

func TestDefaultCatalogContainsPrometheusRole(t *testing.T) {
	cat, err := catalog.Default()
	if err != nil {
		t.Fatalf("Default() error = %v", err)
	}
	role, ok := cat.Get("prometheus")
	if !ok {
		t.Fatalf("Default() catalog does not contain prometheus; names = %v", cat.Names())
	}
	if role.Version != 1 || role.Tier != "curated" || strings.TrimSpace(role.Summary) == "" {
		t.Fatalf("prometheus metadata = %#v", role)
	}
	if len(role.Packages) != 0 {
		t.Errorf("prometheus packages = %v, want none", role.Packages)
	}
	if !reflect.DeepEqual(role.Requires, []string{"metrics-endpoint"}) {
		t.Errorf("prometheus requires = %v, want [metrics-endpoint]", role.Requires)
	}
	if len(role.Sources) != 1 {
		t.Fatalf("prometheus sources = %#v, want one pinned archive", role.Sources)
	}
	source := role.Sources[0]
	wantURL := "https://github.com/prometheus/prometheus/releases/download/v3.17.0/prometheus-3.17.0.linux-amd64.tar.gz"
	if source.ID != "prometheus" || source.Kind != "archive" || source.URL != wantURL || source.SHA256 != prometheusTarballSHA {
		t.Errorf("prometheus source = %#v, want archive %q with sha256 %s", source, wantURL, prometheusTarballSHA)
	}
	if len(role.Expose) != 1 || role.Expose[0].Port != 9090 || role.Expose[0].Proto != "tcp" || role.Expose[0].Name != "web" {
		t.Errorf("prometheus expose = %#v, want tcp/9090 named web only", role.Expose)
	}
	if len(role.Provides) != 1 || role.Provides[0].Name != "prometheus-ui" || role.Provides[0].Via != "web" {
		t.Errorf("prometheus provides = %#v, want prometheus-ui via web", role.Provides)
	}

	wantActions := []catalog.Action{
		{Do: "fetch_archive", Source: "prometheus", Dest: "/opt/prometheus", StripComponents: 1},
		{Do: "write_template", Template: "prometheus.yml", Dest: "/etc/prometheus/prometheus.yml"},
		{Do: "write_template", Template: "prometheus.service", Dest: "/etc/systemd/system/prometheus.service"},
		{Do: "systemd_enable", Unit: "prometheus.service"},
	}
	if len(role.Actions) != len(wantActions) {
		t.Fatalf("prometheus actions = %#v, want %d actions", role.Actions, len(wantActions))
	}
	for i, want := range wantActions {
		if !reflect.DeepEqual(role.Actions[i], want) {
			t.Errorf("prometheus actions[%d] = %#v, want %#v", i, role.Actions[i], want)
		}
	}

	wantChecks := []catalog.Check{
		{Kind: "systemd_active", Unit: "prometheus.service"},
		{Kind: "tcp_listen", Port: 9090},
		{Kind: "http_get", Port: 9090, Path: "/-/ready", Expect: []int{200}},
	}
	if len(role.Checks) != len(wantChecks) {
		t.Fatalf("prometheus checks = %#v, want %d checks", role.Checks, len(wantChecks))
	}
	for i, want := range wantChecks {
		if !reflect.DeepEqual(role.Checks[i], want) {
			t.Errorf("prometheus checks[%d] = %#v, want %#v", i, role.Checks[i], want)
		}
	}

	resolved, err := role.Resolve(nil)
	if err != nil {
		t.Fatalf("prometheus Resolve(nil) error = %v", err)
	}
	if len(resolved.Params) != 0 {
		t.Errorf("prometheus resolved params = %#v, want none", resolved.Params)
	}
}
