package pipeline

import (
	"context"
	"errors"
	"fmt"
	"reflect"

	"github.com/whoisaliaga/vmforge/internal/llm"
	"github.com/whoisaliaga/vmforge/internal/manifest"
	"github.com/whoisaliaga/vmforge/internal/policy"
	"github.com/whoisaliaga/vmforge/internal/spec"
)

const maxPromptAttempts = 3

// DryValidate applies schema validation and security policy without building or
// booting anything, returning structured feedback in deterministic order.
func DryValidate(input spec.VMSpec) []llm.FeedbackItem {
	var feedback []llm.FeedbackItem
	for _, validationError := range spec.Validate(input) {
		feedback = append(feedback, llm.FeedbackItem{
			Class: llm.FailureValidation, Field: validationError.Field, Message: validationError.Message,
		})
	}
	for _, violation := range policy.Default().Check(input) {
		feedback = append(feedback, llm.FeedbackItem{
			Class: llm.FailurePolicy, Field: violation.Field, Rule: violation.Rule, Message: violation.Message,
		})
	}
	return feedback
}

// RunPrompt generates, dry-validates, builds, and verifies a spec, returning
// structured failures to the generator for at most three total attempts.
// Verification failures return the last non-verified Result without an error;
// generation, validation-exhaustion, manifest, and operational build failures
// return an error.
func RunPrompt(ctx context.Context, prompt string, generator llm.SpecGenerator, opts Options) (result Result, returnErr error) {
	if generator == nil {
		return Result{}, fmt.Errorf("spec generator is required")
	}
	attempts := 0
	policyViolationsBlocked := 0
	model := ""
	if identified, ok := generator.(llm.ModelIdentifier); ok {
		model = identified.Model()
	}
	var usageBefore llm.TokenUsage
	usageReporter, reportsUsage := generator.(llm.UsageReporter)
	if reportsUsage {
		usageBefore = usageReporter.Usage()
	}
	defer func() {
		result.Attempts = attempts
		result.PolicyViolationsBlocked = policyViolationsBlocked
		if reportsUsage {
			usageAfter := usageReporter.Usage()
			result.TokensIn = usageAfter.TokensIn - usageBefore.TokensIn
			result.TokensOut = usageAfter.TokensOut - usageBefore.TokensOut
			result.CacheTokens = usageAfter.CacheTokens - usageBefore.CacheTokens
			result.Manifest.Usage = llm.TokenUsage{
				TokensIn: result.TokensIn, TokensOut: result.TokensOut, CacheTokens: result.CacheTokens,
			}
			if cost, ok := llm.CostUSD(result.Manifest.Usage, model); ok {
				result.Manifest.CostUSD = &cost
			} else {
				result.Manifest.CostUSD = nil
			}
		}
		if result.ManifestPath != "" {
			if err := manifest.Save(result.ManifestPath, result.Manifest); err != nil {
				saveErr := fmt.Errorf("record prompt manifest: %w", err)
				if returnErr != nil {
					returnErr = errors.Join(returnErr, saveErr)
				} else {
					returnErr = saveErr
				}
			}
		}
	}()

	build := opts.Build
	if build == nil {
		build = RunBuild
	}
	var feedback []llm.FeedbackItem
	var lastBuiltSpec spec.VMSpec
	var lastResult Result
	hasBuild := false
	for attempt := 1; attempt <= maxPromptAttempts; attempt++ {
		attempts = attempt
		generated, err := generator.Generate(ctx, prompt, feedback)
		if err != nil {
			return lastResult, fmt.Errorf("generate VM spec on attempt %d: %w", attempt, err)
		}
		if failures := DryValidate(generated); len(failures) > 0 {
			for _, failure := range failures {
				if failure.Class == llm.FailurePolicy {
					policyViolationsBlocked++
				}
			}
			feedback = failures
			if attempt == maxPromptAttempts {
				return lastResult, fmt.Errorf("prompt did not produce a valid VM spec after %d attempts", maxPromptAttempts)
			}
			continue
		}

		// A passing build returns immediately, so an existing build here is a
		// failed one. Repeating its spec cannot change the verification result.
		if hasBuild && reflect.DeepEqual(generated, lastBuiltSpec) {
			annotatePromptManifest(&lastResult, prompt, model, attempt-1)
			return lastResult, nil
		}

		result, err := build(ctx, generated, opts)
		if err != nil {
			return Result{}, fmt.Errorf("build VM spec on attempt %d: %w", attempt, err)
		}
		hasBuild = true
		lastBuiltSpec = generated
		lastResult = result
		annotatePromptManifest(&lastResult, prompt, model, attempt-1)
		if lastResult.Verified {
			return lastResult, nil
		}

		feedback = feedback[:0]
		for _, check := range lastResult.Checks {
			if !check.Passed {
				feedback = append(feedback, llm.FeedbackItem{
					Class: llm.FailureCheck, ID: check.ID, Expected: check.Expected, Observed: check.Observed,
				})
			}
		}
	}
	return lastResult, nil
}

func annotatePromptManifest(result *Result, prompt, model string, retries int) {
	result.Manifest.Prompt = prompt
	result.Manifest.Model = model
	result.Manifest.Retries = retries
	result.Manifest.Verified = result.Verified
}
