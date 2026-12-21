package pipeline

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/whoisaliaga/vmforge/internal/catalog"
	"github.com/whoisaliaga/vmforge/internal/llm"
	"github.com/whoisaliaga/vmforge/internal/manifest"
	"github.com/whoisaliaga/vmforge/internal/policy"
	"github.com/whoisaliaga/vmforge/internal/spec"
	"github.com/whoisaliaga/vmforge/internal/topology"
	"github.com/whoisaliaga/vmforge/internal/verify"
)

type fakePlanResponse struct {
	plan llm.Plan
	err  error
}

type fakePlanCall struct {
	prompt   string
	feedback []llm.FeedbackItem
}

type fakePlanner struct {
	model        string
	perCallUsage llm.TokenUsage
	usage        llm.TokenUsage
	responses    []fakePlanResponse
	calls        []fakePlanCall
}

func newFakePlanner(plans ...llm.Plan) *fakePlanner {
	responses := make([]fakePlanResponse, len(plans))
	for i, plan := range plans {
		responses[i] = fakePlanResponse{plan: plan}
	}
	return &fakePlanner{model: llm.DefaultModel, responses: responses}
}

func (f *fakePlanner) Plan(_ context.Context, prompt string, feedback []llm.FeedbackItem) (llm.Plan, error) {
	index := len(f.calls)
	f.calls = append(f.calls, fakePlanCall{prompt: prompt, feedback: append([]llm.FeedbackItem(nil), feedback...)})
	f.usage.TokensIn += f.perCallUsage.TokensIn
	f.usage.TokensOut += f.perCallUsage.TokensOut
	f.usage.CacheTokens += f.perCallUsage.CacheTokens
	if index >= len(f.responses) {
		return llm.Plan{}, errors.New("fake planner has no response")
	}
	response := f.responses[index]
	return response.plan, response.err
}

func (f *fakePlanner) Model() string         { return f.model }
func (f *fakePlanner) Usage() llm.TokenUsage { return f.usage }

type fakeTopologyStep struct {
	results []TopologyResult
	calls   []topology.Topology
	options []TopologyOptions
	err     error
}

func (f *fakeTopologyStep) run(_ context.Context, top topology.Topology, opts TopologyOptions) (TopologyResult, error) {
	f.calls = append(f.calls, top)
	f.options = append(f.options, opts)
	if f.err != nil {
		return TopologyResult{}, f.err
	}
	if len(f.results) == 0 {
		return TopologyResult{}, errors.New("unexpected topology build")
	}
	result := f.results[0]
	f.results = f.results[1:]
	return result, nil
}

func planTestCatalog(t *testing.T) *catalog.Catalog {
	t.Helper()
	cat, err := catalog.Default()
	if err != nil {
		t.Fatalf("catalog.Default() error = %v", err)
	}
	return cat
}

func planTestTopology() topology.Topology {
	return planTestTopologyNamed("lab")
}

func planTestTopologyNamed(name string) topology.Topology {
	return topology.Topology{
		Name: name,
		Networks: []topology.Network{{
			Name: "lab", Kind: "isolated", CIDR: "10.10.0.0/24",
		}},
		Nodes: []topology.Node{{
			Name:      "exporter",
			Role:      "node-exporter",
			Resources: spec.Resources{CPUs: 1, MemoryMB: 1024, DiskGB: 5},
			Networks:  []string{"lab"},
		}},
	}
}

func passingPlanTopologyResult() TopologyResult {
	checks := []verify.Check{{ID: "exporter/svc.node_exporter.service", Expected: "active", Observed: "active", Passed: true}}
	return TopologyResult{
		Verified: true,
		Checks:   checks,
		Manifest: manifest.TopologyManifest{Version: manifest.TopologyVersion, Verified: true},
	}
}

