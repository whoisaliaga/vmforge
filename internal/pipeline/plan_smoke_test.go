package pipeline_test

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/whoisaliaga/vmforge/internal/catalog"
	"github.com/whoisaliaga/vmforge/internal/llm"
	"github.com/whoisaliaga/vmforge/internal/manifest"
	"github.com/whoisaliaga/vmforge/internal/pipeline"
	"github.com/whoisaliaga/vmforge/internal/spec"
	"github.com/whoisaliaga/vmforge/internal/topology"
)

type smokePlanPlanner struct {
	model        string
	plans        []llm.Plan
	calls        int
	feedbacks    [][]llm.FeedbackItem
	lastReturn   time.Time
	midQEMU      int
	midAttemptAt time.Duration
}

func (p *smokePlanPlanner) Plan(_ context.Context, _ string, feedback []llm.FeedbackItem) (llm.Plan, error) {
	index := p.calls
	p.calls++
	if p.calls > 1 && !p.lastReturn.IsZero() {
		p.midAttemptAt = time.Since(p.lastReturn)
		p.midQEMU = smokeQEMUCountCurrent()
	}
	p.feedbacks = append(p.feedbacks, append([]llm.FeedbackItem(nil), feedback...))
	if index >= len(p.plans) {
		return llm.Plan{}, errors.New("smoke planner has no plan")
	}
	plan := p.plans[index]
	p.lastReturn = time.Now()
	return plan, nil
}

func (p *smokePlanPlanner) Model() string {
	if p.model == "" {
		return "offline-fake-planner"
	}
	return p.model
}

func smokeQEMUCountCurrent() int {
	output, err := exec.Command("pgrep", "-c", "qemu-system").Output()
	if err != nil {
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) || exitErr.ExitCode() == 1 {
			return 0
		}
		return -1
	}
	text := strings.TrimSpace(string(output))
	if text == "" {
		return 0
	}
	count, parseErr := strconv.Atoi(text)
	if parseErr != nil {
		return -1
	}
	return count
}

