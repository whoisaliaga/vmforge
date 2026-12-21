package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/whoisaliaga/vmforge/internal/catalog"
	"github.com/whoisaliaga/vmforge/internal/llm"
	"github.com/whoisaliaga/vmforge/internal/manifest"
	"github.com/whoisaliaga/vmforge/internal/pipeline"
	"github.com/whoisaliaga/vmforge/internal/spec"
	"github.com/whoisaliaga/vmforge/internal/topology"
	"github.com/whoisaliaga/vmforge/internal/verify"
)

type cliFakePlanner struct {
	model    string
	usage    llm.TokenUsage
	plans    []llm.Plan
	plansErr error
	calls    []string
	feedback [][]llm.FeedbackItem
}

func newCLIFakePlanner(plans ...llm.Plan) *cliFakePlanner {
	return &cliFakePlanner{model: llm.DefaultModel, plans: plans}
}

func (p *cliFakePlanner) Plan(_ context.Context, prompt string, feedback []llm.FeedbackItem) (llm.Plan, error) {
	index := len(p.calls)
	p.calls = append(p.calls, prompt)
	p.feedback = append(p.feedback, append([]llm.FeedbackItem(nil), feedback...))
	p.usage.TokensIn += 100
	p.usage.TokensOut += 50
	p.usage.CacheTokens += 20
	if p.plansErr != nil {
		return llm.Plan{}, p.plansErr
	}
	if index >= len(p.plans) {
		return llm.Plan{}, errors.New("fake planner has no plan")
	}
	return p.plans[index], nil
}

func (p *cliFakePlanner) Model() string         { return p.model }
func (p *cliFakePlanner) Usage() llm.TokenUsage { return p.usage }

func cliPlanSpec() spec.VMSpec {
	return spec.VMSpec{
		Name: "web", Base: spec.SupportedBase,
		Resources: spec.Resources{CPUs: 2, MemoryMB: 2048, DiskGB: 20},
		Packages:  []string{"nginx"}, Users: []spec.User{{Name: "deploy", SSHKeys: []string{}}},
		Services: []string{"nginx"},
		Firewall: spec.Firewall{Default: "deny", Allow: []spec.FirewallRule{{Port: 22, Proto: "tcp"}}},
		Network:  spec.Network{Interfaces: []spec.Interface{{Name: "eth0", Mode: "dhcp"}}},
	}
}

func cliPlanTopology(role string) topology.Topology {
	return topology.Topology{
		Name: "tiny",
		Networks: []topology.Network{{
			Name: "lab", Kind: "isolated", CIDR: "10.10.0.0/24",
		}},
		Nodes: []topology.Node{{
			Name:      "exporter",
			Role:      role,
			Resources: spec.Resources{CPUs: 1, MemoryMB: 512, DiskGB: 5},
			Networks:  []string{"lab"},
		}},
	}
}

func runWithPlanner(t *testing.T, planner llm.Planner, args ...string) (int, string, string) {
	t.Helper()
	root := newRootCommandWithPlanner(func(model string) (llm.Planner, error) {
		return planner, nil
	})
	var stdout, stderr bytes.Buffer
	root.SetOut(&stdout)
	root.SetErr(&stderr)
	root.SetArgs(args)
	err := root.Execute()
	if err == nil {
		return 0, stdout.String(), stderr.String()
	}
	if errors.Is(err, errValidation) || errors.Is(err, errVerification) || errors.Is(err, errUnsupported) {
		return 1, stdout.String(), stderr.String()
	}
	return 1, stdout.String(), stderr.String() + err.Error() + "\n"
}

func TestSpecCommandPlansTopologyOnceAsJSON(t *testing.T) {
	want := cliPlanTopology("node-exporter")
	planner := newCLIFakePlanner(llm.Plan{Kind: llm.PlanTopology, Topology: want})
	root := newRootCommandWithPlanner(func(model string) (llm.Planner, error) {
		if model != "test-model" {
			t.Errorf("model = %q, want test-model", model)
		}
		return planner, nil
	})
	var stdout, stderr bytes.Buffer
	root.SetOut(&stdout)
	root.SetErr(&stderr)
	root.SetArgs([]string{"spec", "--model", "test-model", "exporters"})
	if err := root.Execute(); err != nil {
		t.Fatalf("spec command error = %v, stderr %q", err, stderr.String())
	}
	if len(planner.calls) != 1 || planner.calls[0] != "exporters" || len(planner.feedback[0]) != 0 {
		t.Fatalf("planner calls = %#v, want one plan without feedback", planner.calls)
	}
	var got topology.Topology
	if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
		t.Fatalf("spec topology output is not JSON: %v\n%s", err, stdout.String())
	}
	if got.Name != want.Name || len(got.Nodes) != 1 || got.Nodes[0].Role != "node-exporter" {
		t.Errorf("spec topology output = %#v, want %#v", got, want)
	}
	wantStderr := "tokens: 100 in, 50 out, 20 cache; cost: $0.000034\n"
	if stderr.String() != wantStderr {
		t.Errorf("spec stderr = %q, want %q", stderr.String(), wantStderr)
	}
}

