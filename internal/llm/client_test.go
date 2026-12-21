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

	"github.com/whoisaliaga/vmforge/internal/spec"
)

func validLLMSpec() spec.VMSpec {
	return spec.VMSpec{
		Name:      "web-deploy",
		Base:      spec.SupportedBase,
		Resources: spec.Resources{CPUs: 2, MemoryMB: 2048, DiskGB: 20},
		Packages:  []string{"nginx"},
		Users:     []spec.User{{Name: "deploy", SSHKeys: []string{}, Sudo: false}},
		Services:  []string{"nginx"},
		Firewall:  spec.Firewall{Default: "deny", Allow: []spec.FirewallRule{{Port: 22, Proto: "tcp"}}},
		Network:   spec.Network{Interfaces: []spec.Interface{{Name: "eth0", Mode: "dhcp"}}},
	}
}

func TestNewClientResolvesConfigurationAndRequiresAPIKey(t *testing.T) {
	t.Setenv("LLM_API_KEY", "")
	t.Setenv("LLM_BASE_URL", "")
	t.Setenv("VMFORGE_MODEL", "")
	if _, err := NewClient(Options{}); err == nil || !strings.Contains(err.Error(), "LLM_API_KEY") {
		t.Fatalf("NewClient() error = %v, want clear LLM_API_KEY error", err)
	}

	client, err := NewClient(Options{APIKey: "test-key"})
	if err != nil {
		t.Fatalf("NewClient(default configuration) error = %v", err)
	}
	if client.Model() != DefaultModel {
		t.Errorf("default Model() = %q, want %q", client.Model(), DefaultModel)
	}
	if client.baseURL != DefaultBaseURL {
		t.Errorf("default baseURL = %q, want %q", client.baseURL, DefaultBaseURL)
	}

	t.Setenv("LLM_API_KEY", "environment-key")
	t.Setenv("LLM_BASE_URL", "https://llm.example.test/v1/")
	t.Setenv("VMFORGE_MODEL", "model-from-env")
	client, err = NewClient(Options{})
	if err != nil {
		t.Fatalf("NewClient(environment configuration) error = %v", err)
	}
	if client.Model() != "model-from-env" || client.apiKey != "environment-key" {
		t.Errorf("environment model/key = %q/%q", client.Model(), client.apiKey)
	}
	if client.baseURL != "https://llm.example.test/v1" {
		t.Errorf("environment baseURL = %q, want trailing slash removed", client.baseURL)
	}

	client, err = NewClient(Options{APIKey: "option-key", Model: "model-from-option"})
	if err != nil {
		t.Fatalf("NewClient(option configuration) error = %v", err)
	}
	if client.Model() != "model-from-option" || client.apiKey != "option-key" {
		t.Errorf("option model/key = %q/%q, want options to take precedence", client.Model(), client.apiKey)
	}
}

