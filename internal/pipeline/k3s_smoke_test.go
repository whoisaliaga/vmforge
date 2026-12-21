package pipeline_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/whoisaliaga/vmforge/internal/catalog"
	"github.com/whoisaliaga/vmforge/internal/manifest"
	"github.com/whoisaliaga/vmforge/internal/pipeline"
	"github.com/whoisaliaga/vmforge/internal/topology"
	"github.com/whoisaliaga/vmforge/internal/verify"
)

func loadLabK3sExample(t *testing.T) topology.Topology {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "examples", "lab-k3s.yaml"))
	if err != nil {
		t.Fatalf("read example lab-k3s.yaml: %v", err)
	}
	top, parseErrors := topology.Parse(data)
	if len(parseErrors) > 0 {
		t.Fatalf("topology.Parse(lab-k3s.yaml) errors = %v", parseErrors)
	}
	return top
}

func readMemAvailableMB(t *testing.T, path string) int {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	for _, line := range strings.Split(string(data), "\n") {
		if !strings.HasPrefix(line, "MemAvailable:") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			break
		}
		kb, err := strconv.Atoi(fields[1])
		if err != nil {
			break
		}
		return kb / 1024
	}
	t.Fatalf("%s has no MemAvailable line", path)
	return 0
}

type hostMemSampler struct {
	stop     chan struct{}
	done     chan struct{}
	mu       sync.Mutex
	baseline int
	min      int
	samples  int
}

func startHostMemSampler(t *testing.T, meminfoPath string) *hostMemSampler {
	t.Helper()
	sampler := &hostMemSampler{
		stop:     make(chan struct{}),
		done:     make(chan struct{}),
		baseline: readMemAvailableMB(t, meminfoPath),
		min:      readMemAvailableMB(t, meminfoPath),
	}
	go func() {
		defer close(sampler.done)
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-sampler.stop:
				return
			case <-ticker.C:
				value := 0
				data, err := os.ReadFile(meminfoPath)
				if err == nil {
					for _, line := range strings.Split(string(data), "\n") {
						if !strings.HasPrefix(line, "MemAvailable:") {
							continue
						}
						fields := strings.Fields(line)
						if len(fields) >= 2 {
							if kb, convErr := strconv.Atoi(fields[1]); convErr == nil {
								value = kb / 1024
							}
						}
						break
					}
				}
				if value == 0 {
					continue
				}
				sampler.mu.Lock()
				sampler.samples++
				if value < sampler.min {
					sampler.min = value
				}
				sampler.mu.Unlock()
			}
		}
	}()
	return sampler
}

func (s *hostMemSampler) Stop() (baseline, min, peakConsumption, samples int) {
	close(s.stop)
	<-s.done
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.baseline, s.min, s.baseline - s.min, s.samples
}

