package manifest_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/whoisaliaga/vmforge/internal/manifest"
	"github.com/whoisaliaga/vmforge/internal/verify"
)

// A failed as-built verdict must be written explicitly. If a false value were
// omitted, a reader could not tell "the delivered image failed" from "the
// as-built boot never ran" (legacy manifests).
func TestAsBuiltFalseVerdictIsWrittenExplicitly(t *testing.T) {
	failed := []verify.Check{{ID: "pkg.nginx", Kind: "package", Passed: false}}

	v1, err := json.Marshal(manifest.Manifest{AsBuiltChecks: failed, AsBuiltVerified: false})
	if err != nil {
		t.Fatalf("marshal v1 manifest: %v", err)
	}
	if !strings.Contains(string(v1), `"as_built_verified":false`) {
		t.Errorf("v1 manifest JSON omits a false as-built verdict: %s", v1)
	}

	v2, err := json.Marshal(manifest.TopologyManifest{AsBuiltChecks: failed, AsBuiltVerified: false})
	if err != nil {
		t.Fatalf("marshal topology manifest: %v", err)
	}
	if !strings.Contains(string(v2), `"as_built_verified":false`) {
		t.Errorf("topology manifest JSON omits a false as-built verdict: %s", v2)
	}
}
