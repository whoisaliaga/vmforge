package catalog_test

import (
	"reflect"
	"strings"
	"testing"

	"github.com/whoisaliaga/vmforge/internal/catalog"
)

func TestLoadRoleSecrets(t *testing.T) {
	yaml := validRoleYAML + "secrets:\n  - name: cluster-token\n    bytes: 32\n  - name: api-key\n    bytes: 16\n"
	cat, err := loadRole(t, yaml)
	if err != nil {
		t.Fatalf("Load() role with secrets error = %v", err)
	}
	role, ok := cat.Get("sample-role")
	if !ok {
		t.Fatal("Get(sample-role) failed")
	}
	want := []catalog.Secret{
		{Name: "cluster-token", Bytes: 32},
		{Name: "api-key", Bytes: 16},
	}
	if !reflect.DeepEqual(role.Secrets, want) {
		t.Fatalf("role.Secrets = %#v, want %#v", role.Secrets, want)
	}
	if got := role.SecretNames(); !reflect.DeepEqual(got, []string{"cluster-token", "api-key"}) {
		t.Fatalf("SecretNames() = %v, want declared order", got)
	}
}

func TestLoadRoleSecretValidation(t *testing.T) {
	tests := []struct {
		name        string
		secrets     string
		wantField   string
		wantMessage string
	}{
		{
			name:        "bad name",
			secrets:     "secrets:\n  - name: Bad_Name\n    bytes: 32\n",
			wantField:   "secrets[0].name",
			wantMessage: "must match",
		},
		{
			name:        "bytes too small",
			secrets:     "secrets:\n  - name: token\n    bytes: 15\n",
			wantField:   "secrets[0].bytes",
			wantMessage: "between 16 and 64",
		},
		{
			name:        "bytes too large",
			secrets:     "secrets:\n  - name: token\n    bytes: 65\n",
			wantField:   "secrets[0].bytes",
			wantMessage: "between 16 and 64",
		},
		{
			name:        "duplicate names",
			secrets:     "secrets:\n  - name: token\n    bytes: 32\n  - name: token\n    bytes: 16\n",
			wantField:   "secrets[1].name",
			wantMessage: "duplicated",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := loadRole(t, validRoleYAML+tt.secrets)
			if err == nil {
				t.Fatal("Load() accepted an invalid secret declaration")
			}
			if !strings.Contains(err.Error(), tt.wantField) || !strings.Contains(err.Error(), tt.wantMessage) {
				t.Fatalf("Load() error = %v, want field %q and message %q", err, tt.wantField, tt.wantMessage)
			}
		})
	}
}

func baseResolved(role string) catalog.ResolvedRole {
	return catalog.ResolvedRole{
		Role: catalog.Role{
			Role:    role,
			Version: 1,
			Tier:    catalog.TierCurated,
			Summary: role,
		},
		Params: map[string]any{},
	}
}