func TestSpecCommandReportsTopologyDryValidationErrors(t *testing.T) {
	planner := newCLIFakePlanner(llm.Plan{Kind: llm.PlanTopology, Topology: cliPlanTopology("nope")})
	var stdout, stderr bytes.Buffer
	root := newRootCommandWithPlanner(func(string) (llm.Planner, error) { return planner, nil })
	root.SetOut(&stdout)
	root.SetErr(&stderr)
	root.SetArgs([]string{"spec", "bad topology"})
	if err := root.Execute(); !errors.Is(err, errValidation) {
		t.Fatalf("spec command error = %v, want errValidation", err)
	}
	if len(planner.calls) != 1 {
		t.Errorf("planner calls = %d, want 1 (plans once)", len(planner.calls))
	}
	if stdout.String() != "" {
		t.Errorf("spec invalid stdout = %q, want empty", stdout.String())
	}
	if !strings.Contains(stderr.String(), `nodes[0].role: unknown role "nope"`) {
		t.Errorf("spec stderr = %q, want structured validation error", stderr.String())
	}
	if !strings.Contains(stderr.String(), "tokens: 100 in, 50 out, 20 cache") {
		t.Errorf("spec stderr = %q, want usage line", stderr.String())
	}
}

func TestSpecCommandReportsUnsupported(t *testing.T) {
	planner := newCLIFakePlanner(llm.Plan{
		Kind:        llm.PlanUnsupported,
		Unsupported: &llm.Unsupported{Reason: "no database role", Closest: []string{"node-exporter"}},
	})
	var stdout, stderr bytes.Buffer
	root := newRootCommandWithPlanner(func(string) (llm.Planner, error) { return planner, nil })
	root.SetOut(&stdout)
	root.SetErr(&stderr)
	root.SetArgs([]string{"spec", "deploy postgres"})
	if err := root.Execute(); !errors.Is(err, errUnsupported) {
		t.Fatalf("spec command error = %v, want errUnsupported", err)
	}
	if len(planner.calls) != 1 || stdout.String() != "" {
		t.Errorf("calls/stdout = %d/%q, want 1/empty", len(planner.calls), stdout.String())
	}
	for _, fragment := range []string{"unsupported: no database role", "closest roles: node-exporter", "tokens: 100 in, 50 out, 20 cache"} {
		if !strings.Contains(stderr.String(), fragment) {
			t.Errorf("spec unsupported stderr = %q, want fragment %q", stderr.String(), fragment)
		}
	}
}

func TestBuildPromptUnsupportedExitsOneWithoutBuilding(t *testing.T) {
	planner := newCLIFakePlanner(llm.Plan{
		Kind:        llm.PlanUnsupported,
		Unsupported: &llm.Unsupported{Reason: "no database role", Closest: []string{"node-exporter", "node-exporter"}},
	})
	code, stdout, stderr := runWithPlanner(t, planner, "build", "deploy postgres")
	if code != 1 {
		t.Fatalf("build unsupported code = %d, want 1; stderr %q", code, stderr)
	}
	if len(planner.calls) != 1 {
		t.Errorf("planner calls = %d, want 1", len(planner.calls))
	}
	if stdout != "" {
		t.Errorf("build unsupported stdout = %q, want empty", stdout)
	}
	for _, fragment := range []string{"unsupported: no database role", "closest roles: node-exporter, node-exporter", "tokens: 100 in, 50 out, 20 cache"} {
		if !strings.Contains(stderr, fragment) {
			t.Errorf("build unsupported stderr = %q, want fragment %q", stderr, fragment)
		}
	}
}

