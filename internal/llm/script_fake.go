package llm

import (
	"context"
	"fmt"
)

// FakeScriptResponse is one deterministic response returned by FakeScriptGenerator.
type FakeScriptResponse struct {
	Script string
	Err    error
}

// FakeScriptGenerator returns scripted bash responses without network access.
type FakeScriptGenerator struct {
	Responses []FakeScriptResponse
	Calls     []string
}

// NewFakeScriptGenerator constructs a deterministic script generator.
func NewFakeScriptGenerator(responses ...FakeScriptResponse) *FakeScriptGenerator {
	return &FakeScriptGenerator{Responses: responses}
}

// GenerateScript records the prompt and returns the corresponding response.
func (f *FakeScriptGenerator) GenerateScript(_ context.Context, prompt string) (string, error) {
	call := len(f.Calls)
	f.Calls = append(f.Calls, prompt)
	if call >= len(f.Responses) {
		return "", fmt.Errorf("fake script generator has no response for call %d", call+1)
	}
	response := f.Responses[call]
	return response.Script, response.Err
}
