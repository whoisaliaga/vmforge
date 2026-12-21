package eval

import (
	"context"
	"time"

	"github.com/whoisaliaga/vmforge/internal/llm"
	"github.com/whoisaliaga/vmforge/internal/pipeline"
)

// VMForgeArm evaluates the typed-spec pipeline, including its bounded retries.
type VMForgeArm struct {
	generator llm.SpecGenerator
	options   pipeline.Options
}

// NewVMForgeArm constructs the declarative evaluation arm.
func NewVMForgeArm(generator llm.SpecGenerator, options pipeline.Options) *VMForgeArm {
	return &VMForgeArm{generator: generator, options: options}
}

// Name returns the stable report identifier.
func (a *VMForgeArm) Name() string { return "vmforge" }

// Run maps the complete pipeline result, including dry-validation failures,
// into the common evaluation metrics.
func (a *VMForgeArm) Run(ctx context.Context, prompt Prompt) (result PromptResult, returnErr error) {
	started := time.Now()
	defer func() { result.Duration = time.Since(started) }()
	result.ID = prompt.ID
	result.Arm = a.Name()

	built, err := pipeline.RunPrompt(ctx, prompt.Text, a.generator, a.options)
	result.Verified = built.Verified
	result.Attempts = built.Attempts
	if built.Attempts > 0 {
		result.Retries = built.Attempts - 1
	}
	result.FirstAttemptSuccess = built.Verified && built.Attempts == 1
	result.TokensIn = built.TokensIn
	result.TokensOut = built.TokensOut
	result.CacheTokens = built.CacheTokens
	result.CostUSD = built.Manifest.CostUSD
	result.PolicyViolationsBlocked = built.PolicyViolationsBlocked
	return result, err
}