func TestBuildPromptSpecAndTopologySummariesWithUsage(t *testing.T) {
	cost := 0.03364

	t.Run("spec", func(t *testing.T) {
		planner := newCLIFakePlanner()
		root := newRootCommandWithPlannerAndExecutor(func(string) (llm.Planner, error) { return planner, nil },
			func(context.Context, string, llm.Planner, *catalog.Catalog, pipeline.PlanOptions) (pipeline.PlanResult, error) {
				buildResult := pipeline.Result{
					ImagePath: "web.qcow2", ManifestPath: "web.qcow2.manifest.json", Verified: true, Attempts: 1,
					TokensIn: 100000, TokensOut: 50000, CacheTokens: 20000,
					Checks:   []verify.Check{{ID: "svc.nginx.service", Passed: true}},
					Manifest: manifest.Manifest{CostUSD: &cost},
				}
				return pipeline.PlanResult{Kind: llm.PlanSpec, Build: &buildResult}, nil
			})
		var stdout, stderr bytes.Buffer
		root.SetOut(&stdout)
		root.SetErr(&stderr)
		root.SetArgs([]string{"build", "Ubuntu with Nginx"})
		if err := root.Execute(); err != nil {
			t.Fatalf("build spec error = %v, stderr %q", err, stderr.String())
		}
		for _, fragment := range []string{"image: web.qcow2", "verified: true", "tokens: 100000 in, 50000 out, 20000 cache; cost: $0.033640", "checks: 1 passed, 0 failed"} {
			if !strings.Contains(stdout.String(), fragment) {
				t.Errorf("build spec stdout = %q, want fragment %q", stdout.String(), fragment)
			}
		}
	})

	t.Run("topology", func(t *testing.T) {
		planner := newCLIFakePlanner()
		root := newRootCommandWithPlannerAndExecutor(func(string) (llm.Planner, error) { return planner, nil },
			func(context.Context, string, llm.Planner, *catalog.Catalog, pipeline.PlanOptions) (pipeline.PlanResult, error) {
				topologyResult := pipeline.TopologyResult{
					Dir: "out/lab", ManifestPath: "out/lab/manifest.json", Verified: true,
					Checks: []verify.Check{{ID: "exporter/svc.node_exporter.service", Passed: true}},
					Manifest: manifest.TopologyManifest{
						Version: manifest.TopologyVersion,
						Usage:   llm.TokenUsage{TokensIn: 100, TokensOut: 50, CacheTokens: 20},
						CostUSD: &cost,
						Nodes:   []manifest.TopologyNodeManifest{{Name: "exporter", Image: "exporter.qcow2"}},
					},
				}
				return pipeline.PlanResult{Kind: llm.PlanTopology, Topology: &topologyResult}, nil
			})
		var stdout, stderr bytes.Buffer
		root.SetOut(&stdout)
		root.SetErr(&stderr)
		root.SetArgs([]string{"build", "two exporters"})
		if err := root.Execute(); err != nil {
			t.Fatalf("build topology error = %v, stderr %q", err, stderr.String())
		}
		for _, fragment := range []string{"topology: out/lab", "manifest: out/lab/manifest.json", "verified: true", "node exporter: out/lab/exporter.qcow2", "tokens: 100 in, 50 out, 20 cache; cost: $0.033640", "checks: 1 passed, 0 failed"} {
			if !strings.Contains(stdout.String(), fragment) {
				t.Errorf("build topology stdout = %q, want fragment %q", stdout.String(), fragment)
			}
		}
	})
}

func TestBuildPromptAsBuiltFailureListsChecksAndExitsOne(t *testing.T) {
	cost := 0.03364
	planner := newCLIFakePlanner()
	root := newRootCommandWithPlannerAndExecutor(func(string) (llm.Planner, error) { return planner, nil },
		func(context.Context, string, llm.Planner, *catalog.Catalog, pipeline.PlanOptions) (pipeline.PlanResult, error) {
			buildResult := pipeline.Result{
				ImagePath: "web.qcow2", ManifestPath: "web.qcow2.manifest.json", Verified: false, Attempts: 1,
				TokensIn: 100000, TokensOut: 50000, CacheTokens: 20000,
				Checks: []verify.Check{{ID: "svc.nginx.service", Passed: true}},
				AsBuiltChecks: []verify.Check{
					{ID: "svc.nginx.service", Passed: true},
					{ID: "pkg.nginx", Expected: "install ok installed", Observed: "not installed", Passed: false},
				},
				Manifest: manifest.Manifest{CostUSD: &cost},
			}
			return pipeline.PlanResult{Kind: llm.PlanSpec, Build: &buildResult}, nil
		})
	var stdout, stderr bytes.Buffer
	root.SetOut(&stdout)
	root.SetErr(&stderr)
	root.SetArgs([]string{"build", "Ubuntu with Nginx"})
	err := root.Execute()
	if !errors.Is(err, errVerification) {
		t.Fatalf("build as-built failure error = %v, want errVerification; stderr %q", err, stderr.String())
	}
	for _, fragment := range []string{
		"verified: false",
		"failed as-built: pkg.nginx",
		"  expected: install ok installed",
		"  observed: not installed",
		"as-built: 1 passed, 1 failed",
	} {
		if !strings.Contains(stdout.String(), fragment) {
			t.Errorf("build spec stdout = %q, want fragment %q", stdout.String(), fragment)
		}
	}
}
