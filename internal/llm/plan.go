package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"

	"github.com/whoisaliaga/vmforge/internal/spec"
	"github.com/whoisaliaga/vmforge/internal/topology"
)

const (
	submitTopologyTool    = "submit_topology"
	reportUnsupportedTool = "report_unsupported"
)

// PlanKind identifies which outcome a planner selected for a user prompt.
type PlanKind string

const (
	// PlanSpec is a single-VM specification described by packages and services.
	PlanSpec PlanKind = "spec"
	// PlanTopology is a multi-node topology built from curated catalog roles.
	PlanTopology PlanKind = "topology"
	// PlanUnsupported is an honest refusal when the catalog cannot satisfy the request.
	PlanUnsupported PlanKind = "unsupported"
)

// Plan is the typed outcome of planning one prompt.
type Plan struct {
	Kind        PlanKind
	Spec        spec.VMSpec
	Topology    topology.Topology
	Unsupported *Unsupported
}

// Unsupported is the structured explanation returned by report_unsupported.
type Unsupported struct {
	Reason  string   `json:"reason"`
	Closest []string `json:"closest_roles"`
}

// Planner translates a prompt and optional correction feedback into a typed plan.
type Planner interface {
	Plan(ctx context.Context, prompt string, feedback []FeedbackItem) (Plan, error)
}

// Plan requests one tool call among submit_vm_spec, submit_topology, and
// report_unsupported. If the provider returns no tool call, it decodes the
// message content as JSON and routes it by shape without guessing.
func (c *Client) Plan(ctx context.Context, prompt string, feedback []FeedbackItem) (Plan, error) {
	response, err := c.chatCompletion(ctx, newPlanRequest(c.model, c.systemPrompt(), c.catalog.Names(), prompt, feedback))
	if err != nil {
		return Plan{}, fmt.Errorf("create plan chat completion: %w", err)
	}
	if len(response.Choices) == 0 {
		return Plan{}, fmt.Errorf("plan chat completion returned no choices")
	}
	message := response.Choices[0].Message
	if len(message.ToolCalls) > 0 {
		call := message.ToolCalls[0]
		switch call.Function.Name {
		case submitVMSpecTool:
			input, decodeErr := decodeVMSpecJSON([]byte(call.Function.Arguments))
			if decodeErr != nil {
				return Plan{}, fmt.Errorf("decode %s arguments: %w", submitVMSpecTool, decodeErr)
			}
			return Plan{Kind: PlanSpec, Spec: input}, nil
		case submitTopologyTool:
			parsed, parseErrors := topology.Parse([]byte(call.Function.Arguments))
			if len(parseErrors) > 0 {
				return Plan{}, fmt.Errorf("decode %s arguments: %v", submitTopologyTool, parseErrors)
			}
			return Plan{Kind: PlanTopology, Topology: parsed}, nil
		case reportUnsupportedTool:
			var unsupported Unsupported
			if decodeErr := decodeStrictJSON([]byte(call.Function.Arguments), &unsupported); decodeErr != nil {
				return Plan{}, fmt.Errorf("decode %s arguments: %w", reportUnsupportedTool, decodeErr)
			}
			return Plan{Kind: PlanUnsupported, Unsupported: &unsupported}, nil
		default:
			return Plan{}, fmt.Errorf("chat completion called %q instead of %s, %s, or %s", call.Function.Name, submitVMSpecTool, submitTopologyTool, reportUnsupportedTool)
		}
	}
	content := stripJSONCodeFences(message.Content)
	if content == "" {
		return Plan{}, fmt.Errorf("chat completion returned neither tool calls nor content")
	}
	return decodePlanContent(content)
}

func decodePlanContent(content string) (Plan, error) {
	var probe map[string]json.RawMessage
	decoder := json.NewDecoder(bytes.NewReader([]byte(content)))
	if err := decoder.Decode(&probe); err != nil {
		return Plan{}, fmt.Errorf("decode fallback content: %w", err)
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		if err == nil {
			return Plan{}, fmt.Errorf("decode fallback content: multiple JSON values are not allowed")
		}
		return Plan{}, fmt.Errorf("decode fallback content: %w", err)
	}
	if _, ok := probe["nodes"]; ok {
		parsed, parseErrors := topology.Parse([]byte(content))
		if len(parseErrors) > 0 {
			return Plan{}, fmt.Errorf("decode fallback content as topology: %v", parseErrors)
		}
		return Plan{Kind: PlanTopology, Topology: parsed}, nil
	}
	if _, hasBase := probe["base"]; hasBase {
		input, err := decodeVMSpecJSON([]byte(content))
		if err != nil {
			return Plan{}, fmt.Errorf("decode fallback content as VM spec: %w", err)
		}
		return Plan{Kind: PlanSpec, Spec: input}, nil
	}
	if _, hasResources := probe["resources"]; hasResources {
		input, err := decodeVMSpecJSON([]byte(content))
		if err != nil {
			return Plan{}, fmt.Errorf("decode fallback content as VM spec: %w", err)
		}
		return Plan{Kind: PlanSpec, Spec: input}, nil
	}
	return Plan{}, fmt.Errorf("fallback content is neither a topology (nodes) nor a VM spec (base/resources)")
}

