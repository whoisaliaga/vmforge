package llm

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/anthropics/anthropic-sdk-go"
	"github.com/anthropics/anthropic-sdk-go/option"
	"github.com/judainho/vmforge/internal/spec"
)

type recordingMessageService struct {
	response *anthropic.Message
	err      error
	params   anthropic.MessageNewParams
}

func (s *recordingMessageService) New(_ context.Context, params anthropic.MessageNewParams, _ ...option.RequestOption) (*anthropic.Message, error) {
	s.params = params
	return s.response, s.err
}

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

func TestNewClaudeResolvesModelAndRequiresAPIKey(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "")
	t.Setenv("VMFORGE_MODEL", "")
	if _, err := NewClaude(Options{}); err == nil || !strings.Contains(err.Error(), "ANTHROPIC_API_KEY") {
		t.Fatalf("NewClaude() error = %v, want clear ANTHROPIC_API_KEY error", err)
	}

	generator, err := NewClaude(Options{APIKey: "test-key"})
	if err != nil {
		t.Fatalf("NewClaude(default model) error = %v", err)
	}
	if generator.Model() != string(DefaultModel) {
		t.Errorf("default Model() = %q, want %q", generator.Model(), DefaultModel)
	}

	t.Setenv("VMFORGE_MODEL", "claude-from-env")
	generator, err = NewClaude(Options{APIKey: "test-key"})
	if err != nil {
		t.Fatalf("NewClaude(environment model) error = %v", err)
	}
	if generator.Model() != "claude-from-env" {
		t.Errorf("environment Model() = %q, want claude-from-env", generator.Model())
	}

	generator, err = NewClaude(Options{APIKey: "test-key", Model: "claude-from-option"})
	if err != nil {
		t.Fatalf("NewClaude(option model) error = %v", err)
	}
	if generator.Model() != "claude-from-option" {
		t.Errorf("option Model() = %q, want claude-from-option", generator.Model())
	}
}

func TestClaudeGenerateUsesToolAndDecodesStrictly(t *testing.T) {
	want := validLLMSpec()
	input, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	service := &recordingMessageService{response: &anthropic.Message{Content: []anthropic.ContentBlockUnion{{
		Type: "tool_use", Name: submitVMSpecTool, Input: input,
	}}}}
	generator := &Claude{messages: service, model: anthropic.Model("test-model")}
	feedback := []FeedbackItem{{Class: FailureCheck, ID: "svc.nginx.service", Expected: "active", Observed: "inactive"}}
	got, err := generator.Generate(context.Background(), "Ubuntu with Nginx", feedback)
	if err != nil {
		t.Fatalf("Generate() error = %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Generate() = %#v, want %#v", got, want)
	}
	if service.params.Model != anthropic.Model("test-model") {
		t.Errorf("request model = %q, want test-model", service.params.Model)
	}
	if len(service.params.Messages) != 1 || len(service.params.Messages[0].Content) != 1 || service.params.Messages[0].Content[0].OfText == nil {
		t.Fatalf("request messages = %#v, want one text user message", service.params.Messages)
	}
	text := service.params.Messages[0].Content[0].OfText.Text
	for _, fragment := range []string{"Ubuntu with Nginx", `"class":"check"`, `"id":"svc.nginx.service"`, `"expected":"active"`, `"observed":"inactive"`} {
		if !strings.Contains(text, fragment) {
			t.Errorf("request text does not contain %q: %s", fragment, text)
		}
	}
}

func TestClaudeGenerateRejectsMissingOrInvalidToolInput(t *testing.T) {
	tests := []struct {
		name    string
		content []anthropic.ContentBlockUnion
	}{
		{name: "no tool call", content: []anthropic.ContentBlockUnion{{Type: "text", Text: "not a spec"}}},
		{name: "wrong tool", content: []anthropic.ContentBlockUnion{{Type: "tool_use", Name: "other", Input: json.RawMessage(`{}`)}}},
		{name: "malformed JSON", content: []anthropic.ContentBlockUnion{{Type: "tool_use", Name: submitVMSpecTool, Input: json.RawMessage(`{`)}}},
		{name: "unknown field", content: []anthropic.ContentBlockUnion{{Type: "tool_use", Name: submitVMSpecTool, Input: json.RawMessage(`{"runcmd":["reboot"]}`)}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			service := &recordingMessageService{response: &anthropic.Message{Content: tt.content}}
			generator := &Claude{messages: service, model: DefaultModel}
			if _, err := generator.Generate(context.Background(), "prompt", nil); err == nil {
				t.Fatal("Generate() error = nil, want invalid response error")
			}
		})
	}
}

func TestClaudeGenerateReturnsAPIError(t *testing.T) {
	wantErr := errors.New("API unavailable")
	service := &recordingMessageService{err: wantErr}
	generator := &Claude{messages: service, model: DefaultModel}
	if _, err := generator.Generate(context.Background(), "prompt", nil); !errors.Is(err, wantErr) {
		t.Fatalf("Generate() error = %v, want wrapped API error", err)
	}
}

func TestNewMessageParamsContainsVMSpecSchema(t *testing.T) {
	params := newMessageParams("test-model", "prompt", nil)
	encoded, err := json.Marshal(params)
	if err != nil {
		t.Fatalf("marshal request: %v", err)
	}
	var request struct {
		Model      string `json:"model"`
		ToolChoice struct {
			Name string `json:"name"`
		} `json:"tool_choice"`
		Tools []struct {
			Name        string         `json:"name"`
			InputSchema map[string]any `json:"input_schema"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(encoded, &request); err != nil {
		t.Fatalf("decode request: %v", err)
	}
	if request.Model != "test-model" || request.ToolChoice.Name != submitVMSpecTool {
		t.Errorf("request model/tool choice = %q/%q", request.Model, request.ToolChoice.Name)
	}
	if len(request.Tools) != 1 || request.Tools[0].Name != submitVMSpecTool {
		t.Fatalf("request tools = %#v", request.Tools)
	}
	schema := request.Tools[0].InputSchema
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
