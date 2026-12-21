package pipeline

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/whoisaliaga/vmforge/internal/catalog"
	"github.com/whoisaliaga/vmforge/internal/manifest"
	"github.com/whoisaliaga/vmforge/internal/render"
	"github.com/whoisaliaga/vmforge/internal/spec"
	"github.com/whoisaliaga/vmforge/internal/topology"
	"golang.org/x/crypto/ssh"
)

const secretsRoleA = `role: token-a
version: 1
tier: curated
summary: Token A
params:
  label:
    type: string
    pattern: "^[a-z]+$"
    default: "alpha"
packages: [curl, jq]
actions:
  - do: write_template
    template: token-a.tmpl
    dest: /etc/token-a
    mode: "0600"
secrets:
  - name: shared_token
    bytes: 32
`

const secretsRoleB = `role: token-b
version: 1
tier: curated
summary: Token B
packages: [jq, vim]
actions:
  - do: write_template
    template: token-b.tmpl
    dest: /etc/token-b
    mode: "0600"
secrets:
  - name: shared_token
    bytes: 32
  - name: other_secret
    bytes: 16
`

func secretsTestCatalog(t *testing.T) *catalog.Catalog {
	t.Helper()
	fsys := fstest.MapFS{
		"roles/token-a.yaml": &fstest.MapFile{Data: []byte(secretsRoleA)},
		"roles/token-b.yaml": &fstest.MapFile{Data: []byte(secretsRoleB)},
	}
	cat, err := catalog.Load(fsys)
	if err != nil {
		t.Fatalf("catalog.Load(secrets) error = %v", err)
	}
	return cat
}

func secretsTestTopology() topology.Topology {
	resources := spec.Resources{CPUs: 1, MemoryMB: 512, DiskGB: 5}
	return topology.Topology{
		Name: "ctx",
		Networks: []topology.Network{
			{Name: "lab", Kind: "isolated", CIDR: "10.10.0.0/24"},
		},
		Nodes: []topology.Node{
			{Name: "a", Roles: []topology.RoleRef{{Name: "token-a"}}, Resources: resources, Networks: []string{"lab"}},
			{Name: "b", Roles: []topology.RoleRef{{Name: "token-b"}}, Resources: resources, Networks: []string{"lab"}},
		},
	}
}

func TestRenderedSecretsNeverEnterManifest(t *testing.T) {
	cat := secretsTestCatalog(t)
	top := secretsTestTopology()
	expanded, err := topology.Expand(top, cat)
	if err != nil {
		t.Fatalf("Expand() error = %v", err)
	}
	links, err := topology.Links(expanded, cat)
	if err != nil {
		t.Fatalf("Links() error = %v", err)
	}
	resolvedByNode := make([][]catalog.ResolvedRole, len(expanded))
	var allRoles []catalog.ResolvedRole
	for i, node := range expanded {
		roles, resolveErr := topology.ResolveNodeRoles(node, cat)
		if resolveErr != nil {
			t.Fatalf("ResolveNodeRoles(%s) error = %v", node.Name, resolveErr)
		}
		resolvedByNode[i] = roles
		allRoles = append(allRoles, roles...)
	}
	secrets, err := GenerateSecrets(allRoles)
	if err != nil {
		t.Fatalf("GenerateSecrets() error = %v", err)
	}
	if len(secrets) != 2 {
		t.Fatalf("GenerateSecrets() returned %d secrets, want 2", len(secrets))
	}
	templates := fstest.MapFS{
		"token-a.tmpl": &fstest.MapFile{Data: []byte(`{{ .Params.label }}:{{ index .Secrets "shared_token" }}`)},
		"token-b.tmpl": &fstest.MapFile{Data: []byte(`{{ .Self.Name }}:{{ index .Secrets "shared_token" }}:{{ index .Secrets "other_secret" }}`)},
	}
	artifactsByNode := make(map[string]render.RoleArtifacts, len(expanded))
	for i, node := range expanded {
		artifacts, artifactErr := buildNodeRoleArtifacts(node, resolvedByNode[i], expanded, links, secrets, templates)
		if artifactErr != nil {
			t.Fatalf("buildNodeRoleArtifacts(%s) error = %v", node.Name, artifactErr)
		}
		artifactsByNode[node.Name] = artifacts
	}
	fileA := string(artifactsByNode["a"].Files[0].Content)
	fileB := string(artifactsByNode["b"].Files[0].Content)
	shared := secrets["shared_token"]
	other := secrets["other_secret"]
	if fileA != "alpha:"+shared {
		t.Errorf("node a rendered content = %q, want alpha:%s", fileA, shared)
	}
	if fileB != "b:"+shared+":"+other {
		t.Errorf("node b rendered content = %q, want b:%s:%s", fileB, shared, other)
	}
	if shared == other {
		t.Error("different secret names received the same value")
	}

	entries, err := manifestCatalogEntries(expanded, cat)
	if err != nil {
		t.Fatalf("manifestCatalogEntries() error = %v", err)
	}
	record := manifest.TopologyManifest{
		Version: manifest.TopologyVersion,
		Topology: manifest.TopologySummary{
			Name:     top.Name,
			Nodes:    []string{"a", "b"},
			Networks: []string{"lab"},
			Spec:     top,
			Expanded: expanded,
			Links:    links,
		},
		Catalog: entries,
		Nodes: []manifest.TopologyNodeManifest{{
			Name: "a", Image: "a.qcow2", ImageSHA256: strings.Repeat("a", 64),
		}},
	}
	encoded, err := json.Marshal(record)
	if err != nil {
		t.Fatalf("json.Marshal(manifest) error = %v", err)
	}
	for name, value := range secrets {
		if value == "" {
			t.Fatalf("generated secret %q is empty", name)
		}
		if bytes.Contains(encoded, []byte(value)) {
			t.Errorf("manifest contains the value of secret %q", name)
		}
	}
	for _, name := range []string{"shared_token", "other_secret"} {
		if !bytes.Contains(encoded, []byte(name)) {
			t.Errorf("manifest lacks declared secret name %q", name)
		}
	}
}

