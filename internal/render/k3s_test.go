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

const k3sTestToken = "00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff"

func TestFromRoleK3sServer(t *testing.T) {
	cat, err := catalog.Default()
	if err != nil {
		t.Fatalf("catalog.Default() error = %v", err)
	}
	role, ok := cat.Get("k3s-server")
	if !ok {
		t.Fatalf("k3s-server role missing; names = %v", cat.Names())
	}
	resolved, err := role.Resolve(nil)
	if err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}
	ctx := topology.TemplateContext{
		Self: topology.TemplateSelf{
			Name: "server",
			IPs:  map[string]string{"lab": "10.10.0.10"},
			IP:   "10.10.0.10",
		},
		Providers: map[string][]topology.TemplateProvider{},
		Secrets:   map[string]string{"cluster_token": k3sTestToken},
	}
	artifacts, err := render.FromRole(resolved, render.TemplateFS(), ctx)
	if err != nil {
		t.Fatalf("FromRole() error = %v", err)
	}
	if len(artifacts.Packages) != 0 {
		t.Errorf("packages = %v, want none", artifacts.Packages)
	}

	files := make(map[string]render.File, len(artifacts.Files))
	for _, file := range artifacts.Files {
		files[file.Path] = file
	}
	configFile, ok := files["/etc/rancher/k3s/config.yaml"]
	if !ok || configFile.Mode != "0600" {
		t.Fatalf("server config file = %#v (present %t), want mode 0600", configFile, ok)
	}
	unitFile, ok := files["/etc/systemd/system/k3s.service"]
	if !ok || unitFile.Mode != "0644" {
		t.Fatalf("server unit file = %#v (present %t), want /etc/systemd/system/k3s.service mode 0644", unitFile, ok)
	}

	var parsed struct {
		Token               string   `yaml:"token"`
		NodeIP              string   `yaml:"node-ip"`
		TLSSAN              []string `yaml:"tls-san"`
		WriteKubeconfigMode string   `yaml:"write-kubeconfig-mode"`
		Disable             []string `yaml:"disable"`
	}
	if err := yaml.Unmarshal(configFile.Content, &parsed); err != nil {
		t.Fatalf("k3s server config is not valid YAML: %v\n%s", err, configFile.Content)
	}
	if parsed.Token != k3sTestToken {
		t.Errorf("token = %q, want the shared cluster_token secret", parsed.Token)
	}
	if parsed.NodeIP != "10.10.0.10" {
		t.Errorf("node-ip = %q, want 10.10.0.10", parsed.NodeIP)
	}
	if !reflect.DeepEqual(parsed.TLSSAN, []string{"10.10.0.10"}) {
		t.Errorf("tls-san = %v, want [10.10.0.10]", parsed.TLSSAN)
	}
	if parsed.WriteKubeconfigMode != "0600" {
		t.Errorf("write-kubeconfig-mode = %q, want 0600", parsed.WriteKubeconfigMode)
	}
	wantDisable := []string{"traefik", "servicelb"}
	if !reflect.DeepEqual(parsed.Disable, wantDisable) {
		t.Errorf("disable = %v, want %v", parsed.Disable, wantDisable)
	}

	unit := string(unitFile.Content)
	for _, want := range []string{
		"Type=notify",
		"ExecStart=/usr/local/bin/k3s server",
		"Restart=always",
		"LimitNOFILE=",
		"WantedBy=multi-user.target",
	} {
		if !strings.Contains(unit, want) {
			t.Errorf("k3s.service missing %q:\n%s", want, unit)
		}
	}

	var actions []string
	for _, action := range artifacts.Actions {
		switch typed := action.(type) {
		case render.FetchFile:
			actions = append(actions, typed.Do)
			if typed.Dest != "/usr/local/bin/k3s" || typed.Mode != "0755" || typed.URL == "" || len(typed.SHA256) != 64 {
				t.Errorf("fetch_file action = %#v", typed)
			}
		case render.SystemdEnable:
			actions = append(actions, typed.Do)
			if typed.Unit != "k3s.service" {
				t.Errorf("systemd_enable unit = %q", typed.Unit)
			}
		default:
			t.Errorf("unexpected k3s-server action %T", action)
		}
	}
	if want := []string{"fetch_file", "systemd_enable"}; !reflect.DeepEqual(actions, want) {
		t.Errorf("action order = %v, want %v", actions, want)
	}
	if err := render.ValidateActions(render.ActionsDocument{Actions: artifacts.Actions}); err != nil {
		t.Fatalf("ValidateActions() error = %v", err)
	}
}