func TestClientGenerateUsesForcedToolAndDecodesStrictly(t *testing.T) {
	want := validLLMSpec()
	arguments, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	feedback := []FeedbackItem{{Class: FailureCheck, ID: "svc.nginx.service", Expected: "active", Observed: "inactive"}}
	var request chatRequest
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/chat/completions" {
			t.Errorf("request method/path = %s %s", r.Method, r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer test-key" {
			t.Errorf("Authorization = %q, want Bearer test-key", got)
		}
		if got := r.Header.Get("Content-Type"); got != "application/json" {
			t.Errorf("Content-Type = %q, want application/json", got)
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Errorf("decode request: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"choices":[{"message":{"role":"assistant","tool_calls":[{"type":"function","function":{"name":"submit_vm_spec","arguments":%s}}]}}],"usage":{"prompt_tokens":100,"completion_tokens":40,"prompt_tokens_details":{"cached_tokens":25}}}`, mustJSONString(t, string(arguments)))
	}))
	defer server.Close()
	t.Setenv("LLM_BASE_URL", server.URL+"/v1")
	t.Setenv("LLM_API_KEY", "test-key")
	t.Setenv("VMFORGE_MODEL", "")
	client, err := NewClient(Options{Model: "test-model"})
	if err != nil {
		t.Fatal(err)
	}

	got, err := client.Generate(context.Background(), "Ubuntu with Nginx", feedback)
	if err != nil {
		t.Fatalf("Generate() error = %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Generate() = %#v, want %#v", got, want)
	}
	if request.Model != "test-model" || request.MaxTokens != maxResponseTokens {
		t.Errorf("request model/max_tokens = %q/%d", request.Model, request.MaxTokens)
	}
	if len(request.Messages) != 2 || request.Messages[0].Role != "system" || request.Messages[1].Role != "user" {
		t.Fatalf("request messages = %#v, want system and user messages", request.Messages)
	}
	for _, fragment := range []string{"Ubuntu with Nginx", `"class":"check"`, `"id":"svc.nginx.service"`, `"expected":"active"`, `"observed":"inactive"`} {
		if !strings.Contains(request.Messages[1].Content, fragment) {
			t.Errorf("request text does not contain %q: %s", fragment, request.Messages[1].Content)
		}
	}
	assertVMSpecToolRequest(t, request)
	if usage := client.Usage(); usage != (TokenUsage{TokensIn: 100, TokensOut: 40, CacheTokens: 25}) {
		t.Errorf("Usage() = %#v, want mapped prompt/completion/cache tokens", usage)
	}
}

func TestClientGenerateFallsBackToFencedContent(t *testing.T) {
	want := validLLMSpec()
	encoded, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	content := "```json\n" + string(encoded) + "\n```"
	response := fmt.Sprintf(`{"choices":[{"message":{"content":%s}}],"usage":{"prompt_tokens":10,"completion_tokens":5}}`, mustJSONString(t, content))
	client := newClientWithResponse(t, response)
	got, err := client.Generate(context.Background(), "prompt", nil)
	if err != nil {
		t.Fatalf("Generate(content fallback) error = %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Generate(content fallback) = %#v, want %#v", got, want)
	}
}

func TestClientGenerateRejectsInvalidResponses(t *testing.T) {
	tests := []struct {
		name     string
		response string
		want     string
	}{
		{name: "no choices", response: `{"choices":[]}`, want: "choices"},
		{name: "empty fallback", response: `{"choices":[{"message":{"content":""}}]}`, want: "content"},
		{name: "malformed tool JSON", response: `{"choices":[{"message":{"tool_calls":[{"function":{"name":"submit_vm_spec","arguments":"{"}}]}}]}`, want: "decode"},
		{name: "unknown tool field", response: `{"choices":[{"message":{"tool_calls":[{"function":{"name":"submit_vm_spec","arguments":"{\"runcmd\":[\"reboot\"]}"}}]}}]}`, want: "runcmd"},
		{name: "unknown fallback field", response: `{"choices":[{"message":{"content":"{\"runcmd\":[\"reboot\"]}"}}]}`, want: "runcmd"},
		{name: "multiple JSON values", response: `{"choices":[{"message":{"content":"{} {}"}}]}`, want: "multiple JSON values"},
		{name: "wrong tool", response: `{"choices":[{"message":{"tool_calls":[{"function":{"name":"other","arguments":"{}"}}]}}]}`, want: submitVMSpecTool},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client := newClientWithResponse(t, tt.response)
			if _, err := client.Generate(context.Background(), "prompt", nil); err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("Generate() error = %v, want error containing %q", err, tt.want)
			}
		})
	}
}

func TestClientGenerateReturnsHTTPError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte("rate limited"))
	}))
	defer server.Close()
	t.Setenv("LLM_BASE_URL", server.URL)
	t.Setenv("LLM_API_KEY", "test-key")
	client, err := NewClient(Options{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.Generate(context.Background(), "prompt", nil); err == nil || !strings.Contains(err.Error(), "429") || !strings.Contains(err.Error(), "rate limited") {
		t.Fatalf("Generate() HTTP error = %v, want status and response body", err)
	}
}

func newClientWithResponse(t *testing.T, response string) *Client {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(response))
	}))
	t.Cleanup(server.Close)
	t.Setenv("LLM_BASE_URL", server.URL)
	t.Setenv("LLM_API_KEY", "test-key")
	t.Setenv("VMFORGE_MODEL", "")
	client, err := NewClient(Options{})
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}
	return client
}