func failingPlanTopologyResult() TopologyResult {
	checks := []verify.Check{{ID: "exporter/svc.node_exporter.service", Expected: "active", Observed: "inactive", Passed: false}}
	return TopologyResult{
		Verified: false,
		Checks:   checks,
		Manifest: manifest.TopologyManifest{Version: manifest.TopologyVersion, Verified: false},
	}
}

func planOptionsWithHost() PlanOptions {
	host := policy.Host{CPUs: 16, MemAvailableMB: 32768, DiskFreeGB: 100}
	return PlanOptions{Topology: TopologyOptions{Host: &host}}
}

func TestRunPlanSpecSuccess(t *testing.T) {
	cat := planTestCatalog(t)
	input := promptTestSpec("web")
	planner := newFakePlanner(llm.Plan{Kind: llm.PlanSpec, Spec: input})
	builder := &fakeBuildStep{results: []Result{passingResult()}}

	result, err := RunPlan(context.Background(), "Ubuntu with Nginx", planner, cat, PlanOptions{BuildFunc: builder.build})
	if err != nil {
		t.Fatalf("RunPlan() error = %v", err)
	}
	if result.Kind != llm.PlanSpec || result.Build == nil || !result.Build.Verified {
		t.Fatalf("RunPlan() result = %#v, want verified spec result", result)
	}
	if len(builder.calls) != 1 || !reflect.DeepEqual(builder.calls[0], input) {
		t.Errorf("build calls = %#v, want one build of %#v", builder.calls, input)
	}
	if result.Attempts != 1 || result.Build.Attempts != 1 || result.Build.Manifest.Retries != 0 {
		t.Errorf("attempts = %d/%d, retries = %d; want 1/1/0", result.Attempts, result.Build.Attempts, result.Build.Manifest.Retries)
	}
}

func TestRunPlanTopologySuccess(t *testing.T) {
	cat := planTestCatalog(t)
	planner := newFakePlanner(llm.Plan{Kind: llm.PlanTopology, Topology: planTestTopology()})
	topologyStep := &fakeTopologyStep{results: []TopologyResult{passingPlanTopologyResult()}}

	result, err := RunPlan(context.Background(), "two exporters", planner, cat, PlanOptions{TopologyFunc: topologyStep.run})
	if err != nil {
		t.Fatalf("RunPlan() error = %v", err)
	}
	if result.Kind != llm.PlanTopology || result.Topology == nil || !result.Topology.Verified {
		t.Fatalf("RunPlan() result = %#v, want verified topology result", result)
	}
	if len(topologyStep.calls) != 1 || !reflect.DeepEqual(topologyStep.calls[0], planTestTopology()) {
		t.Errorf("topology calls = %#v, want one call", topologyStep.calls)
	}
	if result.Attempts != 1 {
		t.Errorf("Attempts = %d, want 1", result.Attempts)
	}
}

func TestRunPlanSpecDryValidationFailureThenSuccessWithoutBuild(t *testing.T) {
	cat := planTestCatalog(t)
	invalid := promptTestSpec("invalid")
	invalid.Resources.CPUs = 0
	valid := promptTestSpec("corrected")
	planner := newFakePlanner(
		llm.Plan{Kind: llm.PlanSpec, Spec: invalid},
		llm.Plan{Kind: llm.PlanSpec, Spec: valid},
	)
	builder := &fakeBuildStep{results: []Result{passingResult()}}

	result, err := RunPlan(context.Background(), "prompt", planner, cat, PlanOptions{BuildFunc: builder.build})
	if err != nil {
		t.Fatalf("RunPlan() error = %v", err)
	}
	if len(builder.calls) != 1 || !reflect.DeepEqual(builder.calls[0], valid) {
		t.Fatalf("build calls = %#v, want only the corrected spec", builder.calls)
	}
	if len(planner.calls) != 2 || result.Attempts != 2 || result.Build.Manifest.Retries != 1 {
		t.Fatalf("generations/attempts/retries = %d/%d/%d, want 2/2/1", len(planner.calls), result.Attempts, result.Build.Manifest.Retries)
	}
	feedback := planner.calls[1].feedback
	if len(feedback) != 1 || feedback[0].Class != llm.FailureValidation || feedback[0].Field != "resources.cpus" {
		t.Errorf("feedback = %#v, want resources.cpus validation failure", feedback)
	}
}

