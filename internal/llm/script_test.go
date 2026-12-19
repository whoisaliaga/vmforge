package llm

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/anthropics/anthropic-sdk-go"
)

func TestStripScriptCodeFences(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  string
	}{
		{name: "plain", input: "apt-get update\n", want: "apt-get update\n"},
		{name: "bash", input: "```bash\napt-get update\napt-get install -y nginx\n```\n", want: "apt-get update\napt-get install -y nginx\n"},
		{name: "sh", input: "```sh\nsystemctl enable --now nginx\n```", want: "systemctl enable --now nginx\n"},
		{name: "unlabelled", input: "```\nid\n```", want: "id\n"},
		{name: "inner fences preserved", input: "```bash\ncat > /tmp/example <<'EOF'\n```\nEOF\n```", want: "cat > /tmp/example <<'EOF'\n```\nEOF\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := stripScriptCodeFences(tt.input); got != tt.want {
				t.Errorf("stripScriptCodeFences() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestClaudeGenerateScriptUsesPlainTextAndTracksTokenUsage(t *testing.T) {
	service := &recordingMessageService{response: &anthropic.Message{
		Content: []anthropic.ContentBlockUnion{{Type: "text", Text: "```bash\napt-get update\n```"}},
		Usage:   anthropic.Usage{InputTokens: 10, CacheCreationInputTokens: 2, CacheReadInputTokens: 3, OutputTokens: 7},
	}}
	generator := &Claude{messages: service, model: anthropic.Model("test-model")}
	script, err := generator.GenerateScript(context.Background(), "Servidor con Nginx")
	if err != nil {
		t.Fatalf("GenerateScript() error = %v", err)
	}
	if script != "apt-get update\n" {
		t.Errorf("GenerateScript() = %q, want script without fences", script)
	}
	if len(service.params.Tools) != 0 {
		t.Errorf("script request unexpectedly uses tools: %#v", service.params.Tools)
	}
	if len(service.params.System) != 1 || !strings.Contains(strings.ToLower(service.params.System[0].Text), "bash") {
		t.Errorf("script request system prompt = %#v, want direct bash instructions", service.params.System)
	}
	usage := generator.Usage()
	if usage.TokensIn != 15 || usage.TokensOut != 7 {
		t.Errorf("Usage() = %#v, want 15 input and 7 output tokens", usage)
	}
}

func TestClaudeGenerateScriptRejectsEmptyResponse(t *testing.T) {
	service := &recordingMessageService{response: &anthropic.Message{}}
	generator := &Claude{messages: service, model: DefaultModel}
	if _, err := generator.GenerateScript(context.Background(), "prompt"); err == nil || !strings.Contains(err.Error(), "text") {
		t.Fatalf("GenerateScript() error = %v, want missing text error", err)
	}

	wantErr := errors.New("API unavailable")
	service = &recordingMessageService{err: wantErr}
	generator = &Claude{messages: service, model: DefaultModel}
	if _, err := generator.GenerateScript(context.Background(), "prompt"); !errors.Is(err, wantErr) {
		t.Fatalf("GenerateScript() API error = %v, want wrapped error", err)
	}
}

func TestFakeScriptGenerator(t *testing.T) {
	generator := NewFakeScriptGenerator(FakeScriptResponse{Script: "one\n"}, FakeScriptResponse{Script: "two\n"})
	first, err := generator.GenerateScript(context.Background(), "first prompt")
	if err != nil {
		t.Fatal(err)
	}
	second, err := generator.GenerateScript(context.Background(), "second prompt")
	if err != nil {
		t.Fatal(err)
	}
	if first != "one\n" || second != "two\n" || !reflect.DeepEqual(generator.Calls, []string{"first prompt", "second prompt"}) {
		t.Errorf("fake script responses/calls = %q/%q/%v", first, second, generator.Calls)
	}
	if _, err := generator.GenerateScript(context.Background(), "third"); err == nil {
		t.Fatal("exhausted FakeScriptGenerator error = nil")
	}
}
