package catalog_test

import (
	"reflect"
	"testing"

	"github.com/whoisaliaga/vmforge/internal/catalog"
)

// Pinned from https://github.com/k3s-io/k3s/releases/download/v1.37.4+k3s1/sha256sum-amd64.txt
// (k3s v1.37.4+k3s1, 81,477,794 bytes; downloaded and hashed with sha256sum, the
// binary line matches).
const k3sBinarySHA = "ad6b0a993104a25431e33689048daa021c446e0dbe084da22ab3efe4cea65107"

const k3sBinaryURL = "https://github.com/k3s-io/k3s/releases/download/v1.37.4+k3s1/k3s"

// Measured on a real VM: unauthenticated GET /healthz on 6443 returns HTTP 401.
const k3sHealthzStatus = 401

func TestDefaultCatalogContainsK3sServerRole(t *testing.T) {
	cat, err := catalog.Default()
	if err != nil {
		t.Fatalf("Default() error = %v", err)
	}
	role, ok := cat.Get("k3s-server")
	if !ok {
		t.Fatalf("Default() catalog does not contain k3s-server; names = %v", cat.Names())
	}
	if role.Version != 1 || role.Tier != "curated" || role.Summary == "" {
		t.Fatalf("k3s-server metadata = %#v", role)
	}
	if len(role.Packages) != 0 {
		t.Errorf("k3s-server packages = %v, want none", role.Packages)
	}
	if len(role.Sources) != 1 {
		t.Fatalf("k3s-server sources = %#v, want one pinned file source", role.Sources)
	}
	if source := role.Sources[0]; source.ID != "k3s" || source.Kind != "file" || source.URL != k3sBinaryURL || source.SHA256 != k3sBinarySHA {
		t.Errorf("k3s-server source = %#v, want file %q sha256 %s", source, k3sBinaryURL, k3sBinarySHA)
	}
	wantSecrets := []catalog.Secret{{Name: "cluster_token", Bytes: 32}}
	if !reflect.DeepEqual(role.Secrets, wantSecrets) {
		t.Errorf("k3s-server secrets = %#v, want %#v", role.Secrets, wantSecrets)
	}

	wantExpose := []catalog.Expose{
		{Port: 6443, Proto: "tcp", Name: "api"},
		{Port: 10250, Proto: "tcp", Name: "kubelet"},
		{Port: 8472, Proto: "udp", Name: "flannel"},
	}
	if !reflect.DeepEqual(role.Expose, wantExpose) {
		t.Errorf("k3s-server expose = %#v, want %#v", role.Expose, wantExpose)
	}
	wantProvides := []catalog.Provide{{Name: "k3s-api", Via: "api"}}
	if !reflect.DeepEqual(role.Provides, wantProvides) {
		t.Errorf("k3s-server provides = %#v, want %#v", role.Provides, wantProvides)
	}
	if len(role.Requires) != 0 {
		t.Errorf("k3s-server requires = %v, want none", role.Requires)
	}

	wantActions := []catalog.Action{
		{Do: "fetch_file", Source: "k3s", Dest: "/usr/local/bin/k3s", Mode: "0755"},
		{Do: "write_template", Template: "k3s-server-config.yaml", Dest: "/etc/rancher/k3s/config.yaml", Mode: "0600"},
		{Do: "write_template", Template: "k3s-server.service", Dest: "/etc/systemd/system/k3s.service", Mode: "0644"},
		{Do: "systemd_enable", Unit: "k3s.service"},
	}
	if !reflect.DeepEqual(role.Actions, wantActions) {
		t.Errorf("k3s-server actions = %#v, want %#v", role.Actions, wantActions)
	}

	if len(role.Checks) != 3 {
		t.Fatalf("k3s-server checks = %#v, want systemd_active, tcp_listen and https http_get", role.Checks)
	}
	if !reflect.DeepEqual(role.Checks[0], catalog.Check{Kind: "systemd_active", Unit: "k3s.service"}) {
		t.Errorf("k3s-server checks[0] = %#v", role.Checks[0])
	}
	if !reflect.DeepEqual(role.Checks[1], catalog.Check{Kind: "tcp_listen", Port: 6443}) {
		t.Errorf("k3s-server checks[1] = %#v", role.Checks[1])
	}
	httpCheck := role.Checks[2]
	if httpCheck.Kind != "http_get" || httpCheck.Scheme != "https" || httpCheck.Port != 6443 || httpCheck.Path != "/healthz" {
		t.Errorf("k3s-server checks[2] = %#v, want https port 6443 path /healthz", httpCheck)
	}
	if len(httpCheck.Expect) != 1 || httpCheck.Expect[0] != k3sHealthzStatus {
		t.Errorf("k3s-server http_get expect = %v, want [%d]", httpCheck.Expect, k3sHealthzStatus)
	}
}