func TestRunPlanTopologyUnknownRoleFeedback(t *testing.T) {
	cat := planTestCatalog(t)
	invalid := planTestTopology()
	invalid.Nodes[0].Role = "no-such-role"
	planner := newFakePlanner(
		llm.Plan{Kind: llm.PlanTopology, Topology: invalid},
		llm.Plan{Kind: llm.PlanTopology, Topology: planTestTopology()},
	)
	topologyStep := &fakeTopologyStep{results: []TopologyResult{passingPlanTopologyResult()}}

	result, err := RunPlan(context.Background(), "prompt", planner, cat, PlanOptions{TopologyFunc: topologyStep.run})
	if err != nil {
		t.Fatalf("RunPlan() error = %v", err)
	}
	if len(topologyStep.calls) != 1 || result.Attempts != 2 || !result.Topology.Verified {
		t.Fatalf("topology calls/attempts/verified = %d/%d/%t", len(topologyStep.calls), result.Attempts, result.Topology.Verified)
	}
	feedback := planner.calls[1].feedback
	if len(feedback) != 1 || feedback[0].Class != llm.FailureValidation || !strings.Contains(feedback[0].Message, `unknown role "no-such-role"`) {
		t.Errorf("feedback = %#v, want unknown role validation failure", feedback)
	}
}

func TestRunPlanTopologyBudgetRejectionFeedback(t *testing.T) {
	cat := planTestCatalog(t)
	hungry := planTestTopology()
	hungry.Nodes[0].Resources.MemoryMB = 9000
	planner := newFakePlanner(
		llm.Plan{Kind: llm.PlanTopology, Topology: hungry},
		llm.Plan{Kind: llm.PlanTopology, Topology: planTestTopology()},
	)
	topologyStep := &fakeTopologyStep{results: []TopologyResult{passingPlanTopologyResult()}}
	host := policy.Host{CPUs: 16, MemAvailableMB: 10000, DiskFreeGB: 100}

	result, err := RunPlan(context.Background(), "prompt", planner, cat, PlanOptions{
		Topology:     TopologyOptions{Host: &host},
		TopologyFunc: topologyStep.run,
	})
	if err != nil {
		t.Fatalf("RunPlan() error = %v", err)
	}
	if len(topologyStep.calls) != 1 || result.Attempts != 2 {
		t.Fatalf("topology calls/attempts = %d/%d, want 1/2", len(topologyStep.calls), result.Attempts)
	}
	if result.PolicyViolationsBlocked != 1 {
		t.Errorf("PolicyViolationsBlocked = %d, want 1", result.PolicyViolationsBlocked)
	}
	feedback := planner.calls[1].feedback
	if len(feedback) != 1 || feedback[0].Class != llm.FailurePolicy || feedback[0].Rule != "topology_memory" {
		t.Fatalf("budget feedback = %#v, want topology_memory policy failure", feedback)
	}
	for _, fragment := range []string{"needs 9000 MB", "available"} {
		if !strings.Contains(feedback[0].Message, fragment) {
			t.Errorf("budget feedback message = %q, want fragment %q", feedback[0].Message, fragment)
		}
	}
}

