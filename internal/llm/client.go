package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"

	"github.com/whoisaliaga/vmforge/internal/catalog"
	"github.com/whoisaliaga/vmforge/internal/spec"
)

const (
	// DefaultModel is the model used when neither Options.Model nor VMFORGE_MODEL is set.
	DefaultModel = "deepseek-v4.1-flash-1214-economy"
	// DefaultBaseURL is the OpenAI-compatible llmapi API root.
	DefaultBaseURL    = "https://api.llmapi.ai/v1"
	submitVMSpecTool  = "submit_vm_spec"
	maxResponseTokens = int64(4096)
)

// Options configures an OpenAI-compatible generator. Empty fields use
// LLM_API_KEY, LLM_BASE_URL, and VMFORGE_MODEL, with defaults for the URL and model.
type Options struct {
	Model   string
	APIKey  string
	Catalog *catalog.Catalog
}

// Client generates VM specs and baseline scripts through chat completions.
type Client struct {
	baseURL    string
	apiKey     string
	model      string
	catalog    *catalog.Catalog
	httpClient *http.Client

	usageMu sync.Mutex
	usage   TokenUsage
}

// NewClient constructs a generator without making a network request.
func NewClient(opts Options) (*Client, error) {
	apiKey := opts.APIKey
	if apiKey == "" {
		apiKey = os.Getenv("LLM_API_KEY")
	}
	if apiKey == "" {
		return nil, fmt.Errorf("LLM_API_KEY is required to generate VM content")
	}
	model := opts.Model
	if model == "" {
		model = os.Getenv("VMFORGE_MODEL")
	}
	if model == "" {
		model = DefaultModel
	}
	baseURL := strings.TrimRight(os.Getenv("LLM_BASE_URL"), "/")
	if baseURL == "" {
		baseURL = DefaultBaseURL
	}
	cat := opts.Catalog
	if cat == nil {
		defaultCatalog, err := catalog.Default()
		if err != nil {
			return nil, fmt.Errorf("load default catalog: %w", err)
		}
		cat = defaultCatalog
	}
	return &Client{
		baseURL:    baseURL,
		apiKey:     apiKey,
		model:      model,
		catalog:    cat,
		httpClient: &http.Client{},
	}, nil
}

// Model returns the resolved model identifier for audit manifests.
func (c *Client) Model() string { return c.model }

// Generate requests one forced submit_vm_spec function call and strictly
// decodes its arguments. If the provider returns no tool calls, it decodes the
// message content as JSON instead.
func (c *Client) Generate(ctx context.Context, prompt string, feedback []FeedbackItem) (spec.VMSpec, error) {
	response, err := c.chatCompletion(ctx, newSpecRequest(c.model, prompt, feedback))
	if err != nil {
		return spec.VMSpec{}, fmt.Errorf("create spec chat completion: %w", err)
	}
	if len(response.Choices) == 0 {
		return spec.VMSpec{}, fmt.Errorf("chat completion returned no choices")
	}
	message := response.Choices[0].Message
	if len(message.ToolCalls) > 0 {
		call := message.ToolCalls[0]
		if call.Function.Name != submitVMSpecTool {
			return spec.VMSpec{}, fmt.Errorf("chat completion called %q instead of %s", call.Function.Name, submitVMSpecTool)
		}
		input, err := decodeVMSpecJSON([]byte(call.Function.Arguments))
		if err != nil {
			return spec.VMSpec{}, fmt.Errorf("decode %s arguments: %w", submitVMSpecTool, err)
		}
		return input, nil
	}
	content := stripJSONCodeFences(message.Content)
	if content == "" {
		return spec.VMSpec{}, fmt.Errorf("chat completion returned neither %s tool calls nor content", submitVMSpecTool)
	}
	input, err := decodeVMSpecJSON([]byte(content))
	if err != nil {
		return spec.VMSpec{}, fmt.Errorf("decode fallback content: %w", err)
	}
	return input, nil
}

