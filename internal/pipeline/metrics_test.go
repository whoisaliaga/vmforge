package pipeline

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/whoisaliaga/vmforge/internal/llm"
	"github.com/whoisaliaga/vmforge/internal/manifest"
	"github.com/whoisaliaga/vmforge/internal/spec"
)

func TestRunPromptRecordsAttemptsAndBlockedPolicyViolations(t *testing.T) {
	invalid := promptTestSpec("invalid-policy")
	invalid.Firewall.Default = "allow"
	generator := llm.NewFakeGenerator(llm.FakeResponse{Spec: invalid}, llm.FakeResponse{Spec: promptTestSpec("corrected")})
	builder := &fakeBuildStep{results: []Result{passingResult()}}

	result, err := RunPrompt(context.Background(), "prompt", generator, Options{Build: builder.build})
	if err != nil {
		t.Fatalf("RunPrompt() error = %v", err)
	}
	if result.Attempts != 2 || result.PolicyViolationsBlocked != 1 || result.Manifest.Retries != 1 {
		t.Errorf("RunPrompt() metrics = attempts %d, blocked %d, retries %d; want 2/1/1", result.Attempts, result.PolicyViolationsBlocked, result.Manifest.Retries)
	}
}

func TestRunPromptReturnsCountersAfterPolicyExhaustion(t *testing.T) {
	invalid := promptTestSpec("invalid-policy")
	invalid.Firewall.Default = "allow"
	generator := llm.NewFakeGenerator(
		llm.FakeResponse{Spec: invalid},
		llm.FakeResponse{Spec: invalid},
		llm.FakeResponse{Spec: invalid},
	)
	builder := &fakeBuildStep{}

	result, err := RunPrompt(context.Background(), "prompt", generator, Options{Build: builder.build})
	if err == nil {
		t.Fatal("RunPrompt() error = nil, want policy exhaustion")
	}
	if result.Attempts != 3 || result.PolicyViolationsBlocked != 3 || result.Verified || len(builder.calls) != 0 {
		t.Errorf("RunPrompt() exhausted result = %#v, builds = %d; want attempts 3 and blocked 3 without builds", result, len(builder.calls))
	}
}

type usageGenerator struct {
	*llm.FakeGenerator
	usage llm.TokenUsage
}

func (g *usageGenerator) Generate(ctx context.Context, prompt string, feedback []llm.FeedbackItem) (spec.VMSpec, error) {
	generated, err := g.FakeGenerator.Generate(ctx, prompt, feedback)
	g.usage.TokensIn += 11
	g.usage.TokensOut += 22
	g.usage.CacheTokens += 3
	return generated, err
}

func (g *usageGenerator) Usage() llm.TokenUsage { return g.usage }

func TestRunPromptRecordsTokenUsageDelta(t *testing.T) {
	generator := &usageGenerator{FakeGenerator: llm.NewFakeGenerator(llm.FakeResponse{Spec: promptTestSpec("web")})}
	generator.ModelID = llm.DefaultModel
	buildResult := passingResult()
	buildResult.ManifestPath = filepath.Join(t.TempDir(), "web.qcow2.manifest.json")
	builder := &fakeBuildStep{results: []Result{buildResult}}

	result, err := RunPrompt(context.Background(), "prompt", generator, Options{Build: builder.build})
	if err != nil {
		t.Fatalf("RunPrompt() error = %v", err)
	}
	if result.TokensIn != 11 || result.TokensOut != 22 || result.CacheTokens != 3 {
		t.Errorf("RunPrompt() token usage = %d/%d/%d, want 11/22/3", result.TokensIn, result.TokensOut, result.CacheTokens)
	}
	wantUsage := llm.TokenUsage{TokensIn: 11, TokensOut: 22, CacheTokens: 3}
	if result.Manifest.Usage != wantUsage {
		t.Errorf("manifest usage = %#v, want %#v", result.Manifest.Usage, wantUsage)
	}
	wantCost, ok := llm.CostUSD(wantUsage, llm.DefaultModel)
	if !ok || result.Manifest.CostUSD == nil || *result.Manifest.CostUSD != wantCost {
		t.Errorf("manifest cost = %v, want %f", result.Manifest.CostUSD, wantCost)
	}
	stored, err := manifest.Load(buildResult.ManifestPath)
	if err != nil {
		t.Fatalf("load stored manifest: %v", err)
	}
	if stored.Usage != wantUsage || stored.CostUSD == nil || *stored.CostUSD != wantCost {
		t.Errorf("stored usage/cost = %#v/%v, want %#v/%f", stored.Usage, stored.CostUSD, wantUsage, wantCost)
	}
}
