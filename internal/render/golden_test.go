package render_test

import (
	"crypto/sha256"
	"encoding/hex"
	"testing"

	"github.com/judainho/vmforge/internal/render"
)

// TestRenderV1ByteIdentical pins the exact v1 seed output so multi-NIC and role
// support cannot change the bytes rendered when ExtraNICs and Role are empty.
// The user-data hash includes the embedded actions interpreter, whose unit regex
// was hardened in V8b to reject leading punctuation and which gained fetch_file,
// selfsigned_cert and systemd_restart in V10a-1.
func TestRenderV1ByteIdentical(t *testing.T) {
	seed, err := render.Render(validVMSpec(), validOptions())
	if err != nil {
		t.Fatalf("Render() error = %v", err)
	}
	sum := func(data []byte) string {
		hash := sha256.Sum256(data)
		return hex.EncodeToString(hash[:])
	}
	want := map[string]string{
		"user-data":      "332a10e0190d86b8b0a52e57ef955d4f01435a507d6edffe260afc2982d0bc50",
		"meta-data":      "de18c1eb0897052aca3fb954b0d9c7d8414bc1106ea292cd7d754db3be381e35",
		"network-config": "5af4876bcfd85e0ad3be9f4427a663c8e31dce0e3dbb5be23d2533553a2f6efb",
	}
	got := map[string]string{
		"user-data":      sum(seed.UserData),
		"meta-data":      sum(seed.MetaData),
		"network-config": sum(seed.NetworkConfig),
	}
	for name, wantHash := range want {
		if got[name] != wantHash {
			t.Errorf("v1 %s sha256 = %s, want %s (v1 output changed)", name, got[name], wantHash)
		}
	}
}