// TestSmokeTopologyK3sCluster builds the lab-k3s example with the embedded
// catalog and verifies the k3s roles, the cross-node reach from both agents to
// the server API, the offline as-built verification, and secret redaction.
func TestSmokeTopologyK3sCluster(t *testing.T) {
	if os.Getenv("VMFORGE_SMOKE_TOPOLOGY") != "1" {
		t.Skip("set VMFORGE_SMOKE_TOPOLOGY=1 to run the real-VM topology smoke test")
	}

	previousReader := rand.Reader
	rand.Reader = constantRandReader{value: smokeSecretByte}
	t.Cleanup(func() { rand.Reader = previousReader })
	secretValue := strings.Repeat(hex.EncodeToString([]byte{smokeSecretByte}), 32)

	totalStart := time.Now()
	beforeListeners := loopbackUDPPorts(t)
	cat, err := catalog.Default()
	if err != nil {
		t.Fatalf("catalog.Default() error = %v", err)
	}
	top := loadLabK3sExample(t)
	if errs := topology.Validate(top, cat); len(errs) > 0 {
		t.Fatalf("topology.Validate(lab-k3s) errors = %v", errs)
	}
	expanded, err := topology.Expand(top, cat)
	if err != nil {
		t.Fatalf("topology.Expand(lab-k3s) error = %v", err)
	}
	if len(expanded) != 3 {
		t.Fatalf("expanded nodes = %d, want 3 (server, agent-1, agent-2)", len(expanded))
	}
	links, err := topology.Links(expanded, cat)
	if err != nil {
		t.Fatalf("topology.Links(lab-k3s) error = %v", err)
	}
	if len(links) != 2 {
		t.Fatalf("topology.Links(lab-k3s) = %#v, want two agent->server links", links)
	}
	for _, link := range links {
		if link.Capability != "k3s-api" || link.To != "server" || link.From == "server" || link.Port != 6443 || link.Proto != "tcp" {
			t.Errorf("unexpected link %#v, want agent->server k3s-api tcp/6443", link)
		}
	}

	outDir := t.TempDir()
	workDir := smokeWorkDir(t)
	opts := pipeline.TopologyOptions{
		CacheDir:       smokeCacheDir(t),
		WorkDir:        workDir,
		OutputDir:      outDir,
		Catalog:        cat,
		Host:           smokeTopologyHost(),
		MaxParallel:    2,
		Prompt:         "k3s server with two agents",
		Model:          "offline",
		CompressImages: true,
	}
	sampler := startHostMemSampler(t, "/proc/meminfo")
	buildStart := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	result, err := pipeline.RunTopology(ctx, top, opts)
	buildWall := time.Since(buildStart)
	baselineMB, minMB, peakMB, samples := sampler.Stop()
	t.Logf("host MemAvailable during lab-k3s build: baseline %d MB, min %d MB, peak consumption %d MB (%d samples every 2s), wall %s",
		baselineMB, minMB, peakMB, samples, buildWall)
	if err != nil {
		t.Fatalf("RunTopology() error = %v", err)
	}
	if !result.Verified {
		for _, check := range result.Checks {
			if !check.Passed {
				t.Errorf("failed check %s: expected %q, observed %q", check.ID, check.Expected, check.Observed)
			}
		}
		t.Fatal("RunTopology() Verified = false, want true")
	}
	if !result.AsBuiltVerified || len(result.AsBuiltChecks) == 0 {
		t.Fatalf("RunTopology() AsBuiltVerified/AsBuiltChecks = %t/%d, want true/non-empty", result.AsBuiltVerified, len(result.AsBuiltChecks))
	}
	assertSmokeChecksPassed(t, "build", result.Checks)
	assertSmokeChecksPassed(t, "as-built", result.AsBuiltChecks)

	wantChecks := []string{
		"server/role.k3s-server.systemd.k3s.service",
		"server/role.k3s-server.listen.6443",
		"server/role.k3s-server.https.6443/healthz",
		"server/fw.allow.tcp/6443",
		"server/fw.allow.tcp/10250",
		"server/fw.allow.udp/8472",
		"agent-1/role.k3s-agent.systemd.k3s-agent.service",
		"agent-2/role.k3s-agent.systemd.k3s-agent.service",
		"agent-1/fw.allow.tcp/10250",
		"agent-1/fw.allow.udp/8472",
		"agent-1/port.tcp/10250.listen",
		"agent-2/port.tcp/10250.listen",
		"agent-1/port.udp/8472.listen",
		"agent-2/port.udp/8472.listen",
		"reach.agent-1->server:tcp/6443",
		"reach.agent-2->server:tcp/6443",
	}
	for stage, checks := range map[string][]verify.Check{"live": result.Checks, "as-built": result.AsBuiltChecks} {
		byID := make(map[string]verify.Check, len(checks))
		for _, check := range checks {
			byID[check.ID] = check
		}
		for _, id := range wantChecks {
			check, ok := byID[id]
			if !ok {
				t.Errorf("%s checks missing %q", stage, id)
				continue
			}
			if !check.Passed {
				t.Errorf("%s check %s failed: expected %q, observed %q", stage, id, check.Expected, check.Observed)
			}
			if id == "server/role.k3s-server.https.6443/healthz" && check.Observed != "401" {
				t.Errorf("%s check %s observed %q, want measured anonymous HTTP 401", stage, id, check.Observed)
			}
		}
		for _, id := range []string{"agent-1/fw.allow.tcp/6443", "agent-2/fw.allow.tcp/6443", "agent-1/port.tcp/6443.listen", "agent-2/port.tcp/6443.listen"} {
			if _, exists := byID[id]; exists {
				t.Errorf("%s checks include %s, want port 6443 closed on agents", stage, id)
			}
		}
	}

	manifestBytes, err := os.ReadFile(result.ManifestPath)
	if err != nil {
		t.Fatalf("read manifest: %v", err)
	}
	if bytes.Contains(manifestBytes, []byte(secretValue)) {
		t.Error("manifest.json contains the generated cluster_token value")
	}
	if !bytes.Contains(manifestBytes, []byte("cluster_token")) {
		t.Error("manifest.json does not record the declared secret name cluster_token")
	}
	encodedResult, err := json.Marshal(result)
	if err != nil {
		t.Fatalf("marshal TopologyResult: %v", err)
	}
	if bytes.Contains(encodedResult, []byte(secretValue)) {
		t.Error("TopologyResult contains the generated cluster_token value")
	}
	stored, err := manifest.LoadTopology(result.ManifestPath)
	if err != nil {
		t.Fatalf("manifest.LoadTopology() error = %v", err)
	}
	if stored.Version != 2 || !stored.Verified || !stored.AsBuiltVerified || len(stored.AsBuiltChecks) == 0 {
		t.Errorf("stored manifest version/verified/as-built = %d/%t/%t/%d", stored.Version, stored.Verified, stored.AsBuiltVerified, len(stored.AsBuiltChecks))
	}
	foundServer, foundAgent := false, false
	for _, entry := range stored.Catalog {
		switch entry.Role {
		case "k3s-server":
			foundServer = true
			if len(entry.Secrets) != 1 || entry.Secrets[0] != "cluster_token" {
				t.Errorf("k3s-server manifest secrets = %v, want cluster_token only", entry.Secrets)
			}
		case "k3s-agent":
			foundAgent = true
			if len(entry.Secrets) != 1 || entry.Secrets[0] != "cluster_token" {
				t.Errorf("k3s-agent manifest secrets = %v, want cluster_token only", entry.Secrets)
			}
		}
	}
	if !foundServer || !foundAgent {
		t.Errorf("stored catalog entries = %#v, want k3s-server and k3s-agent", stored.Catalog)
	}
	for _, node := range []string{"server", "agent-1", "agent-2"} {
		imagePath := filepath.Join(result.Dir, node+".qcow2")
		info, err := os.Stat(imagePath)
		if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
			t.Errorf("node image %q missing or empty: info=%v err=%v", imagePath, info, err)
		}
	}

	verifyWorkDir := smokeWorkDir(t)
	verifyStart := time.Now()
	offlineChecks, err := pipeline.RunTopologyVerify(ctx, result.Dir, pipeline.TopologyOptions{
		Catalog:     cat,
		WorkDir:     verifyWorkDir,
		MaxParallel: 2,
	})
	if err != nil {
		t.Fatalf("RunTopologyVerify() error = %v", err)
	}
	assertSmokeChecksPassed(t, "offline", offlineChecks)
	if len(offlineChecks) != len(result.Checks) {
		t.Errorf("RunTopologyVerify() returned %d checks, want %d", len(offlineChecks), len(result.Checks))
	}
	assertWorkDirCleaned(t, verifyWorkDir)
	t.Logf("offline lab-k3s topology verify passed %d checks in %s", len(offlineChecks), time.Since(verifyStart))

	assertNoQEMUProcesses(t)
	assertNoNewLoopbackUDPListeners(t, beforeListeners)
	assertWorkDirCleaned(t, workDir)
	timings := result.Manifest.Timings
	t.Logf("lab-k3s topology smoke verified %d live checks + %d as-built checks in %s (build %s, boot %s, verify %s, as-built %s)",
		len(result.Checks), len(result.AsBuiltChecks), time.Since(totalStart), timings.Build, timings.Boot, timings.Verify, timings.AsBuilt)
}
