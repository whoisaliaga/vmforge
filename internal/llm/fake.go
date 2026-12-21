package llm

import (
	"context"
	"fmt"

	"github.com/whoisaliaga/vmforge/internal/spec"
)

// FakeResponse is one deterministic response returned by FakeGenerator.
type FakeResponse struct {
	Spec spec.VMSpec
	Err  error
}

// FakeCall records the input to one FakeGenerator call.
type FakeCall struct {
	Prompt   string
	Feedback []FeedbackItem
}

// FakeGenerator returns scripted responses without network access.
type FakeGenerator struct {
	ModelID   string
	Responses []FakeResponse
	Calls     []FakeCall
}

// NewFakeGenerator constructs a deterministic generator with scripted responses.
func NewFakeGenerator(responses ...FakeResponse) *FakeGenerator {
	return &FakeGenerator{ModelID: "fake", Responses: responses}
}

// Generate records the call and returns the corresponding scripted response.
func (f *FakeGenerator) Generate(_ context.Context, prompt string, feedback []FeedbackItem) (spec.VMSpec, error) {
	call := len(f.Calls)
	f.Calls = append(f.Calls, FakeCall{Prompt: prompt, Feedback: append([]FeedbackItem(nil), feedback...)})
	if call >= len(f.Responses) {
		return spec.VMSpec{}, fmt.Errorf("fake generator has no response for call %d", call+1)
	}
	response := f.Responses[call]
	return response.Spec, response.Err
}

// Model returns the model identifier recorded by the pipeline manifest.
func (f *FakeGenerator) Model() string {
	return f.ModelID
}