func TestRunPlanTopologyFailedChecksThenCorrectedPlan(t *testing.T) {
	cat := planTestCatalog(t)
	planner := newFakePlanner(
		llm.Plan{Kind: llm.PlanTopology, Topology: planTestTopologyNamed("lab-first")},
		llm.Plan{Kind: llm.PlanTopology, Topology: planTestTopologyNamed("lab-second")},
	)
	topologyStep := &fakeTopologyStep{results: []TopologyResult{failingPlanTopologyResult(), passingPlanTopologyResult()}}

	result, err := RunPlan(context.Background(), "prompt", planner, cat, PlanOptions{TopologyFunc: topologyStep.run})
	if err != nil {
		t.Fatalf("RunPlan() error = %v", err)
	}
	if !result.Topology.Verified || len(topologyStep.calls) != 2 || result.Attempts != 2 {
		t.Fatalf("verified/calls/attempts = %t/%d/%d, want true/2/2", result.Topology.Verified, len(topologyStep.calls), result.Attempts)
	}
	want := []llm.FeedbackItem{{
		Class: llm.FailureCheck, Node: "exporter", ID: "exporter/svc.node_exporter.service",
		Expected: "active", Observed: "inactive",
	}}
	if !reflect.DeepEqual(planner.calls[1].feedback, want) {
		t.Errorf("check feedback = %#v, want %#v", planner.calls[1].feedback, want)
	}
}

func TestRunPlanSpecFailedChecksThenCorrectedPlan(t *testing.T) {
	cat := planTestCatalog(t)
	planner := newFakePlanner(
		llm.Plan{Kind: llm.PlanSpec, Spec: promptTestSpec("first")},
		llm.Plan{Kind: llm.PlanSpec, Spec: promptTestSpec("second")},
	)
	builder := &fakeBuildStep{results: []Result{failingResult(), passingResult()}}
	result, err := RunPlan(context.Background(), "prompt", planner, cat, PlanOptions{BuildFunc: builder.build})
	if err != nil {
		t.Fatalf("RunPlan() error = %v", err)
	}
	if !result.Build.Verified || len(builder.calls) != 2 || result.Attempts != 2 {
		t.Fatalf("verified/calls/attempts = %t/%d/%d", result.Build.Verified, len(builder.calls), result.Attempts)
	}
	feedback := planner.calls[1].feedback
	if len(feedback) != 1 || feedback[0].Class != llm.FailureCheck || feedback[0].ID != "svc.nginx.service" {
		t.Errorf("feedback = %#v, want failed check feedback", feedback)
	}
}

func TestRunPlanStopsOnIdenticalFailedPlans(t *testing.T) {
	t.Run("spec", func(t *testing.T) {
		cat := planTestCatalog(t)
		input := promptTestSpec("same")
		planner := newFakePlanner(
			llm.Plan{Kind: llm.PlanSpec, Spec: input},
			llm.Plan{Kind: llm.PlanSpec, Spec: input},
		)
		builder := &fakeBuildStep{results: []Result{failingResult()}}
		result, err := RunPlan(context.Background(), "prompt", planner, cat, PlanOptions{BuildFunc: builder.build})
		if err != nil {
			t.Fatalf("RunPlan() error = %v, want failed result without error", err)
		}
		if result.Build.Verified || len(builder.calls) != 1 || len(planner.calls) != 2 || result.Attempts != 2 || result.Build.Manifest.Retries != 1 {
			t.Fatalf("verified/builds/generations/attempts/retries = %t/%d/%d/%d/%d, want false/1/2/2/1",
				result.Build.Verified, len(builder.calls), len(planner.calls), result.Attempts, result.Build.Manifest.Retries)
		}
	})

	t.Run("topology", func(t *testing.T) {
		cat := planTestCatalog(t)
		top := planTestTopology()
		planner := newFakePlanner(
			llm.Plan{Kind: llm.PlanTopology, Topology: top},
			llm.Plan{Kind: llm.PlanTopology, Topology: top},
		)
		topologyStep := &fakeTopologyStep{results: []TopologyResult{failingPlanTopologyResult()}}
		result, err := RunPlan(context.Background(), "prompt", planner, cat, PlanOptions{TopologyFunc: topologyStep.run})
		if err != nil {
			t.Fatalf("RunPlan() error = %v", err)
		}
		if result.Topology.Verified || len(topologyStep.calls) != 1 || len(planner.calls) != 2 || result.Attempts != 2 {
			t.Fatalf("verified/calls/generations/attempts = %t/%d/%d/%d, want false/1/2/2",
				result.Topology.Verified, len(topologyStep.calls), len(planner.calls), result.Attempts)
		}
	})
}