func decodeStrictJSON(data []byte, target any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		if err == nil {
			return fmt.Errorf("multiple JSON values are not allowed")
		}
		return err
	}
	return nil
}

func (c *Client) systemPrompt() string {
	return planSystemInstructions + "\nCatalog summary (stable, sorted by role name):\n" + c.catalog.Summary()
}

const planSystemInstructions = `You plan declarative VM deployments for vmforge. The LLM never executes anything and must not return free-form scripts or commands.
Choose exactly one function tool:
- Call submit_topology when the request uses curated catalog roles, multiple nodes, replicated nodes, or an isolated virtual network. Roles MUST be names from the catalog summary below. A node declares either role with optional params or a roles list of {name, params}; use roles when one node carries several roles. Pass role parameters in params only as declared by the catalog; validation happens later.
- Call submit_vm_spec for one ordinary Ubuntu 24.04 server described by packages, services, users, and firewall rules. Use at least one user, leave ssh_keys empty unless the user supplied real public keys, and use a deny-by-default firewall.
- A single-VM spec installs packages with their default configuration and cannot write configuration files. If the request needs anything beyond packages, services, users, and firewall ports (TLS certificates or HTTPS, virtual hosts, application code or repositories, custom service settings), no spec can satisfy it: call report_unsupported instead of submitting a spec that cannot pass verification.
- Call report_unsupported when no catalog role or single-VM spec can satisfy the request. Provide a concrete reason and the closest existing catalog roles. NEVER invent a role, a package source, or a command.
The catalog summary follows; it is identical across calls to maximize provider cache hits.`

func newPlanRequest(model, systemPrompt string, roles []string, prompt string, feedback []FeedbackItem) chatRequest {
	text := "Plan a deployment for this request:\n\n" + prompt
	if len(feedback) > 0 {
		encoded, _ := json.Marshal(feedback)
		text += "\n\nThe previous attempt failed. Generate a corrected plan using this structured failure report:\n" + string(encoded)
	}
	choice := chatToolChoice{Type: "required"}
	return chatRequest{
		Model:     model,
		MaxTokens: maxResponseTokens,
		Messages: []chatMessage{
			{Role: "system", Content: systemPrompt},
			{Role: "user", Content: text},
		},
		Tools: []chatTool{
			{
				Type: "function",
				Function: chatFunction{
					Name:        submitVMSpecTool,
					Description: "Submit the complete typed VM specification for one ordinary server; this only records configuration and executes nothing.",
					Parameters:  vmSpecJSONSchema(),
				},
			},
			{
				Type: "function",
				Function: chatFunction{
					Name:        submitTopologyTool,
					Description: "Submit a multi-node topology using only roles from the catalog enum; this only records configuration and executes nothing.",
					Parameters:  topologyJSONSchema(roles),
				},
			},
			{
				Type: "function",
				Function: chatFunction{
					Name:        reportUnsupportedTool,
					Description: "Report honestly that the catalog and single-VM spec cannot satisfy the request, naming the closest catalog roles.",
					Parameters:  reportUnsupportedSchema(),
				},
			},
		},
		ToolChoice: &choice,
	}
}

func topologyJSONSchema(roles []string) map[string]any {
	stringArray := map[string]any{"type": "array", "items": map[string]any{"type": "string"}}
	roleParams := map[string]any{
		"type":                 "object",
		"additionalProperties": true,
	}
	roleList := map[string]any{
		"type": "array",
		"items": objectSchema(map[string]any{
			"name":   map[string]any{"type": "string", "enum": roles},
			"params": roleParams,
		}, "name"),
	}
	nodeSchema := objectSchema(map[string]any{
		"name":   map[string]any{"type": "string"},
		"role":   map[string]any{"type": "string", "enum": roles},
		"params": roleParams,
		"roles":  roleList,
		"count":  map[string]any{"type": "integer"},
		"resources": objectSchema(map[string]any{
			"cpus":      map[string]any{"type": "integer"},
			"memory_mb": map[string]any{"type": "integer"},
			"disk_gb":   map[string]any{"type": "integer"},
		}, "cpus", "memory_mb", "disk_gb"),
		"networks": stringArray,
	}, "name", "resources")
	nodeSchema["anyOf"] = []any{
		map[string]any{"required": []string{"role"}},
		map[string]any{"required": []string{"roles"}},
	}
	return objectSchema(map[string]any{
		"name":  map[string]any{"type": "string"},
		"nodes": map[string]any{"type": "array", "items": nodeSchema},
		"networks": map[string]any{"type": "array", "items": objectSchema(map[string]any{
			"name": map[string]any{"type": "string"},
			"kind": map[string]any{"type": "string", "enum": []string{"isolated"}},
			"cidr": map[string]any{"type": "string"},
		}, "name", "kind", "cidr")},
	}, "name", "nodes", "networks")
}

func reportUnsupportedSchema() map[string]any {
	return objectSchema(map[string]any{
		"reason":        map[string]any{"type": "string"},
		"closest_roles": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
	}, "reason", "closest_roles")
}