func mustJSONString(t *testing.T, value string) string {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(encoded)
}

func assertVMSpecToolRequest(t *testing.T, request chatRequest) {
	t.Helper()
	if len(request.Tools) != 1 || request.Tools[0].Type != "function" || request.Tools[0].Function.Name != submitVMSpecTool {
		t.Fatalf("request tools = %#v", request.Tools)
	}
	if request.Tools[0].Function.Description == "" {
		t.Error("tool description is empty")
	}
	if request.ToolChoice.Type != "function" || request.ToolChoice.Function.Name != submitVMSpecTool {
		t.Errorf("tool choice = %#v, want forced %s", request.ToolChoice, submitVMSpecTool)
	}
	schema := request.Tools[0].Function.Parameters
	if schema["type"] != "object" || schema["additionalProperties"] != false {
		t.Errorf("root schema type/additionalProperties = %#v/%#v", schema["type"], schema["additionalProperties"])
	}
	properties, ok := schema["properties"].(map[string]any)
	if !ok {
		t.Fatalf("schema properties = %#v", schema["properties"])
	}
	for _, field := range []string{"name", "base", "resources", "packages", "users", "services", "firewall", "network"} {
		if _, ok := properties[field]; !ok {
			t.Errorf("schema property %q is missing", field)
		}
	}
	assertEnum(t, properties["base"], "ubuntu-24.04")
	resources := nestedMap(t, properties["resources"], "properties")
	for _, field := range []string{"cpus", "memory_mb", "disk_gb"} {
		if nestedString(t, resources[field], "type") != "integer" {
			t.Errorf("resources.%s schema = %#v, want integer", field, resources[field])
		}
	}
	users := nestedMap(t, properties["users"], "items")
	userProperties := nestedMap(t, users, "properties")
	for _, field := range []string{"name", "ssh_keys", "sudo"} {
		if _, ok := userProperties[field]; !ok {
			t.Errorf("users item property %q is missing", field)
		}
	}
	firewall := nestedMap(t, properties["firewall"], "properties")
	assertEnum(t, firewall["default"], "deny", "allow")
	allowItem := nestedMap(t, firewall["allow"], "items")
	allowProperties := nestedMap(t, allowItem, "properties")
	assertEnum(t, allowProperties["proto"], "tcp", "udp")
	network := nestedMap(t, properties["network"], "properties")
	interfaceItem := nestedMap(t, network["interfaces"], "items")
	interfaceProperties := nestedMap(t, interfaceItem, "properties")
	assertEnum(t, interfaceProperties["mode"], "dhcp", "static")
}

func nestedMap(t *testing.T, value any, key string) map[string]any {
	t.Helper()
	object, ok := value.(map[string]any)
	if !ok {
		t.Fatalf("value = %#v, want object", value)
	}
	nested, ok := object[key].(map[string]any)
	if !ok {
		t.Fatalf("object[%q] = %#v, want object", key, object[key])
	}
	return nested
}

func nestedString(t *testing.T, value any, key string) string {
	t.Helper()
	object, ok := value.(map[string]any)
	if !ok {
		t.Fatalf("value = %#v, want object", value)
	}
	text, _ := object[key].(string)
	return text
}

func assertEnum(t *testing.T, value any, want ...string) {
	t.Helper()
	object, ok := value.(map[string]any)
	if !ok {
		t.Fatalf("enum value = %#v, want object", value)
	}
	gotValues, ok := object["enum"].([]any)
	if !ok || len(gotValues) != len(want) {
		t.Fatalf("enum = %#v, want %v", object["enum"], want)
	}
	for i, wanted := range want {
		if gotValues[i] != wanted {
			t.Errorf("enum = %#v, want %v", gotValues, want)
		}
	}
}