func TestSmokePlanTopology(t *testing.T) {
	if os.Getenv("VMFORGE_SMOKE_TOPOLOGY") != "1" {
		t.Skip("set VMFORGE_SMOKE_TOPOLOGY=1 to run the real-VM topology planning smoke test")
	}
	cat, err := catalog.Default()
	if err != nil {
		t.Fatalf("catalog.Default() error = %v", err)
	}
	beforeQEMU := smokeQEMUCountCurrent()
	if beforeQEMU != 0 {
		t.Fatalf("found %d qemu-system processes before smoke plan run", beforeQEMU)
	}

	resources := spec.Resources{CPUs: 1, MemoryMB: 1024, DiskGB: 5}
	invalid := topology.Topology{
		Name: "lab-exporters",
		Networks: []topology.Network{{
			Name: "lab", Kind: "isolated", CIDR: "10.10.0.0/24",
		}},
		Nodes: []topology.Node{{
			Name:      "exporter",
			Role:      "unknown-role",
			Resources: resources,
			Networks:  []string{"lab"},
		}},
	}
	valid := topology.Topology{
		Name: "lab-exporters",
		Networks: []topology.Network{{
			Name: "lab", Kind: "isolated", CIDR: "10.10.0.0/24",
		}},
		Nodes: []topology.Node{{
			Name:      "exporter",
			Role:      "node-exporter",
			Count:     2,
			Resources: resources,
			Networks:  []string{"lab"},
		}},
	}
	planner := &smokePlanPlanner{plans: []llm.Plan{
		{Kind: llm.PlanTopology, Topology: invalid},
		{Kind: llm.PlanTopology, Topology: valid},
	}}
	outDir := t.TempDir()
	workDir := smokeWorkDir(t)
	opts := pipeline.PlanOptions{
		Topology: pipeline.TopologyOptions{
			CacheDir:       smokeCacheDir(t),
			WorkDir:        workDir,
			OutputDir:      outDir,
			Catalog:        cat,
			Host:           smokeTopologyHost(),
			MaxParallel:    2,
			CompressImages: true,
		},
	}
	prompt := "two prometheus exporters on an isolated lab network"
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Minute)
	defer cancel()
	totalStart := time.Now()
	result, err := pipeline.RunPlan(ctx, prompt, planner, cat, opts)
	totalDuration := time.Since(totalStart)
	if err != nil {
		t.Fatalf("RunPlan() error = %v", err)
	}
	if planner.calls != 2 || result.Attempts != 2 {
		t.Fatalf("planner calls/Attempts = %d/%d, want 2/2", planner.calls, result.Attempts)
	}
	if result.Kind != llm.PlanTopology || result.Topology == nil {
		t.Fatalf("RunPlan() kind/result = %q/%#v, want topology result", result.Kind, result)
	}
	if result.Topology.Verified != true {
		for _, check := range result.Topology.Checks {
			if !check.Passed {
				t.Errorf("failed check %s: expected %q, observed %q", check.ID, check.Expected, check.Observed)
			}
		}
		t.Fatal("RunPlan() topology Verified = false, want true")
	}
	if len(result.Topology.AsBuiltChecks) == 0 {
		t.Fatal("RunPlan() topology AsBuiltChecks is empty, want as-built checks")
	}
	for _, check := range result.Topology.AsBuiltChecks {
		if !check.Passed {
			t.Errorf("failed as-built check %s: expected %q, observed %q", check.ID, check.Expected, check.Observed)
		}
	}
	if !result.Topology.AsBuiltVerified {
		t.Error("RunPlan() topology AsBuiltVerified = false, want true")
	}
	if len(planner.feedbacks) != 2 || len(planner.feedbacks[1]) == 0 {
		t.Fatalf("attempt feedback = %#v, want unknown-role feedback on second attempt", planner.feedbacks)
	}
	foundUnknownRole := false
	for _, item := range planner.feedbacks[1] {
		if item.Class == llm.FailureValidation && strings.Contains(item.Message, `unknown role "unknown-role"`) {
			foundUnknownRole = true
		}
	}
	if !foundUnknownRole {
		t.Errorf("second attempt feedback = %#v, want unknown role validation failure", planner.feedbacks[1])
	}
	if planner.midQEMU != 0 {
		t.Errorf("QEMU processes between invalid attempt and retry = %d, want 0 (dry validation must not boot)", planner.midQEMU)
	}
	if planner.midAttemptAt <= 0 || planner.midAttemptAt > 2*time.Second {
		t.Errorf("dry-validation rejection took %s, want under 2s without booting a VM", planner.midAttemptAt)
	}
	if result.Topology.Dir != filepath.Join(outDir, "lab-exporters") {
		t.Errorf("topology dir = %q, want %q", result.Topology.Dir, filepath.Join(outDir, "lab-exporters"))
	}
	if version, versionErr := manifest.DetectVersion(result.Topology.ManifestPath); versionErr != nil || version != 2 {
		t.Errorf("DetectVersion(manifest) = %d, %v; want 2, nil", version, versionErr)
	}
	stored, loadErr := manifest.LoadTopology(result.Topology.ManifestPath)
	if loadErr != nil {
		t.Fatalf("LoadTopology() error = %v", loadErr)
	}
	if stored.Version != 2 || !stored.Verified || stored.Prompt != prompt || stored.Model != "offline-fake-planner" || stored.Retries != 1 {
		t.Errorf("stored manifest metadata = version %d, verified %t, prompt %q, model %q, retries %d",
			stored.Version, stored.Verified, stored.Prompt, stored.Model, stored.Retries)
	}
	if !stored.AsBuiltVerified || len(stored.AsBuiltChecks) == 0 {
		t.Errorf("stored manifest as-built verified/checks = %t/%d, want true/non-empty", stored.AsBuiltVerified, len(stored.AsBuiltChecks))
	}
	if len(stored.Nodes) != 2 {
		t.Fatalf("stored manifest nodes = %d, want 2", len(stored.Nodes))
	}
	for _, node := range stored.Nodes {
		if node.Name != "exporter-1" && node.Name != "exporter-2" {
			t.Errorf("unexpected expanded node name %q", node.Name)
		}
	}

	verifyStart := time.Now()
	verifyWorkDir := smokeWorkDir(t)
	offlineChecks, err := pipeline.RunTopologyVerify(ctx, result.Topology.Dir, pipeline.TopologyOptions{
		Catalog:     cat,
		WorkDir:     verifyWorkDir,
		MaxParallel: 2,
	})
	verifyDuration := time.Since(verifyStart)
	if err != nil {
		t.Fatalf("RunTopologyVerify() error = %v", err)
	}
	if len(offlineChecks) != len(result.Topology.Checks) {
		t.Errorf("RunTopologyVerify() returned %d checks, want %d", len(offlineChecks), len(result.Topology.Checks))
	}
	for _, check := range offlineChecks {
		if !check.Passed {
			t.Errorf("offline check %s failed: expected %q, observed %q", check.ID, check.Expected, check.Observed)
		}
	}
	assertWorkDirCleaned(t, verifyWorkDir)
	if afterQEMU := smokeQEMUCountCurrent(); afterQEMU != 0 {
		t.Errorf("QEMU processes after smoke plan run = %d, want 0", afterQEMU)
	}
	t.Logf("SmokePlan topology: total %s, dry-validation rejection %s, offline verify %s, checks %d, as-built checks %d (as-built %s)",
		totalDuration, planner.midAttemptAt, verifyDuration, len(result.Topology.Checks),
		len(result.Topology.AsBuiltChecks), result.Topology.Manifest.Timings.AsBuilt)
}