func TestMergeRolesCombinesAndDedupes(t *testing.T) {
	first := baseResolved("first")
	first.Role.Packages = []string{"curl", "jq"}
	first.Role.Actions = []catalog.Action{
		{Do: "systemd_enable", Unit: "one.service"},
		{Do: "write_template", Template: "one.tmpl", Dest: "/etc/one.conf"},
	}
	first.Role.Expose = []catalog.Expose{{Port: 9100, Proto: "tcp", Name: "metrics"}}
	first.Role.Provides = []catalog.Provide{{Name: "metrics-endpoint", Via: "metrics"}}
	first.Role.Requires = []string{"database"}
	first.Role.Checks = []catalog.Check{{Kind: "tcp_listen", Port: 9100}}
	first.Role.Secrets = []catalog.Secret{{Name: "shared", Bytes: 32}}

	second := baseResolved("second")
	second.Role.Packages = []string{"jq", "vim"}
	second.Role.Actions = []catalog.Action{
		{Do: "write_template", Template: "two.tmpl", Dest: "/etc/two.conf"},
		{Do: "systemd_enable", Unit: "two.service"},
	}
	second.Role.Expose = []catalog.Expose{
		{Port: 9100, Proto: "tcp", Name: "metrics"},
		{Port: 9200, Proto: "tcp", Name: "api"},
	}
	second.Role.Provides = []catalog.Provide{{Name: "api", Via: "api"}}
	second.Role.Requires = []string{"database", "cache"}
	second.Role.Checks = []catalog.Check{{Kind: "http_get", Port: 9200, Path: "/", Expect: []int{200}}}
	second.Role.Secrets = []catalog.Secret{{Name: "shared", Bytes: 32}, {Name: "own", Bytes: 16}}

	merged, err := catalog.MergeRoles([]catalog.ResolvedRole{first, second})
	if err != nil {
		t.Fatalf("MergeRoles() error = %v", err)
	}
	if !reflect.DeepEqual(merged.Role.Packages, []string{"curl", "jq", "vim"}) {
		t.Errorf("packages = %v, want deduped stable order", merged.Role.Packages)
	}
	wantActions := append(append([]catalog.Action(nil), first.Role.Actions...), second.Role.Actions...)
	if !reflect.DeepEqual(merged.Role.Actions, wantActions) {
		t.Errorf("actions = %#v, want concatenated in role order", merged.Role.Actions)
	}
	wantExpose := []catalog.Expose{
		{Port: 9100, Proto: "tcp", Name: "metrics"},
		{Port: 9200, Proto: "tcp", Name: "api"},
	}
	if !reflect.DeepEqual(merged.Role.Expose, wantExpose) {
		t.Errorf("expose = %#v, want union %#v", merged.Role.Expose, wantExpose)
	}
	wantProvides := []catalog.Provide{{Name: "metrics-endpoint", Via: "metrics"}, {Name: "api", Via: "api"}}
	if !reflect.DeepEqual(merged.Role.Provides, wantProvides) {
		t.Errorf("provides = %#v, want %#v", merged.Role.Provides, wantProvides)
	}
	if !reflect.DeepEqual(merged.Role.Requires, []string{"database", "cache"}) {
		t.Errorf("requires = %v, want union in stable order", merged.Role.Requires)
	}
	if len(merged.Role.Checks) != 2 {
		t.Errorf("checks = %#v, want union of both roles", merged.Role.Checks)
	}
	wantSecrets := []catalog.Secret{{Name: "shared", Bytes: 32}, {Name: "own", Bytes: 16}}
	if !reflect.DeepEqual(merged.Role.Secrets, wantSecrets) {
		t.Errorf("secrets = %#v, want deduped union %#v", merged.Role.Secrets, wantSecrets)
	}
}

func TestMergeRolesRejectsConflicts(t *testing.T) {
	tests := []struct {
		name    string
		mutate  func(first, second *catalog.ResolvedRole)
		wantSub []string
	}{
		{
			name: "same file dest",
			mutate: func(first, second *catalog.ResolvedRole) {
				first.Role.Actions = []catalog.Action{{Do: "write_template", Template: "a.tmpl", Dest: "/etc/shared.conf"}}
				second.Role.Actions = []catalog.Action{{Do: "write_template", Template: "b.tmpl", Dest: "/etc/shared.conf"}}
			},
			wantSub: []string{"first", "second", "/etc/shared.conf"},
		},
		{
			name: "same unit enabled with different config",
			mutate: func(first, second *catalog.ResolvedRole) {
				first.Role.Actions = []catalog.Action{{Do: "systemd_enable", Unit: "app.service"}}
				second.Role.Actions = []catalog.Action{{Do: "systemd_enable", Unit: "app.service", Source: "different"}}
			},
			wantSub: []string{"first", "second", "app.service"},
		},
		{
			name: "same port proto different expose names",
			mutate: func(first, second *catalog.ResolvedRole) {
				first.Role.Expose = []catalog.Expose{{Port: 9100, Proto: "tcp", Name: "metrics"}}
				second.Role.Expose = []catalog.Expose{{Port: 9100, Proto: "tcp", Name: "node-metrics"}}
			},
			wantSub: []string{"first", "second", "9100"},
		},
		{
			name: "duplicate provide capability",
			mutate: func(first, second *catalog.ResolvedRole) {
				first.Role.Provides = []catalog.Provide{{Name: "metrics-endpoint", Via: "metrics"}}
				second.Role.Provides = []catalog.Provide{{Name: "metrics-endpoint", Via: "metrics"}}
			},
			wantSub: []string{"first", "second", "metrics-endpoint"},
		},
		{
			name: "same secret name with different byte lengths",
			mutate: func(first, second *catalog.ResolvedRole) {
				first.Role.Secrets = []catalog.Secret{{Name: "token", Bytes: 32}}
				second.Role.Secrets = []catalog.Secret{{Name: "token", Bytes: 16}}
			},
			wantSub: []string{"first", "second", "token"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			first := baseResolved("first")
			second := baseResolved("second")
			tt.mutate(&first, &second)
			_, err := catalog.MergeRoles([]catalog.ResolvedRole{first, second})
			if err == nil {
				t.Fatal("MergeRoles() accepted a conflicting role pair")
			}
			for _, fragment := range tt.wantSub {
				if !strings.Contains(err.Error(), fragment) {
					t.Errorf("MergeRoles() error = %v, want fragment %q", err, fragment)
				}
			}
		})
	}
}
