// Package llm isolates VM specification generation behind a narrow interface.
package llm

import (
	"context"

	"github.com/judainho/vmforge/internal/spec"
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

// ModelIdentifier is implemented by generators that expose their resolved model.
type ModelIdentifier interface {
	Model() string
}