func TestSmokePlanUnsupported(t *testing.T) {
	if os.Getenv("VMFORGE_SMOKE_TOPOLOGY") != "1" {
		t.Skip("set VMFORGE_SMOKE_TOPOLOGY=1 to run the real-VM topology planning smoke test")
	}
	cat, err := catalog.Default()
	if err != nil {
		t.Fatalf("catalog.Default() error = %v", err)
	}
	beforeQEMU := smokeQEMUCountCurrent()
	if beforeQEMU != 0 {
		t.Fatalf("found %d qemu-system processes before unsupported smoke run", beforeQEMU)
	}
	planner := &smokePlanPlanner{plans: []llm.Plan{{
		Kind:        llm.PlanUnsupported,
		Unsupported: &llm.Unsupported{Reason: "the catalog has no OpenStack role", Closest: []string{"node-exporter"}},
	}}}
	outDir := t.TempDir()
	workDir := smokeWorkDir(t)
	opts := pipeline.PlanOptions{
		Topology: pipeline.TopologyOptions{
			CacheDir:  smokeCacheDir(t),
			WorkDir:   workDir,
			OutputDir: outDir,
			Catalog:   cat,
			Host:      smokeTopologyHost(),
		},
	}
	start := time.Now()
	result, err := pipeline.RunPlan(context.Background(), "deploy a full OpenStack cloud", planner, cat, opts)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("RunPlan() error = %v, want unsupported result without error", err)
	}
	if result.Kind != llm.PlanUnsupported || result.Unsupported == nil || result.Attempts != 1 {
		t.Fatalf("RunPlan() result = %#v, want unsupported with one attempt", result)
	}
	if result.Unsupported.Reason != "the catalog has no OpenStack role" || len(result.Unsupported.Closest) != 1 || result.Unsupported.Closest[0] != "node-exporter" {
		t.Errorf("Unsupported = %#v", result.Unsupported)
	}
	if planner.calls != 1 {
		t.Errorf("planner calls = %d, want 1 (no retries for unsupported)", planner.calls)
	}
	if elapsed > 2*time.Second {
		t.Errorf("unsupported planning took %s, want under 2s with nothing booted", elapsed)
	}
	if afterQEMU := smokeQEMUCountCurrent(); afterQEMU != 0 {
		t.Errorf("QEMU processes after unsupported run = %d, want 0", afterQEMU)
	}
	entries, readErr := os.ReadDir(outDir)
	if readErr != nil {
		t.Fatalf("read output dir: %v", readErr)
	}
	if len(entries) != 0 {
		t.Errorf("unsupported run created output entries %v, want none", entries)
	}
	workEntries, readErr := os.ReadDir(workDir)
	if readErr != nil {
		t.Fatalf("read work dir: %v", readErr)
	}
	if len(workEntries) != 0 {
		t.Errorf("unsupported run created work entries %v, want none", workEntries)
	}
	t.Logf("SmokePlan unsupported: %s, attempts %d, nothing booted", elapsed, result.Attempts)
}
