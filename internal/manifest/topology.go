package manifest

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/whoisaliaga/vmforge/internal/llm"
	"github.com/whoisaliaga/vmforge/internal/topology"
	"github.com/whoisaliaga/vmforge/internal/verify"
)

// TopologyVersion is the manifest schema version written for topologies.
const TopologyVersion = 2

// TopologyManifestFileName is the manifest file name inside a topology output directory.
const TopologyManifestFileName = "manifest.json"

// NetworkBackendL2Repeater records the userspace L2 switch network backend.
const NetworkBackendL2Repeater = "l2-repeater"

// TopologySummary records the topology definition and its deterministic expansion.
type TopologySummary struct {
	Name     string                  `json:"name"`
	Nodes    []string                `json:"nodes"`
	Networks []string                `json:"networks"`
	Spec     topology.Topology       `json:"spec"`
	Expanded []topology.ExpandedNode `json:"expanded"`
	Links    []topology.Link         `json:"links,omitempty"`
}

// CatalogSource records one pinned source deployed by a role.
type CatalogSource struct {
	ID          string `json:"id"`
	Kind        string `json:"kind,omitempty"`
	URL         string `json:"url,omitempty"`
	SHA256      string `json:"sha256,omitempty"`
	Commit      string `json:"commit,omitempty"`
	Fingerprint string `json:"fingerprint,omitempty"`
}

// CatalogEntry records a deployed role, its version, tier, pinned sources,
// and declared secret names. Secret values are never recorded.
type CatalogEntry struct {
	Role    string          `json:"role"`
	Version int             `json:"version"`
	Tier    string          `json:"tier"`
	Sources []CatalogSource `json:"sources"`
	Secrets []string        `json:"secrets,omitempty"`
}

// NetworkSummary records the topology network backend.
type NetworkSummary struct {
	Backend string `json:"backend"`
}

// TopologyBase identifies the pinned base image used by a node.
type TopologyBase struct {
	Name   string `json:"name"`
	SHA256 string `json:"sha256"`
}

// TopologyNodeManifest records one flattened node image and its checks.
type TopologyNodeManifest struct {
	Name          string           `json:"name"`
	Image         string           `json:"image"`
	ImageSHA256   string           `json:"image_sha256"`
	Base          TopologyBase     `json:"base"`
	Packages      []PackageVersion `json:"packages"`
	ActionsMarker string           `json:"actions_marker"`
	Checks        []verify.Check   `json:"checks"`
}

// TopologyManifest is the version 2 audit record for a multi-VM topology.
type TopologyManifest struct {
	Version             int                    `json:"version"`
	Prompt              string                 `json:"prompt"`
	Model               string                 `json:"model"`
	Usage               llm.TokenUsage         `json:"usage"`
	CostUSD             *float64               `json:"cost_usd,omitempty"`
	Topology            TopologySummary        `json:"topology"`
	Catalog             []CatalogEntry         `json:"catalog"`
	Network             NetworkSummary         `json:"network"`
	Nodes               []TopologyNodeManifest `json:"nodes"`
	CrossNodeChecks     []verify.Check         `json:"cross_node_checks"`
	AsBuiltChecks       []verify.Check         `json:"as_built_checks,omitempty"`
	Retries             int                    `json:"retries"`
	Verified            bool                   `json:"verified"`
	AsBuiltVerified     bool                   `json:"as_built_verified"`
	Timings             Timings                `json:"timings"`
	BuildKeyFingerprint string                 `json:"build_key_fingerprint"`
	Baseline            []verify.Listener      `json:"baseline"`
	CreatedAt           time.Time              `json:"created_at"`
}

// PathForTopology returns the manifest path inside a topology output directory.
func PathForTopology(dir string) string {
	return filepath.Join(dir, TopologyManifestFileName)
}

// SaveTopology writes indented JSON atomically through a temporary file and rename.
func SaveTopology(path string, m TopologyManifest) error {
	if m.Version != TopologyVersion {
		return fmt.Errorf("save topology manifest: version must be %d, got %d", TopologyVersion, m.Version)
	}
	dir := filepath.Dir(path)
	temp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return fmt.Errorf("create temporary topology manifest: %w", err)
	}
	tempPath := temp.Name()
	defer func() {
		_ = temp.Close()
		_ = os.Remove(tempPath)
	}()

	encoder := json.NewEncoder(temp)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(m); err != nil {
		return fmt.Errorf("encode topology manifest: %w", err)
	}
	if err := temp.Close(); err != nil {
		return fmt.Errorf("close temporary topology manifest: %w", err)
	}
	if err := os.Chmod(tempPath, 0o644); err != nil {
		return fmt.Errorf("set topology manifest permissions: %w", err)
	}
	if err := os.Rename(tempPath, path); err != nil {
		return fmt.Errorf("store topology manifest: %w", err)
	}
	return nil
}

// LoadTopology reads and decodes a version 2 topology manifest from path.
func LoadTopology(path string) (TopologyManifest, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return TopologyManifest{}, fmt.Errorf("load topology manifest %q: %w", path, err)
	}
	var m TopologyManifest
	if err := json.Unmarshal(data, &m); err != nil {
		return TopologyManifest{}, fmt.Errorf("decode topology manifest %q: %w", path, err)
	}
	if m.Version != TopologyVersion {
		return TopologyManifest{}, fmt.Errorf("decode topology manifest %q: version %d is not a version %d topology manifest", path, m.Version, TopologyVersion)
	}
	return m, nil
}

// DetectVersion peeks at the "version" field so callers can distinguish v1
// single-VM manifests from v2 topology manifests before decoding.
func DetectVersion(path string) (int, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, fmt.Errorf("detect manifest version %q: %w", path, err)
	}
	var header struct {
		Version int `json:"version"`
	}
	if err := json.Unmarshal(data, &header); err != nil {
		return 0, fmt.Errorf("detect manifest version %q: %w", path, err)
	}
	if header.Version == 0 {
		return 0, fmt.Errorf("detect manifest version %q: missing version", path)
	}
	return header.Version, nil
}