func TestOfflineVerifyRenderOptionsNeedNoSecretsOrTemplates(t *testing.T) {
	public, _, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatalf("generate test key: %v", err)
	}
	sshPublic, err := ssh.NewPublicKey(public)
	if err != nil {
		t.Fatalf("encode test key: %v", err)
	}
	key := BuildKey{PublicKey: strings.TrimSpace(string(ssh.MarshalAuthorizedKey(sshPublic)))}
	nics := []render.NIC{{MAC: "52:54:00:aa:00:00", Name: "net0", Address: "10.10.0.10/24"}}
	options := verifySeedOptions(key, "i-test", nics)
	if !options.AccessOnly {
		t.Fatal("verifySeedOptions AccessOnly = false, want true")
	}
	if options.Role != nil {
		t.Fatalf("verifySeedOptions Role = %#v, want nil (no role files or templates)", options.Role)
	}
	input := spec.VMSpec{
		Name:      "hub",
		Base:      spec.SupportedBase,
		Resources: spec.Resources{CPUs: 1, MemoryMB: 512, DiskGB: 5},
		Users:     []spec.User{{Name: "deploy"}},
		Firewall:  spec.Firewall{Default: "deny", Allow: []spec.FirewallRule{{Port: 22, Proto: "tcp"}}},
		Network:   spec.Network{Interfaces: []spec.Interface{{Name: "eth0", Mode: "dhcp"}}},
	}
	seed, err := render.Render(input, options)
	if err != nil {
		t.Fatalf("render.Render(verify options) error = %v", err)
	}
	if bytes.Contains(seed.UserData, []byte("token-a.tmpl")) || bytes.Contains(seed.UserData, []byte("shared_token")) {
		t.Errorf("access-only seed re-rendered role template or secret data:\n%s", seed.UserData)
	}
}

func TestManifestCatalogEntriesIncludeAllNodeRoles(t *testing.T) {
	cat := secretsTestCatalog(t)
	top := secretsTestTopology()
	expanded, err := topology.Expand(top, cat)
	if err != nil {
		t.Fatalf("Expand() error = %v", err)
	}
	entries, err := manifestCatalogEntries(expanded, cat)
	if err != nil {
		t.Fatalf("manifestCatalogEntries() error = %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("manifestCatalogEntries() = %#v, want two roles", entries)
	}
	byRole := map[string][]string{}
	for _, entry := range entries {
		byRole[entry.Role] = entry.Secrets
	}
	if !reflect.DeepEqual(byRole["token-a"], []string{"shared_token"}) {
		t.Errorf("token-a secrets = %v", byRole["token-a"])
	}
	if !reflect.DeepEqual(byRole["token-b"], []string{"shared_token", "other_secret"}) {
		t.Errorf("token-b secrets = %v", byRole["token-b"])
	}
}