func TestDefaultCatalogContainsK3sAgentRole(t *testing.T) {
	cat, err := catalog.Default()
	if err != nil {
		t.Fatalf("Default() error = %v", err)
	}
	role, ok := cat.Get("k3s-agent")
	if !ok {
		t.Fatalf("Default() catalog does not contain k3s-agent; names = %v", cat.Names())
	}
	if role.Version != 1 || role.Tier != "curated" || role.Summary == "" {
		t.Fatalf("k3s-agent metadata = %#v", role)
	}
	if len(role.Packages) != 0 {
		t.Errorf("k3s-agent packages = %v, want none", role.Packages)
	}
	if len(role.Sources) != 1 || role.Sources[0].ID != "k3s" || role.Sources[0].Kind != "file" ||
		role.Sources[0].URL != k3sBinaryURL || role.Sources[0].SHA256 != k3sBinarySHA {
		t.Fatalf("k3s-agent sources = %#v, want the same measured k3s binary pin", role.Sources)
	}
	wantSecrets := []catalog.Secret{{Name: "cluster_token", Bytes: 32}}
	if !reflect.DeepEqual(role.Secrets, wantSecrets) {
		t.Errorf("k3s-agent secrets = %#v, want %#v", role.Secrets, wantSecrets)
	}
	if !reflect.DeepEqual(role.Requires, []string{"k3s-api"}) {
		t.Errorf("k3s-agent requires = %v, want [k3s-api]", role.Requires)
	}
	wantExpose := []catalog.Expose{
		{Port: 10250, Proto: "tcp", Name: "kubelet"},
		{Port: 8472, Proto: "udp", Name: "flannel"},
	}
	if !reflect.DeepEqual(role.Expose, wantExpose) {
		t.Errorf("k3s-agent expose = %#v, want %#v (no 6443 on agents)", role.Expose, wantExpose)
	}
	if len(role.Provides) != 0 {
		t.Errorf("k3s-agent provides = %#v, want none", role.Provides)
	}

	wantActions := []catalog.Action{
		{Do: "fetch_file", Source: "k3s", Dest: "/usr/local/bin/k3s", Mode: "0755"},
		{Do: "write_template", Template: "k3s-agent-config.yaml", Dest: "/etc/rancher/k3s/config.yaml", Mode: "0600"},
		{Do: "write_template", Template: "k3s-agent.service", Dest: "/etc/systemd/system/k3s-agent.service", Mode: "0644"},
		{Do: "systemd_enable", Unit: "k3s-agent.service"},
	}
	if !reflect.DeepEqual(role.Actions, wantActions) {
		t.Errorf("k3s-agent actions = %#v, want %#v", role.Actions, wantActions)
	}
	if len(role.Checks) != 1 || !reflect.DeepEqual(role.Checks[0], catalog.Check{Kind: "systemd_active", Unit: "k3s-agent.service"}) {
		t.Errorf("k3s-agent checks = %#v, want one systemd_active k3s-agent.service", role.Checks)
	}
}
