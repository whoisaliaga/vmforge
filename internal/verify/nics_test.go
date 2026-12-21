package verify

import (
	"context"
	"strings"
	"testing"

	"github.com/whoisaliaga/vmforge/internal/spec"
)

func TestEvaluateTopologyNICAddressChecks(t *testing.T) {
	tests := []struct {
		name     string
		extra    map[string]string
		wantID   string
		wantPass bool
		observed string
	}{
		{
			name: "interface exists with assigned address",
			extra: map[string]string{
				"ip -j link": `[{"ifname":"net0","operstate":"UP","flags":["UP"]}]`,
				"ip -j addr": `[{"ifname":"net0","addr_info":[{"local":"10.10.0.10","prefixlen":24}]}]`,
			},
			wantID:   "node-1/net.net0.addr",
			wantPass: true,
			observed: "10.10.0.10/24",
		},
		{
			name: "interface has a different address",
			extra: map[string]string{
				"ip -j link": `[{"ifname":"net0","operstate":"UP","flags":["UP"]}]`,
				"ip -j addr": `[{"ifname":"net0","addr_info":[{"local":"10.10.0.11","prefixlen":24}]}]`,
			},
			wantID:   "node-1/net.net0.addr",
			wantPass: false,
			observed: "10.10.0.11/24",
		},
		{
			name: "interface is missing",
			extra: map[string]string{
				"ip -j link": `[]`,
				"ip -j addr": `[]`,
			},
			wantID:   "node-1/net.net0.addr",
			wantPass: false,
			observed: "interface does not exist",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			prober := newTopologyProber(tt.extra)
			node := NodeInput{
				Name: "node-1",
				Spec: spec.VMSpec{},
				NICs: []NICExpect{{Name: "net0", Address: "10.10.0.10/24"}},
			}
			checks, err := EvaluateTopology(context.Background(), []NodeInput{node}, map[string]Prober{"node-1": prober}, nil, nil)
			if err != nil {
				t.Fatalf("EvaluateTopology() error = %v", err)
			}
			check := findCheck(t, checks, tt.wantID)
			if check.Kind != "network" {
				t.Errorf("%s Kind = %q, want network", tt.wantID, check.Kind)
			}
			if !strings.Contains(check.Expected, "10.10.0.10/24") {
				t.Errorf("%s Expected = %q, want assigned address", tt.wantID, check.Expected)
			}
			if check.Passed != tt.wantPass {
				t.Fatalf("%s Passed = %v, want %v (expected %q observed %q)", tt.wantID, check.Passed, tt.wantPass, check.Expected, check.Observed)
			}
			if check.Observed != tt.observed {
				t.Errorf("%s Observed = %q, want %q", tt.wantID, check.Observed, tt.observed)
			}
		})
	}
}

func TestEvaluateTopologyRejectsInvalidNICExpectationsBeforeAnyCommand(t *testing.T) {
	tests := []struct {
		name      string
		nics      []NICExpect
		wantError string
	}{
		{name: "empty name", nics: []NICExpect{{Name: "", Address: "10.10.0.10/24"}}, wantError: "name"},
		{name: "name starts with digit", nics: []NICExpect{{Name: "1net", Address: "10.10.0.10/24"}}, wantError: "name"},
		{name: "name too long", nics: []NICExpect{{Name: "net01234567890123", Address: "10.10.0.10/24"}}, wantError: "name"},
		{name: "duplicate name", nics: []NICExpect{
			{Name: "net0", Address: "10.10.0.10/24"},
			{Name: "net0", Address: "10.10.0.11/24"},
		}, wantError: "duplicated"},
		{name: "address without prefix", nics: []NICExpect{{Name: "net0", Address: "10.10.0.10"}}, wantError: "address"},
		{name: "IPv6 address", nics: []NICExpect{{Name: "net0", Address: "fd00::10/64"}}, wantError: "IPv4"},
		{name: "invalid address", nics: []NICExpect{{Name: "net0", Address: "10.10.0.999/24"}}, wantError: "address"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			prober := newTopologyProber(nil)
			node := NodeInput{Name: "node-1", Spec: spec.VMSpec{}, NICs: tt.nics}
			_, err := EvaluateTopology(context.Background(), []NodeInput{node}, map[string]Prober{"node-1": prober}, nil, nil)
			if err == nil {
				t.Fatal("EvaluateTopology() succeeded, want validation error")
			}
			if !strings.Contains(err.Error(), tt.wantError) {
				t.Fatalf("EvaluateTopology() error = %v, want message containing %q", err, tt.wantError)
			}
			if len(prober.commands) != 0 {
				t.Fatalf("commands ran before rejection: %#v", prober.commands)
			}
		})
	}
}
