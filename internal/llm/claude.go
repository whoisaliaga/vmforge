package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"sync"

	"github.com/anthropics/anthropic-sdk-go"
	"github.com/anthropics/anthropic-sdk-go/option"
	"github.com/judainho/vmforge/internal/spec"
)

const (
	// DefaultModel is the current Claude Sonnet model supported by the SDK.
	DefaultModel      = anthropic.ModelClaudeSonnet5_5
	submitVMSpecTool  = "submit_vm_spec"
	maxResponseTokens = int64(4096)
)

// Options configures a Claude spec generator. Empty fields use VMFORGE_MODEL
// and ANTHROPIC_API_KEY, in that order, then DefaultModel for the model.
type Options struct {
	Model  string
	APIKey string
}

type messageCreator interface {
	New(ctx context.Context, params anthropic.MessageNewParams, opts ...option.RequestOption) (*anthropic.Message, error)
}

// Claude generates VMSpec values through Anthropic tool use.
type Claude struct {
	messages messageCreator
	model    anthropic.Model

	usageMu sync.Mutex
	usage   TokenUsage
}

// NewClaude constructs a Claude generator without making a network request.
func NewClaude(opts Options) (*Claude, error) {
	apiKey := opts.APIKey
	if apiKey == "" {
		apiKey = os.Getenv("ANTHROPIC_API_KEY")
	}
	if apiKey == "" {
		return nil, fmt.Errorf("ANTHROPIC_API_KEY is required to generate a VM spec")
	}
	model := opts.Model
	if model == "" {
		model = os.Getenv("VMFORGE_MODEL")
	}
	if model == "" {
		model = string(DefaultModel)
	}
	client := anthropic.NewClient(option.WithAPIKey(apiKey))
	return &Claude{messages: &client.Messages, model: anthropic.Model(model)}, nil
}

// Model returns the resolved model identifier for audit manifests.
func (c *Claude) Model() string {
	return string(c.model)
}

// Generate requests exactly one submit_vm_spec tool call and strictly decodes
// its JSON input. Semantic and policy validation belong to the pipeline.
func (c *Claude) Generate(ctx context.Context, prompt string, feedback []FeedbackItem) (spec.VMSpec, error) {
	message, err := c.messages.New(ctx, newMessageParams(string(c.model), prompt, feedback))
	if err != nil {
		return spec.VMSpec{}, fmt.Errorf("create Claude message: %w", err)
	}
	if message == nil {
		return spec.VMSpec{}, fmt.Errorf("Claude returned an empty response")
	}
	c.recordUsage(message.Usage)
	for _, block := range message.Content {
		if block.Type != "tool_use" || block.Name != submitVMSpecTool {
			continue
		}
		input, err := decodeToolInput(block.Input)
		if err != nil {
			return spec.VMSpec{}, fmt.Errorf("decode %s input: %w", submitVMSpecTool, err)
		}
		return input, nil
	}
	return spec.VMSpec{}, fmt.Errorf("Claude response did not call %s", submitVMSpecTool)
}

func decodeToolInput(data []byte) (spec.VMSpec, error) {
	var input spec.VMSpec
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&input); err != nil {
		return spec.VMSpec{}, err
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		if err == nil {
			return spec.VMSpec{}, fmt.Errorf("multiple JSON values are not allowed")
		}
		return spec.VMSpec{}, err
	}
	return input, nil
}

func newMessageParams(model, prompt string, feedback []FeedbackItem) anthropic.MessageNewParams {
	text := "Create a VM specification for this request:\n\n" + prompt
	if len(feedback) > 0 {
		encoded, _ := json.Marshal(feedback)
		text += "\n\nThe previous attempt failed. Generate a corrected spec using this structured failure report:\n" + string(encoded)
	}
	schema := vmSpecJSONSchema()
	return anthropic.MessageNewParams{
		Model:     anthropic.Model(model),
		MaxTokens: maxResponseTokens,
		System: []anthropic.TextBlockParam{{
			Text: "Translate the user's request into a declarative VM specification. Call submit_vm_spec exactly once and do not return free-form configuration or scripts. The LLM never executes commands. Use Ubuntu 24.04, declare at least one user, leave ssh_keys empty unless the user supplied valid public keys, and use a deny-by-default firewall.",
		}},
		Messages:   []anthropic.MessageParam{anthropic.NewUserMessage(anthropic.NewTextBlock(text))},
		ToolChoice: anthropic.ToolChoiceParamOfTool(submitVMSpecTool),
		Tools: []anthropic.ToolUnionParam{{OfTool: &anthropic.ToolParam{
			Name:        submitVMSpecTool,
			Description: anthropic.String("Submit the complete typed VM specification; this only records configuration and executes nothing."),
			InputSchema: anthropic.ToolInputSchemaParam{
				Properties:  schema["properties"],
				Required:    schema["required"].([]string),
				ExtraFields: map[string]any{"additionalProperties": false},
			},
		}}},
	}
}

func vmSpecJSONSchema() map[string]any {
	stringArray := map[string]any{"type": "array", "items": map[string]any{"type": "string"}}
	return objectSchema(map[string]any{
		"name": map[string]any{"type": "string"},
		"base": map[string]any{"type": "string", "enum": []string{spec.SupportedBase}},
		"resources": objectSchema(map[string]any{
			"cpus":      map[string]any{"type": "integer"},
			"memory_mb": map[string]any{"type": "integer"},
			"disk_gb":   map[string]any{"type": "integer"},
		}, "cpus", "memory_mb", "disk_gb"),
		"packages": stringArray,
		"users": map[string]any{"type": "array", "items": objectSchema(map[string]any{
			"name":     map[string]any{"type": "string"},
			"ssh_keys": stringArray,
			"sudo":     map[string]any{"type": "boolean"},
		}, "name", "ssh_keys", "sudo")},
		"services": stringArray,
		"firewall": objectSchema(map[string]any{
			"default": map[string]any{"type": "string", "enum": []string{"deny", "allow"}},
			"allow": map[string]any{"type": "array", "items": objectSchema(map[string]any{
				"port":  map[string]any{"type": "integer"},
				"proto": map[string]any{"type": "string", "enum": []string{"tcp", "udp"}},
			}, "port", "proto")},
		}, "default", "allow"),
		"network": objectSchema(map[string]any{
			"interfaces": map[string]any{"type": "array", "items": objectSchema(map[string]any{
				"name":    map[string]any{"type": "string"},
				"mode":    map[string]any{"type": "string", "enum": []string{"dhcp", "static"}},
				"address": map[string]any{"type": "string"},
			}, "name", "mode")},
		}, "interfaces"),
	}, "name", "base", "resources", "packages", "users", "services", "firewall", "network")
}

func objectSchema(properties map[string]any, required ...string) map[string]any {
	return map[string]any{
		"type":                 "object",
		"properties":           properties,
		"required":             required,
		"additionalProperties": false,
	}
}