func TestRunPlanCapsTotalAttemptsAtThree(t *testing.T) {
	t.Run("dry validation exhaustion", func(t *testing.T) {
		cat := planTestCatalog(t)
		invalid := promptTestSpec("invalid")
		invalid.Resources.CPUs = 0
		planner := newFakePlanner(
			llm.Plan{Kind: llm.PlanSpec, Spec: invalid},
			llm.Plan{Kind: llm.PlanSpec, Spec: invalid},
			llm.Plan{Kind: llm.PlanSpec, Spec: invalid},
		)
		builder := &fakeBuildStep{}
		result, err := RunPlan(context.Background(), "prompt", planner, cat, PlanOptions{BuildFunc: builder.build})
		if err == nil || !strings.Contains(err.Error(), "3 attempts") {
			t.Fatalf("RunPlan() error = %v, want three-attempt exhaustion", err)
		}
		if len(builder.calls) != 0 || len(planner.calls) != 3 || result.Attempts != 3 {
			t.Fatalf("builds/generations/attempts = %d/%d/%d, want 0/3/3", len(builder.calls), len(planner.calls), result.Attempts)
		}
	})

	t.Run("failed builds exhaustion", func(t *testing.T) {
		cat := planTestCatalog(t)
		planner := newFakePlanner(
			llm.Plan{Kind: llm.PlanTopology, Topology: planTestTopologyNamed("lab-one")},
			llm.Plan{Kind: llm.PlanTopology, Topology: planTestTopologyNamed("lab-two")},
			llm.Plan{Kind: llm.PlanTopology, Topology: planTestTopologyNamed("lab-three")},
		)
		topologyStep := &fakeTopologyStep{results: []TopologyResult{
			failingPlanTopologyResult(), failingPlanTopologyResult(), failingPlanTopologyResult(),
		}}
		result, err := RunPlan(context.Background(), "prompt", planner, cat, PlanOptions{TopologyFunc: topologyStep.run})
		if err != nil {
			t.Fatalf("RunPlan() error = %v, want failed result without error", err)
		}
		if result.Topology.Verified || len(topologyStep.calls) != 3 || result.Attempts != 3 || result.Topology.Manifest.Retries != 2 {
			t.Fatalf("verified/calls/attempts/retries = %t/%d/%d/%d, want false/3/3/2",
				result.Topology.Verified, len(topologyStep.calls), result.Attempts, result.Topology.Manifest.Retries)
		}
	})
}

func TestRunPlanUnsupportedReturnsImmediatelyWithoutBoot(t *testing.T) {
	cat := planTestCatalog(t)
	planner := newFakePlanner(llm.Plan{
		Kind:        llm.PlanUnsupported,
		Unsupported: &llm.Unsupported{Reason: "no database role", Closest: []string{"node-exporter"}},
	})
	builder := &fakeBuildStep{}
	topologyStep := &fakeTopologyStep{}

	result, err := RunPlan(context.Background(), "deploy postgres cluster", planner, cat, PlanOptions{
		BuildFunc:    builder.build,
		TopologyFunc: topologyStep.run,
	})
	if err != nil {
		t.Fatalf("RunPlan() error = %v, want honest unsupported result", err)
	}
	if result.Kind != llm.PlanUnsupported || result.Unsupported == nil || result.Attempts != 1 {
		t.Fatalf("result = %#v, want unsupported with one attempt", result)
	}
	if result.Unsupported.Reason != "no database role" || !reflect.DeepEqual(result.Unsupported.Closest, []string{"node-exporter"}) {
		t.Errorf("Unsupported = %#v", result.Unsupported)
	}
	if len(planner.calls) != 1 || len(builder.calls) != 0 || len(topologyStep.calls) != 0 {
		t.Errorf("calls planner/build/topology = %d/%d/%d, want 1/0/0", len(planner.calls), len(builder.calls), len(topologyStep.calls))
	}
	if result.Build != nil || result.Topology != nil {
		t.Errorf("unsupported result carries build/topology = %#v/%#v, want nil", result.Build, result.Topology)
	}
}

