package pipeline

import (
	"testing"

	"github.com/whoisaliaga/vmforge/internal/verify"
)

func TestVerdictFromChecksCombinesLiveAndAsBuilt(t *testing.T) {
	passed := verify.Check{ID: "pkg.nginx", Expected: "installed", Observed: "installed", Passed: true}
	failed := verify.Check{ID: "pkg.nginx", Expected: "installed", Observed: "not installed", Passed: false}
	tests := []struct {
		name             string
		live             []verify.Check
		asBuilt          []verify.Check
		wantVerified     bool
		wantAsBuiltValid bool
	}{
		{name: "both pass", live: []verify.Check{passed}, asBuilt: []verify.Check{passed}, wantVerified: true, wantAsBuiltValid: true},
		{name: "live fails", live: []verify.Check{failed}, asBuilt: []verify.Check{passed}, wantVerified: false, wantAsBuiltValid: true},
		{name: "as-built fails", live: []verify.Check{passed}, asBuilt: []verify.Check{failed}, wantVerified: false, wantAsBuiltValid: false},
		{name: "both fail", live: []verify.Check{failed}, asBuilt: []verify.Check{failed}, wantVerified: false, wantAsBuiltValid: false},
		{name: "empty checks pass", live: nil, asBuilt: nil, wantVerified: true, wantAsBuiltValid: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			verified, asBuiltVerified := verdictFromChecks(tt.live, tt.asBuilt)
			if verified != tt.wantVerified || asBuiltVerified != tt.wantAsBuiltValid {
				t.Errorf("verdictFromChecks() = (%t, %t), want (%t, %t)", verified, asBuiltVerified, tt.wantVerified, tt.wantAsBuiltValid)
			}
		})
	}
}
