package pipeline_test

import (
	"encoding/hex"
	"reflect"
	"strings"
	"testing"

	"github.com/whoisaliaga/vmforge/internal/catalog"
	"github.com/whoisaliaga/vmforge/internal/pipeline"
	"github.com/whoisaliaga/vmforge/internal/policy"
	"github.com/whoisaliaga/vmforge/internal/spec"
	"github.com/whoisaliaga/vmforge/internal/topology"
)

func TestGenerateSecretsSharedByNameAndFreshPerBuild(t *testing.T) {
	roles := []catalog.ResolvedRole{
		{
			Role: catalog.Role{
				Role:    "a",
				Secrets: []catalog.Secret{{Name: "shared_token", Bytes: 32}, {Name: "first_secret", Bytes: 16}},
			},
			Params: map[string]any{},
		},
		{
			Role: catalog.Role{
				Role:    "b",
				Secrets: []catalog.Secret{{Name: "shared_token", Bytes: 32}, {Name: "second_secret", Bytes: 16}},
			},
			Params: map[string]any{},
		},
	}
	first, err := pipeline.GenerateSecrets(roles)
	if err != nil {
		t.Fatalf("GenerateSecrets() error = %v", err)
	}
	if len(first) != 3 {
		t.Fatalf("GenerateSecrets() keys = %v, want three distinct names", first)
	}
	for name, value := range first {
		decoded, decodeErr := hex.DecodeString(value)
		if decodeErr != nil {
			t.Errorf("secret %q is not hex: %v", name, decodeErr)
		}
		wantBytes := 32
		if name != "shared_token" {
			wantBytes = 16
		}
		if len(decoded) != wantBytes {
			t.Errorf("secret %q decodes to %d bytes, want %d", name, len(decoded), wantBytes)
		}
	}
	if first["shared_token"] == first["first_secret"] || first["first_secret"] == first["second_secret"] {
		t.Error("different secret names received the same value")
	}

	nodes := []topology.ExpandedNode{
		{Name: "a", Roles: []string{"a"}, Networks: []topology.Attachment{{Network: "lab", IP: "10.10.0.10"}}},
		{Name: "b", Roles: []string{"b"}, Networks: []topology.Attachment{{Network: "lab", IP: "10.10.0.11"}}},
	}
	ctxA := topology.BuildTemplateContext(nodes[0], roles[0], nodes, nil, first)
	ctxB := topology.BuildTemplateContext(nodes[1], roles[1], nodes, nil, first)
	if ctxA.Secrets["shared_token"] != ctxB.Secrets["shared_token"] {
		t.Errorf("same secret name differs across nodes: %q vs %q", ctxA.Secrets["shared_token"], ctxB.Secrets["shared_token"])
	}
	if ctxA.Secrets["first_secret"] == ctxB.Secrets["second_secret"] {
		t.Error("different secret names produced the same value across nodes")
	}

	second, err := pipeline.GenerateSecrets(roles)
	if err != nil {
		t.Fatalf("second GenerateSecrets() error = %v", err)
	}
	for name := range first {
		if second[name] == first[name] {
			t.Errorf("secret %q was identical across two builds", name)
		}
	}

	conflicting := []catalog.ResolvedRole{{
		Role: catalog.Role{Role: "a", Secrets: []catalog.Secret{{Name: "token", Bytes: 32}}},
	}, {
		Role: catalog.Role{Role: "b", Secrets: []catalog.Secret{{Name: "token", Bytes: 16}}},
	}}
	if _, err := pipeline.GenerateSecrets(conflicting); err == nil {
		t.Fatal("GenerateSecrets() accepted the same secret name with different byte lengths")
	}
}

func TestEffectiveVMSpecMergesMultipleRoles(t *testing.T) {
	resolvedA := catalog.ResolvedRole{
		Role: catalog.Role{
			Role:     "a",
			Version:  1,
			Tier:     catalog.TierCurated,
			Summary:  "A",
			Packages: []string{"curl", "jq"},
			Actions: []catalog.Action{
				{Do: "systemd_enable", Unit: "alpha.service"},
				{Do: "fetch_archive", Source: "archive", Dest: "/opt/a"},
			},
			Expose: []catalog.Expose{{Port: 9100, Proto: "tcp", Name: "metrics"}},
		},
		Params: map[string]any{},
	}
	resolvedB := catalog.ResolvedRole{
		Role: catalog.Role{
			Role:     "b",
			Version:  1,
			Tier:     catalog.TierCurated,
			Summary:  "B",
			Packages: []string{"jq", "vim"},
			Actions: []catalog.Action{
				{Do: "systemd_enable", Unit: "beta.service"},
				{Do: "write_template", Template: "b.tmpl", Dest: "/etc/b.conf"},
			},
			Expose: []catalog.Expose{
				{Port: 9100, Proto: "tcp", Name: "metrics"},
				{Port: 8443, Proto: "tcp", Name: "https"},
			},
		},
		Params: map[string]any{},
	}
	node := topology.ExpandedNode{
		Name:       "hub",
		Role:       "a",
		Roles:      []string{"a", "b"},
		RoleParams: map[string]map[string]any{"a": {}, "b": {}},
		Resources:  spec.Resources{CPUs: 2, MemoryMB: 1024, DiskGB: 8},
	}
	got, err := pipeline.EffectiveVMSpec(node, resolvedA, resolvedB)
	if err != nil {
		t.Fatalf("EffectiveVMSpec() error = %v", err)
	}
	if !reflect.DeepEqual(got.Packages, []string{"curl", "jq", "vim"}) {
		t.Errorf("packages = %v, want deduped stable role order", got.Packages)
	}
	if !reflect.DeepEqual(got.Services, []string{"alpha", "beta"}) {
		t.Errorf("services = %v, want both enabled units", got.Services)
	}
	wantAllow := []spec.FirewallRule{
		{Port: 22, Proto: "tcp"},
		{Port: 9100, Proto: "tcp"},
		{Port: 8443, Proto: "tcp"},
	}
	if !reflect.DeepEqual(got.Firewall.Allow, wantAllow) {
		t.Errorf("firewall allow = %#v, want %#v", got.Firewall.Allow, wantAllow)
	}
	if errs := spec.Validate(got); len(errs) != 0 {
		t.Errorf("effective spec failed spec.Validate: %v", errs)
	}
	if violations := policy.Default().Check(got); len(violations) != 0 {
		t.Errorf("effective spec failed policy check: %v", violations)
	}

	conflictA := resolvedA
	conflictA.Role.Actions = []catalog.Action{{Do: "write_template", Template: "a.tmpl", Dest: "/etc/shared.conf"}}
	conflictB := resolvedB
	conflictB.Role.Actions = []catalog.Action{{Do: "write_template", Template: "b.tmpl", Dest: "/etc/shared.conf"}}
	_, err = pipeline.EffectiveVMSpec(node, conflictA, conflictB)
	if err == nil {
		t.Fatal("EffectiveVMSpec() accepted roles writing the same file dest")
	}
	for _, fragment := range []string{"a", "b", "/etc/shared.conf"} {
		if !strings.Contains(err.Error(), fragment) {
			t.Errorf("EffectiveVMSpec() error = %v, want fragment %q", err, fragment)
		}
	}
}
