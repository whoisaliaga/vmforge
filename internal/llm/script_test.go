package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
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

func TestClientGenerateScriptUsesPlainCompletionAndTracksUsage(t *testing.T) {
	var request chatRequest
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Errorf("decode request: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		response := fmt.Sprintf(`{"choices":[{"message":{"content":%s}}],"usage":{"prompt_tokens":15,"completion_tokens":7,"prompt_tokens_details":{"cached_tokens":3}}}`, mustJSONString(t, "```bash\napt-get update\n```"))
		_, _ = w.Write([]byte(response))
	}))
	defer server.Close()
	t.Setenv("LLM_BASE_URL", server.URL)
	t.Setenv("LLM_API_KEY", "test-key")
	t.Setenv("VMFORGE_MODEL", "")
	client, err := NewClient(Options{Model: "test-model"})
	if err != nil {
		t.Fatal(err)
	}

	script, err := client.GenerateScript(context.Background(), "Servidor con Nginx")
	if err != nil {
		t.Fatalf("GenerateScript() error = %v", err)
	}
	if script != "apt-get update\n" {
		t.Errorf("GenerateScript() = %q, want script without fences", script)
	}
	if request.Model != "test-model" || len(request.Tools) != 0 || request.ToolChoice != nil {
		t.Errorf("script request unexpectedly uses tools or wrong model: %#v", request)
	}
	if len(request.Messages) != 2 || !strings.Contains(strings.ToLower(request.Messages[0].Content), "bash") || !strings.Contains(request.Messages[1].Content, "Servidor con Nginx") {
		t.Errorf("script request messages = %#v, want direct bash instructions and prompt", request.Messages)
	}
	if usage := client.Usage(); usage != (TokenUsage{TokensIn: 15, TokensOut: 7, CacheTokens: 3}) {
		t.Errorf("Usage() = %#v, want mapped script tokens", usage)
	}
}

func TestClientGenerateScriptRejectsEmptyResponse(t *testing.T) {
	client := newClientWithResponse(t, `{"choices":[{"message":{"content":""}}]}`)
	if _, err := client.GenerateScript(context.Background(), "prompt"); err == nil || !strings.Contains(err.Error(), "text") {
		t.Fatalf("GenerateScript() error = %v, want missing text error", err)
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
