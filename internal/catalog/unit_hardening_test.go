package catalog_test

import (
	"strings"
	"testing"
)

// TestUnitRegexRejectsLeadingPunctuation guards against argument injection
// into systemctl is-active/enable through a leading '-' or '.' in a unit name.
func TestUnitRegexRejectsLeadingPunctuation(t *testing.T) {
	tests := []struct {
		name      string
		mutate    func(*testing.T, string) string
		wantField string
	}{
		{
			name: "action unit leading hyphen",
			mutate: func(t *testing.T, y string) string {
				return replaceOnce(t, y, "unit: app.service", "unit: -x.service")
			},
			wantField: "actions[2].unit",
		},
		{
			name: "action unit leading dashes",
			mutate: func(t *testing.T, y string) string {
				return replaceOnce(t, y, "unit: app.service", "unit: --now.service")
			},
			wantField: "actions[2].unit",
		},
		{
			name: "check unit leading hyphen",
			mutate: func(t *testing.T, y string) string {
				return replaceOnce(t, y, "  - kind: systemd_active\n    unit: app.service", "  - kind: systemd_active\n    unit: -x.service")
			},
			wantField: "checks[0].unit",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := loadRole(t, tt.mutate(t, validRoleYAML))
			if err == nil {
				t.Fatal("Load() accepted a systemd unit with a non-alphanumeric first character")
			}
			if !strings.Contains(err.Error(), tt.wantField) || !strings.Contains(err.Error(), "must match") {
				t.Fatalf("Load() error = %v, want field %q and must match message", err, tt.wantField)
			}
		})
	}
}