func TestFromRoleK3sAgentUsesFirstProvider(t *testing.T) {
	cat, err := catalog.Default()
	if err != nil {
		t.Fatalf("catalog.Default() error = %v", err)
	}
	role, ok := cat.Get("k3s-agent")
	if !ok {
		t.Fatalf("k3s-agent role missing; names = %v", cat.Names())
	}
	resolved, err := role.Resolve(nil)
	if err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}
	ctx := topology.TemplateContext{
		Self: topology.TemplateSelf{
			Name: "agent-1",
			IPs:  map[string]string{"lab": "10.10.0.11"},
			IP:   "10.10.0.11",
		},
		Providers: map[string][]topology.TemplateProvider{
			"k3s-api": {
				{Name: "server", IP: "10.10.0.10", Port: 6443, Proto: "tcp"},
				{Name: "server-2", IP: "10.10.0.20", Port: 6443, Proto: "tcp"},
			},
		},
		Secrets: map[string]string{"cluster_token": k3sTestToken},
	}
	artifacts, err := render.FromRole(resolved, render.TemplateFS(), ctx)
	if err != nil {
		t.Fatalf("FromRole() error = %v", err)
	}
	if len(artifacts.Packages) != 0 {
		t.Errorf("packages = %v, want none", artifacts.Packages)
	}

	files := make(map[string]render.File, len(artifacts.Files))
	for _, file := range artifacts.Files {
		files[file.Path] = file
	}
	configFile, ok := files["/etc/rancher/k3s/config.yaml"]
	if !ok || configFile.Mode != "0600" {
		t.Fatalf("agent config file = %#v (present %t), want mode 0600", configFile, ok)
	}
	unitFile, ok := files["/etc/systemd/system/k3s-agent.service"]
	if !ok || unitFile.Mode != "0644" {
		t.Fatalf("agent unit file = %#v (present %t), want /etc/systemd/system/k3s-agent.service mode 0644", unitFile, ok)
	}

	var parsed struct {
		Server string `yaml:"server"`
		Token  string `yaml:"token"`
	}
	if err := yaml.Unmarshal(configFile.Content, &parsed); err != nil {
		t.Fatalf("k3s agent config is not valid YAML: %v\n%s", err, configFile.Content)
	}
	if parsed.Server != "https://10.10.0.10:6443" {
		t.Errorf("server = %q, want https://10.10.0.10:6443 from the first k3s-api provider", parsed.Server)
	}
	if parsed.Token != k3sTestToken {
		t.Errorf("token = %q, want the shared cluster_token secret", parsed.Token)
	}

	unit := string(unitFile.Content)
	for _, want := range []string{
		"ExecStart=/usr/local/bin/k3s agent",
		"Restart=always",
		"LimitNOFILE=",
		"WantedBy=multi-user.target",
	} {
		if !strings.Contains(unit, want) {
			t.Errorf("k3s-agent.service missing %q:\n%s", want, unit)
		}
	}

	var actions []string
	for _, action := range artifacts.Actions {
		switch typed := action.(type) {
		case render.FetchFile:
			actions = append(actions, typed.Do)
			if typed.Dest != "/usr/local/bin/k3s" || typed.Mode != "0755" || typed.URL == "" || len(typed.SHA256) != 64 {
				t.Errorf("fetch_file action = %#v", typed)
			}
		case render.SystemdEnable:
			actions = append(actions, typed.Do)
			if typed.Unit != "k3s-agent.service" {
				t.Errorf("systemd_enable unit = %q", typed.Unit)
			}
		default:
			t.Errorf("unexpected k3s-agent action %T", action)
		}
	}
	if want := []string{"fetch_file", "systemd_enable"}; !reflect.DeepEqual(actions, want) {
		t.Errorf("action order = %v, want %v", actions, want)
	}
}
