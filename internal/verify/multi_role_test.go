package verify

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/whoisaliaga/vmforge/internal/catalog"
	"github.com/whoisaliaga/vmforge/internal/spec"
)

func TestEvaluateTopologyRunsChecksForEveryResolvedRole(t *testing.T) {
	first := roleWithChecks("first",
		catalog.Check{Kind: "systemd_active", Unit: "first.service"},
	)
	second := roleWithChecks("second",
		catalog.Check{Kind: "tcp_listen", Port: 9200},
		catalog.Check{Kind: "systemd_active", Unit: "second.service"},
	)
	prober := newTopologyProber(map[string]string{
		"ss -tln":                            ssHeader + "LISTEN 0 128 0.0.0.0:9200 0.0.0.0:*\n",
		"systemctl is-active first.service":  "active\n",
		"systemctl is-active second.service": "active\n",
	})
	node := NodeInput{
		Name:  "hub",
		Spec:  spec.VMSpec{Firewall: spec.Firewall{Allow: []spec.FirewallRule{{Port: 9200, Proto: "tcp"}}}},
		Roles: []catalog.ResolvedRole{first, second},
	}
	checks, err := EvaluateTopology(context.Background(), []NodeInput{node}, map[string]Prober{"hub": prober}, nil, nil)
	if err != nil {
		t.Fatalf("EvaluateTopology() error = %v", err)
	}
	wantIDs := []string{
		"hub/role.first.systemd.first.service",
		"hub/role.second.listen.9200",
		"hub/role.second.systemd.second.service",
	}
	for _, id := range wantIDs {
		check := findCheck(t, checks, id)
		if !check.Passed {
			t.Errorf("%s failed: expected %q observed %q", id, check.Expected, check.Observed)
		}
	}
	wantCommands := []string{
		"systemctl is-active first.service",
		"systemctl is-active second.service",
	}
	for _, command := range wantCommands {
		found := false
		for _, got := range prober.commands {
			if got == command {
				found = true
			}
		}
		if !found {
			t.Errorf("commands = %#v, want %q", prober.commands, command)
		}
	}
}

func TestEvaluateTopologyValidatesEveryRoleBeforeRunningCommands(t *testing.T) {
	valid := roleWithChecks("first", catalog.Check{Kind: "systemd_active", Unit: "first.service"})
	invalid := roleWithChecks("bad", catalog.Check{Kind: "systemd_active", Unit: "-x.service"})
	prober := newTopologyProber(nil)
	node := NodeInput{
		Name:  "hub",
		Spec:  spec.VMSpec{},
		Roles: []catalog.ResolvedRole{valid, invalid},
	}
	_, err := EvaluateTopology(context.Background(), []NodeInput{node}, map[string]Prober{"hub": prober}, nil, nil)
	if err == nil {
		t.Fatal("EvaluateTopology() accepted an invalid check in the second role")
	}
	for _, fragment := range []string{"hub", "bad", "checks[0]", "-x.service"} {
		if !strings.Contains(err.Error(), fragment) {
			t.Errorf("EvaluateTopology() error = %v, want fragment %q", err, fragment)
		}
	}
	if len(prober.commands) != 0 {
		t.Errorf("commands = %#v, want none before validation passes", prober.commands)
	}
}

func TestEvaluateTopologyPrefersResolvedRolesOverCompatibilityRole(t *testing.T) {
	legacy := roleWithChecks("legacy", catalog.Check{Kind: "systemd_active", Unit: "legacy.service"})
	first := roleWithChecks("first", catalog.Check{Kind: "systemd_active", Unit: "first.service"})
	prober := newTopologyProber(map[string]string{
		"systemctl is-active first.service": "active\n",
	})
	node := NodeInput{
		Name:  "hub",
		Spec:  spec.VMSpec{},
		Role:  legacy,
		Roles: []catalog.ResolvedRole{first},
	}
	checks, err := EvaluateTopology(context.Background(), []NodeInput{node}, map[string]Prober{"hub": prober}, nil, nil)
	if err != nil {
		t.Fatalf("EvaluateTopology() error = %v", err)
	}
	gotRoleIDs := make([]string, 0)
	for _, check := range checks {
		if strings.Contains(check.ID, "/role.") {
			gotRoleIDs = append(gotRoleIDs, check.ID)
		}
	}
	want := []string{"hub/role.first.systemd.first.service"}
	if !reflect.DeepEqual(gotRoleIDs, want) {
		t.Fatalf("role check IDs = %v, want %v", gotRoleIDs, want)
	}
}