func decodeVMSpecJSON(data []byte) (spec.VMSpec, error) {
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

type chatRequest struct {
	Model      string          `json:"model"`
	MaxTokens  int64           `json:"max_tokens,omitempty"`
	Messages   []chatMessage   `json:"messages"`
	Tools      []chatTool      `json:"tools,omitempty"`
	ToolChoice *chatToolChoice `json:"tool_choice,omitempty"`
}

type chatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type chatTool struct {
	Type     string       `json:"type"`
	Function chatFunction `json:"function"`
}

type chatFunction struct {
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	Parameters  map[string]any `json:"parameters,omitempty"`
}

type chatToolChoice struct {
	Type     string `json:"type"`
	Function struct {
		Name string `json:"name"`
	} `json:"function"`
}

// MarshalJSON supports both the forced-function object form and plain string
// choices such as "required".
func (c chatToolChoice) MarshalJSON() ([]byte, error) {
	if c.Type != "function" {
		return json.Marshal(c.Type)
	}
	type plain chatToolChoice
	return json.Marshal(plain(c))
}

// UnmarshalJSON accepts either the object form or a plain string choice.
func (c *chatToolChoice) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) > 0 && trimmed[0] == '"' {
		return json.Unmarshal(trimmed, &c.Type)
	}
	type plain chatToolChoice
	return json.Unmarshal(data, (*plain)(c))
}

type chatResponse struct {
	Choices []struct {
		Message struct {
			Content   string `json:"content"`
			ToolCalls []struct {
				Type     string `json:"type"`
				Function struct {
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				} `json:"function"`
			} `json:"tool_calls"`
		} `json:"message"`
	} `json:"choices"`
	Usage struct {
		PromptTokens        int64 `json:"prompt_tokens"`
		CompletionTokens    int64 `json:"completion_tokens"`
		PromptTokensDetails struct {
			CachedTokens int64 `json:"cached_tokens"`
		} `json:"prompt_tokens_details"`
	} `json:"usage"`
}

func newSpecRequest(model, prompt string, feedback []FeedbackItem) chatRequest {
	text := "Create a VM specification for this request:\n\n" + prompt
	if len(feedback) > 0 {
		encoded, _ := json.Marshal(feedback)
		text += "\n\nThe previous attempt failed. Generate a corrected spec using this structured failure report:\n" + string(encoded)
	}
	choice := chatToolChoice{Type: "function"}
	choice.Function.Name = submitVMSpecTool
	return chatRequest{
		Model:     model,
		MaxTokens: maxResponseTokens,
		Messages: []chatMessage{
			{Role: "system", Content: "Translate the user's request into a declarative VM specification. Call submit_vm_spec exactly once and do not return free-form configuration or scripts. The LLM never executes commands. Use Ubuntu 24.04, declare at least one user, leave ssh_keys empty unless the user supplied valid public keys, and use a deny-by-default firewall."},
			{Role: "user", Content: text},
		},
		Tools: []chatTool{{
			Type: "function",
			Function: chatFunction{
				Name:        submitVMSpecTool,
				Description: "Submit the complete typed VM specification; this only records configuration and executes nothing.",
				Parameters:  vmSpecJSONSchema(),
			},
		}},
		ToolChoice: &choice,
	}
}

func (c *Client) chatCompletion(ctx context.Context, request chatRequest) (chatResponse, error) {
	body, err := json.Marshal(request)
	if err != nil {
		return chatResponse{}, fmt.Errorf("encode request: %w", err)
	}
	httpRequest, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return chatResponse{}, fmt.Errorf("create HTTP request: %w", err)
	}
	httpRequest.Header.Set("Content-Type", "application/json")
	httpRequest.Header.Set("Authorization", "Bearer "+c.apiKey)
	httpResponse, err := c.httpClient.Do(httpRequest)
	if err != nil {
		return chatResponse{}, fmt.Errorf("send HTTP request: %w", err)
	}
	defer httpResponse.Body.Close()
	if httpResponse.StatusCode < 200 || httpResponse.StatusCode >= 300 {
		message, _ := io.ReadAll(io.LimitReader(httpResponse.Body, 1<<20))
		detail := strings.TrimSpace(string(message))
		if detail == "" {
			return chatResponse{}, fmt.Errorf("chat completions returned HTTP %s", httpResponse.Status)
		}
		return chatResponse{}, fmt.Errorf("chat completions returned HTTP %s: %s", httpResponse.Status, detail)
	}
	var response chatResponse
	if err := json.NewDecoder(httpResponse.Body).Decode(&response); err != nil {
		return chatResponse{}, fmt.Errorf("decode chat completion: %w", err)
	}
	c.recordUsage(TokenUsage{
		TokensIn:    response.Usage.PromptTokens,
		TokensOut:   response.Usage.CompletionTokens,
		CacheTokens: response.Usage.PromptTokensDetails.CachedTokens,
	})
	return response, nil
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