func TestRunPlanPropagatesPlannerAndBuildErrors(t *testing.T) {
	cat := planTestCatalog(t)
	t.Run("planner", func(t *testing.T) {
		plannerErr := errors.New("planner failed")
		planner := &fakePlanner{model: llm.DefaultModel, responses: []fakePlanResponse{{err: plannerErr}}}
		if _, err := RunPlan(context.Background(), "prompt", planner, cat, PlanOptions{}); !errors.Is(err, plannerErr) {
			t.Fatalf("RunPlan() error = %v, want wrapped planner error", err)
		}
	})
	t.Run("build", func(t *testing.T) {
		buildErr := errors.New("build failed")
		planner := newFakePlanner(llm.Plan{Kind: llm.PlanSpec, Spec: promptTestSpec("web")})
		build := func(context.Context, spec.VMSpec, Options) (Result, error) { return Result{}, buildErr }
		if _, err := RunPlan(context.Background(), "prompt", planner, cat, PlanOptions{BuildFunc: build}); !errors.Is(err, buildErr) {
			t.Fatalf("RunPlan() error = %v, want wrapped build error", err)
		}
	})
	t.Run("topology", func(t *testing.T) {
		topologyErr := errors.New("topology failed")
		planner := newFakePlanner(llm.Plan{Kind: llm.PlanTopology, Topology: planTestTopology()})
		step := &fakeTopologyStep{err: topologyErr}
		if _, err := RunPlan(context.Background(), "prompt", planner, cat, PlanOptions{TopologyFunc: step.run}); !errors.Is(err, topologyErr) {
			t.Fatalf("RunPlan() error = %v, want wrapped topology error", err)
		}
	})
}

