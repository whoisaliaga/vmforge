package render_test

import (
	"crypto/sha256"
	"encoding/hex"
	"testing"

	"github.com/judainho/vmforge/internal/render"
)

// TestRenderV1ByteIdentical pins the exact v1 seed output so multi-NIC support
// cannot change the bytes rendered when ExtraNICs is empty.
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
		"user-data":      "345a7dc334c810e5b455b3e2ae7bf94ce660e0dd22e97af716c2f8ed10fe0009",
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
