// Package llm isolates VM specification generation behind a narrow interface.
package llm

import (
	"context"

	"github.com/whoisaliaga/vmforge/internal/spec"
)

// FailureClass identifies the pipeline stage that rejected a generated spec.
type FailureClass string

const (
	// FailureValidation identifies a spec schema or semantic validation failure.
	FailureValidation FailureClass = "validation"
	// FailurePolicy identifies a security policy violation.
	FailurePolicy FailureClass = "policy"
	// FailureCheck identifies a behavioral verification check failure.
	FailureCheck FailureClass = "check"
)

// FeedbackItem is one structured failure returned to the generator for correction.
// Validation and policy failures use Field, Rule, and Message. Check failures use
// ID, Expected, and Observed.
type FeedbackItem struct {
	Class    FailureClass `json:"class"`
	Node     string       `json:"node,omitempty"`
	Field    string       `json:"field,omitempty"`
	Rule     string       `json:"rule,omitempty"`
	Message  string       `json:"message,omitempty"`
	ID       string       `json:"id,omitempty"`
	Expected string       `json:"expected,omitempty"`
	Observed string       `json:"observed,omitempty"`
}

// SpecGenerator translates a natural-language request and optional correction
// feedback into a typed VM specification. It never builds or executes anything.
type SpecGenerator interface {
	Generate(ctx context.Context, prompt string, feedback []FeedbackItem) (spec.VMSpec, error)
}

// ScriptGenerator translates a natural-language request directly into a bash
// script. It does not execute the script or perform verification.
type ScriptGenerator interface {
	GenerateScript(ctx context.Context, prompt string) (string, error)
}

// TokenUsage contains the billable token totals reported by a generator.
type TokenUsage struct {
	TokensIn    int64 `json:"tokens_in"`
	TokensOut   int64 `json:"tokens_out"`
	CacheTokens int64 `json:"cache_tokens"`
}

// UsageReporter is implemented by generators that expose cumulative API usage.
type UsageReporter interface {
	Usage() TokenUsage
}

// ModelIdentifier is implemented by generators that expose their resolved model.
type ModelIdentifier interface {
	Model() string
}
