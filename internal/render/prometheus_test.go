package render_test

import (
	"reflect"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/whoisaliaga/vmforge/internal/catalog"
	"github.com/whoisaliaga/vmforge/internal/render"
	"github.com/whoisaliaga/vmforge/internal/topology"
)

func prometheusTemplateContext() topology.TemplateContext {
	return topology.TemplateContext{
		Self: topology.TemplateSelf{
			Name: "prometheus",
			IPs:  map[string]string{"lab": "10.10.0.12"},
			IP:   "10.10.0.12",
		},
		Providers: map[string][]topology.TemplateProvider{
			"metrics-endpoint": {
				{Name: "exporter-1", IP: "10.10.0.10", Port: 9100, Proto: "tcp"},
				{Name: "exporter-2", IP: "10.10.0.11", Port: 9100, Proto: "tcp"},
			},
		},
	}
}

func TestFromRolePrometheus(t *testing.T) {
	cat, err := catalog.Default()
	if err != nil {
		t.Fatalf("catalog.Default() error = %v", err)
	}
	role, ok := cat.Get("prometheus")
	if !ok {
		t.Fatalf("prometheus role missing; names = %v", cat.Names())
	}
	resolved, err := role.Resolve(nil)
	if err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}
	artifacts, err := render.FromRole(resolved, render.TemplateFS(), prometheusTemplateContext())
	if err != nil {
		t.Fatalf("FromRole() error = %v", err)
	}
	if len(artifacts.Packages) != 0 {
		t.Errorf("packages = %v, want none (prometheus runs from the extracted archive)", artifacts.Packages)
	}

	files := make(map[string]render.File, len(artifacts.Files))
	for _, file := range artifacts.Files {
		files[file.Path] = file
	}
	if len(files) != 2 {
		t.Fatalf("files = %#v, want prometheus.yml and prometheus.service", artifacts.Files)
	}
	configFile, ok := files["/etc/prometheus/prometheus.yml"]
	if !ok || configFile.Mode != "0644" {
		t.Fatalf("prometheus config file = %#v (present %t), want /etc/prometheus/prometheus.yml mode 0644", configFile, ok)
	}
	unitFile, ok := files["/etc/systemd/system/prometheus.service"]
	if !ok || unitFile.Mode != "0644" {
		t.Fatalf("prometheus unit file = %#v (present %t), want /etc/systemd/system/prometheus.service mode 0644", unitFile, ok)
	}

	var parsed struct {
		Global        map[string]any `yaml:"global"`
		ScrapeConfigs []struct {
			JobName       string `yaml:"job_name"`
			StaticConfigs []struct {
				Targets []string `yaml:"targets"`
			} `yaml:"static_configs"`
		} `yaml:"scrape_configs"`
	}
	if err := yaml.Unmarshal(configFile.Content, &parsed); err != nil {
		t.Fatalf("prometheus.yml is not valid YAML: %v\n%s", err, configFile.Content)
	}
	if parsed.Global["scrape_interval"] != "15s" {
		t.Errorf("global.scrape_interval = %#v, want 15s", parsed.Global["scrape_interval"])
	}
	if len(parsed.ScrapeConfigs) != 1 || parsed.ScrapeConfigs[0].JobName != "vmforge" {
		t.Fatalf("scrape_configs = %#v, want one job named vmforge", parsed.ScrapeConfigs)
	}
	if len(parsed.ScrapeConfigs[0].StaticConfigs) != 1 {
		t.Fatalf("static_configs = %#v, want one group", parsed.ScrapeConfigs[0].StaticConfigs)
	}
	wantTargets := []string{"10.10.0.10:9100", "10.10.0.11:9100"}
	if !reflect.DeepEqual(parsed.ScrapeConfigs[0].StaticConfigs[0].Targets, wantTargets) {
		t.Errorf("targets = %v, want %v in provider order", parsed.ScrapeConfigs[0].StaticConfigs[0].Targets, wantTargets)
	}

	unit := string(unitFile.Content)
	for _, want := range []string{
		"DynamicUser=yes",
		"StateDirectory=prometheus",
		"ExecStart=/opt/prometheus/prometheus --config.file=/etc/prometheus/prometheus.yml --storage.tsdb.path=/var/lib/prometheus --web.listen-address=:9090",
		"Restart=on-failure",
		"WantedBy=multi-user.target",
	} {
		if !strings.Contains(unit, want) {
			t.Errorf("prometheus.service missing %q:\n%s", want, unit)
		}
	}

	var actions []string
	for _, action := range artifacts.Actions {
		switch typed := action.(type) {
		case render.FetchArchive:
			actions = append(actions, typed.Do)
			if typed.Dest != "/opt/prometheus" || typed.StripComponents != 1 || typed.URL == "" || len(typed.SHA256) != 64 {
				t.Errorf("fetch_archive action = %#v", typed)
			}
		case render.SystemdEnable:
			actions = append(actions, typed.Do)
			if typed.Unit != "prometheus.service" {
				t.Errorf("systemd_enable unit = %q", typed.Unit)
			}
		default:
			t.Errorf("unexpected prometheus action %T", action)
		}
	}
	if want := []string{"fetch_archive", "systemd_enable"}; !reflect.DeepEqual(actions, want) {
		t.Errorf("action order = %v, want %v", actions, want)
	}
	if err := render.ValidateActions(render.ActionsDocument{Actions: artifacts.Actions}); err != nil {
		t.Fatalf("ValidateActions() error = %v", err)
	}
}
