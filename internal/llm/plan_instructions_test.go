package llm

import (
	"strings"
	"testing"
)

// A VM spec can only install packages with their default configuration. The
// planner must be told so, otherwise requests that need TLS, virtual hosts or
// application code are submitted as specs that no correction can ever satisfy
// and the retries are wasted (measured with nginx plus a firewall on port 443).
func TestPlanInstructionsSendUnreachableConfigurationToUnsupported(t *testing.T) {
	for _, want := range []string{"default configuration", "TLS", "report_unsupported"} {
		if !strings.Contains(planSystemInstructions, want) {
			t.Errorf("planSystemInstructions does not mention %q", want)
		}
	}
}
