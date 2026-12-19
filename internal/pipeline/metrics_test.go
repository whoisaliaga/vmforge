package pipeline

import (
	"context"
	"testing"

	"github.com/judainho/vmforge/internal/llm"
	"github.com/judainho/vmforge/internal/spec"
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
	return generated, err
}

func (g *usageGenerator) Usage() llm.TokenUsage { return g.usage }

func TestRunPromptRecordsTokenUsageDelta(t *testing.T) {
	generator := &usageGenerator{FakeGenerator: llm.NewFakeGenerator(llm.FakeResponse{Spec: promptTestSpec("web")})}
	builder := &fakeBuildStep{results: []Result{passingResult()}}

	result, err := RunPrompt(context.Background(), "prompt", generator, Options{Build: builder.build})
	if err != nil {
		t.Fatalf("RunPrompt() error = %v", err)
	}
	if result.TokensIn != 11 || result.TokensOut != 22 {
		t.Errorf("RunPrompt() token usage = %d/%d, want 11/22", result.TokensIn, result.TokensOut)
	}
}