func TestRunPlanPopulatesManifestMetadata(t *testing.T) {
	cat := planTestCatalog(t)
	usagePerCall := llm.TokenUsage{TokensIn: 10, TokensOut: 20, CacheTokens: 3}

	t.Run("spec", func(t *testing.T) {
		invalid := promptTestSpec("invalid")
		invalid.Resources.CPUs = 0
		planner := newFakePlanner(
			llm.Plan{Kind: llm.PlanSpec, Spec: invalid},
			llm.Plan{Kind: llm.PlanSpec, Spec: promptTestSpec("web")},
		)
		planner.perCallUsage = usagePerCall
		manifestPath := filepath.Join(t.TempDir(), "web.qcow2.manifest.json")
		buildResult := passingResult()
		buildResult.ManifestPath = manifestPath
		builder := &fakeBuildStep{results: []Result{buildResult}}

		result, err := RunPlan(context.Background(), "Ubuntu with Nginx", planner, cat, PlanOptions{BuildFunc: builder.build})
		if err != nil {
			t.Fatalf("RunPlan() error = %v", err)
		}
		wantUsage := llm.TokenUsage{TokensIn: 20, TokensOut: 40, CacheTokens: 6}
		wantCost, ok := llm.CostUSD(wantUsage, llm.DefaultModel)
		if !ok {
			t.Fatal("default model has no price")
		}
		if result.Build.TokensIn != wantUsage.TokensIn || result.Build.TokensOut != wantUsage.TokensOut || result.Build.CacheTokens != wantUsage.CacheTokens {
			t.Errorf("token fields = %d/%d/%d, want %#v", result.Build.TokensIn, result.Build.TokensOut, result.Build.CacheTokens, wantUsage)
		}
		if result.Build.Manifest.Prompt != "Ubuntu with Nginx" || result.Build.Manifest.Model != llm.DefaultModel || result.Build.Manifest.Retries != 1 {
			t.Errorf("manifest metadata = prompt %q, model %q, retries %d", result.Build.Manifest.Prompt, result.Build.Manifest.Model, result.Build.Manifest.Retries)
		}
		if result.Build.Manifest.Usage != wantUsage || result.Build.Manifest.CostUSD == nil || *result.Build.Manifest.CostUSD != wantCost {
			t.Errorf("manifest usage/cost = %#v/%v, want %#v/%f", result.Build.Manifest.Usage, result.Build.Manifest.CostUSD, wantUsage, wantCost)
		}
		stored, err := manifest.Load(manifestPath)
		if err != nil {
			t.Fatalf("load stored manifest: %v", err)
		}
		if stored.Prompt != "Ubuntu with Nginx" || stored.Model != llm.DefaultModel || stored.Retries != 1 || stored.Usage != wantUsage || stored.CostUSD == nil || *stored.CostUSD != wantCost {
			t.Errorf("stored manifest metadata = %#v", stored)
		}
	})

	t.Run("topology", func(t *testing.T) {
		invalid := planTestTopology()
		invalid.Nodes[0].Role = "no-such-role"
		planner := newFakePlanner(
			llm.Plan{Kind: llm.PlanTopology, Topology: invalid},
			llm.Plan{Kind: llm.PlanTopology, Topology: planTestTopology()},
		)
		planner.perCallUsage = usagePerCall
		manifestPath := filepath.Join(t.TempDir(), "manifest.json")
		topologyResult := passingPlanTopologyResult()
		topologyResult.ManifestPath = manifestPath
		topologyStep := &fakeTopologyStep{results: []TopologyResult{topologyResult}}

		result, err := RunPlan(context.Background(), "two exporters", planner, cat, PlanOptions{TopologyFunc: topologyStep.run})
		if err != nil {
			t.Fatalf("RunPlan() error = %v", err)
		}
		wantUsage := llm.TokenUsage{TokensIn: 20, TokensOut: 40, CacheTokens: 6}
		wantCost, ok := llm.CostUSD(wantUsage, llm.DefaultModel)
		if !ok {
			t.Fatal("default model has no price")
		}
		if len(topologyStep.options) != 1 {
			t.Fatalf("topology options calls = %d, want 1", len(topologyStep.options))
		}
		opts := topologyStep.options[0]
		if opts.Prompt != "two exporters" || opts.Model != llm.DefaultModel || opts.Retries != 1 || opts.Usage != wantUsage || opts.CostUSD == nil || *opts.CostUSD != wantCost {
			t.Errorf("topology options metadata = prompt %q, model %q, retries %d, usage %#v, cost %v",
				opts.Prompt, opts.Model, opts.Retries, opts.Usage, opts.CostUSD)
		}
		if result.Topology.Manifest.Prompt != "two exporters" || result.Topology.Manifest.Model != llm.DefaultModel || result.Topology.Manifest.Retries != 1 || result.Topology.Manifest.Usage != wantUsage || result.Topology.Manifest.CostUSD == nil || *result.Topology.Manifest.CostUSD != wantCost {
			t.Errorf("result topology manifest metadata = %#v", result.Topology.Manifest)
		}
		stored, err := manifest.LoadTopology(manifestPath)
		if err != nil {
			t.Fatalf("load stored topology manifest: %v", err)
		}
		if stored.Prompt != "two exporters" || stored.Model != llm.DefaultModel || stored.Retries != 1 || stored.Usage != wantUsage || stored.CostUSD == nil || *stored.CostUSD != wantCost {
			t.Errorf("stored topology manifest metadata = %#v", stored)
		}
	})
}
