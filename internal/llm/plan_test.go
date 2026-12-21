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
	"testing/fstest"

	"github.com/whoisaliaga/vmforge/internal/catalog"
	"github.com/whoisaliaga/vmforge/internal/topology"
)

func planTestCatalog(t *testing.T) *catalog.Catalog {
	t.Helper()
	fsys := fstest.MapFS{
		"roles/alpha.yaml": &fstest.MapFile{Data: []byte("role: alpha\nversion: 1\ntier: curated\nsummary: Alpha service\n")},
		"roles/beta.yaml":  &fstest.MapFile{Data: []byte("role: beta\nversion: 1\ntier: curated\nsummary: Beta service\n")},
	}
	cat, err := catalog.Load(fsys)
	if err != nil {
		t.Fatalf("catalog.Load() error = %v", err)
	}
	return cat
}

func validPlanTopology() topology.Topology {
	return topology.Topology{
		Name: "lab",
		Nodes: []topology.Node{{
			Name:      "alpha",
			Role:      "alpha",
			Resources: topology.Resources{CPUs: 1, MemoryMB: 512, DiskGB: 5},
			Networks:  []string{"lab"},
		}},
		Networks: []topology.Network{{Name: "lab", Kind: "isolated", CIDR: "10.10.0.0/24"}},
	}
}

func newPlanTestClient(t *testing.T, response string) (*Client, *[]chatRequest, *[]http.Header) {
	t.Helper()
	requests := &[]chatRequest{}
	headers := &[]http.Header{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request chatRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Errorf("decode request: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		*requests = append(*requests, request)
		*headers = append(*headers, r.Header.Clone())
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(response))
	}))
	t.Cleanup(server.Close)
	t.Setenv("LLM_BASE_URL", server.URL+"/v1")
	t.Setenv("LLM_API_KEY", "test-key")
	t.Setenv("VMFORGE_MODEL", "")
	client, err := NewClient(Options{Model: "test-model", Catalog: planTestCatalog(t)})
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}
	return client, requests, headers
}

func toolResponse(t *testing.T, name string, arguments any) string {
	t.Helper()
	encoded, err := json.Marshal(arguments)
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf(`{"choices":[{"message":{"role":"assistant","tool_calls":[{"type":"function","function":{"name":%s,"arguments":%s}}]}}],"usage":{"prompt_tokens":100,"completion_tokens":40,"prompt_tokens_details":{"cached_tokens":25}}}`,
		mustJSONString(t, name), mustJSONString(t, string(encoded)))
}

func TestClientPlanRoutesEachForcedTool(t *testing.T) {
	tests := []struct {
		name      string
		response  func(t *testing.T) string
		wantKind  PlanKind
		checkPlan func(t *testing.T, plan Plan)
	}{
		{
			name: "submit_vm_spec",
			response: func(t *testing.T) string {
				return toolResponse(t, submitVMSpecTool, validLLMSpec())
			},
			wantKind: PlanSpec,
			checkPlan: func(t *testing.T, plan Plan) {
				if !reflect.DeepEqual(plan.Spec, validLLMSpec()) {
					t.Errorf("Spec = %#v, want %#v", plan.Spec, validLLMSpec())
				}
			},
		},
		{
			name: "submit_topology",
			response: func(t *testing.T) string {
				return toolResponse(t, submitTopologyTool, validPlanTopology())
			},
			wantKind: PlanTopology,
			checkPlan: func(t *testing.T, plan Plan) {
				if !reflect.DeepEqual(plan.Topology, validPlanTopology()) {
					t.Errorf("Topology = %#v, want %#v", plan.Topology, validPlanTopology())
				}
			},
		},
		{
			name: "report_unsupported",
			response: func(t *testing.T) string {
				return toolResponse(t, reportUnsupportedTool, map[string]any{
					"reason":        "the catalog has no database role",
					"closest_roles": []string{"alpha", "beta"},
				})
			},
			wantKind: PlanUnsupported,
			checkPlan: func(t *testing.T, plan Plan) {
				want := &Unsupported{Reason: "the catalog has no database role", Closest: []string{"alpha", "beta"}}
				if !reflect.DeepEqual(plan.Unsupported, want) {
					t.Errorf("Unsupported = %#v, want %#v", plan.Unsupported, want)
				}
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client, requests, _ := newPlanTestClient(t, tt.response(t))
			plan, err := client.Plan(context.Background(), "prompt", nil)
			if err != nil {
				t.Fatalf("Plan() error = %v", err)
			}
			if plan.Kind != tt.wantKind {
				t.Errorf("Plan().Kind = %q, want %q", plan.Kind, tt.wantKind)
			}
			if tt.checkPlan != nil {
				tt.checkPlan(t, plan)
			}
			if len(*requests) != 1 {
				t.Fatalf("requests = %d, want 1", len(*requests))
			}
			request := (*requests)[0]
			if request.ToolChoice == nil || request.ToolChoice.Type != "required" {
				t.Errorf("tool_choice = %#v, want required", request.ToolChoice)
			}
			if len(request.Tools) != 3 {
				t.Fatalf("tools = %#v, want three tools", request.Tools)
			}
			if usage := client.Usage(); usage != (TokenUsage{TokensIn: 100, TokensOut: 40, CacheTokens: 25}) {
				t.Errorf("Usage() = %#v, want accumulated token usage", usage)
			}
		})
	}
}

func TestClientPlanRejectsUnknownFieldsAndBadToolResponses(t *testing.T) {
	tests := []struct {
		name     string
		response string
		want     string
	}{
		{
			name:     "unknown topology field",
			response: toolResponse(t, submitTopologyTool, map[string]any{"name": "lab", "nodes": []any{}, "runcmd": []string{"reboot"}}),
			want:     "runcmd",
		},
		{
			name:     "unknown spec field",
			response: toolResponse(t, submitVMSpecTool, map[string]any{"name": "web", "runcmd": []string{"reboot"}}),
			want:     "runcmd",
		},
		{
			name:     "unknown unsupported field",
			response: toolResponse(t, reportUnsupportedTool, map[string]any{"reason": "nope", "closest_roles": []string{}, "extra": true}),
			want:     "extra",
		},
		{
			name:     "wrong tool",
			response: toolResponse(t, "other_tool", map[string]any{}),
			want:     "other_tool",
		},
		{
			name:     "no choices",
			response: `{"choices":[]}`,
			want:     "choices",
		},
		{
			name:     "neither tool nor content",
			response: `{"choices":[{"message":{"content":""}}]}`,
			want:     "content",
		},
		{
			name:     "malformed topology tool JSON",
			response: `{"choices":[{"message":{"tool_calls":[{"function":{"name":"submit_topology","arguments":"{"}}]}}]}`,
			want:     "decode",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client, _, _ := newPlanTestClient(t, tt.response)
			if _, err := client.Plan(context.Background(), "prompt", nil); err == nil || (tt.want != "" && !strings.Contains(err.Error(), tt.want)) {
				t.Fatalf("Plan() error = %v, want error containing %q", err, tt.want)
			}
		})
	}
}

func TestClientPlanContentFallbackTopologyAndSpec(t *testing.T) {
	t.Run("topology", func(t *testing.T) {
		encoded, err := json.Marshal(validPlanTopology())
		if err != nil {
			t.Fatal(err)
		}
		content := "```json\n" + string(encoded) + "\n```"
		response := fmt.Sprintf(`{"choices":[{"message":{"content":%s}}],"usage":{"prompt_tokens":10,"completion_tokens":5}}`, mustJSONString(t, content))
		client, _, _ := newPlanTestClient(t, response)
		plan, err := client.Plan(context.Background(), "prompt", nil)
		if err != nil {
			t.Fatalf("Plan() error = %v", err)
		}
		if plan.Kind != PlanTopology || !reflect.DeepEqual(plan.Topology, validPlanTopology()) {
			t.Errorf("Plan() = %#v, want topology %#v", plan, validPlanTopology())
		}
	})

	t.Run("spec", func(t *testing.T) {
		encoded, err := json.Marshal(validLLMSpec())
		if err != nil {
			t.Fatal(err)
		}
		response := fmt.Sprintf(`{"choices":[{"message":{"content":%s}}],"usage":{"prompt_tokens":10,"completion_tokens":5}}`, mustJSONString(t, string(encoded)))
		client, _, _ := newPlanTestClient(t, response)
		plan, err := client.Plan(context.Background(), "prompt", nil)
		if err != nil {
			t.Fatalf("Plan() error = %v", err)
		}
		if plan.Kind != PlanSpec || !reflect.DeepEqual(plan.Spec, validLLMSpec()) {
			t.Errorf("Plan() = %#v, want spec %#v", plan, validLLMSpec())
		}
	})
}

func TestClientPlanRejectsContentThatIsNeitherTopologyNorSpec(t *testing.T) {
	for _, content := range []string{`{}`, `{"runcmd":["reboot"]}`, `[1,2]`, `{} {}`, `not-json`} {
		t.Run(content, func(t *testing.T) {
			response := fmt.Sprintf(`{"choices":[{"message":{"content":%s}}]}`, mustJSONString(t, content))
			client, _, _ := newPlanTestClient(t, response)
			if _, err := client.Plan(context.Background(), "prompt", nil); err == nil {
				t.Fatalf("Plan() error = nil for content %q, want error", content)
			}
		})
	}
}

func TestClientPlanReturnsHTTPError(t *testing.T) {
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
	if _, err := client.Plan(context.Background(), "prompt", nil); err == nil || !strings.Contains(err.Error(), "429") || !strings.Contains(err.Error(), "rate limited") {
		t.Fatalf("Plan() HTTP error = %v, want status and response body", err)
	}
}

func TestClientPlanSystemPrefixIsStableAndFeedbackComesAfterIt(t *testing.T) {
	client, requests, _ := newPlanTestClient(t, toolResponse(t, submitTopologyTool, validPlanTopology()))
	if _, err := client.Plan(context.Background(), "first prompt", nil); err != nil {
		t.Fatalf("first Plan() error = %v", err)
	}
	feedback := []FeedbackItem{{Class: FailureCheck, Node: "alpha", ID: "alpha/svc.alpha.service", Expected: "active", Observed: "inactive"}}
	if _, err := client.Plan(context.Background(), "second prompt", feedback); err != nil {
		t.Fatalf("second Plan() error = %v", err)
	}
	if len(*requests) != 2 {
		t.Fatalf("requests = %d, want 2", len(*requests))
	}
	first := (*requests)[0]
	second := (*requests)[1]
	if len(first.Messages) < 2 || len(second.Messages) < 2 {
		t.Fatalf("messages = %#v / %#v, want system and user messages", first.Messages, second.Messages)
	}
	if first.Messages[0].Role != "system" || second.Messages[0].Role != "system" {
		t.Fatalf("first message roles = %q/%q, want system", first.Messages[0].Role, second.Messages[0].Role)
	}
	if first.Messages[0].Content != second.Messages[0].Content {
		t.Fatalf("system prefix differs between calls:\n%q\n%q", first.Messages[0].Content, second.Messages[0].Content)
	}
	for _, fragment := range []string{"submit_topology", "submit_vm_spec", "report_unsupported", "catalog", "alpha", "beta"} {
		if !strings.Contains(first.Messages[0].Content, fragment) {
			t.Errorf("system prefix lacks %q:\n%s", fragment, first.Messages[0].Content)
		}
	}
	if strings.Contains(first.Messages[0].Content, "first prompt") || strings.Contains(first.Messages[0].Content, "second prompt") {
		t.Errorf("system prefix contains variable prompt text: %q", first.Messages[0].Content)
	}
	firstUser := first.Messages[1].Content
	if !strings.Contains(firstUser, "first prompt") || strings.Contains(firstUser, "second prompt") {
		t.Errorf("first user message = %q", firstUser)
	}
	secondUser := second.Messages[1].Content
	for _, fragment := range []string{"second prompt", `"class":"check"`, `"node":"alpha"`, `"id":"alpha/svc.alpha.service"`, `"expected":"active"`, `"observed":"inactive"`} {
		if !strings.Contains(secondUser, fragment) {
			t.Errorf("second user message lacks %q: %s", fragment, secondUser)
		}
	}
	if strings.Contains(secondUser, "first prompt") {
		t.Errorf("second user message contains the old prompt: %q", secondUser)
	}
}

func TestClientPlanTopologyEnumComesFromCatalog(t *testing.T) {
	cat := planTestCatalog(t)
	client, requests, _ := newPlanTestClient(t, toolResponse(t, submitTopologyTool, validPlanTopology()))
	if _, err := client.Plan(context.Background(), "prompt", nil); err != nil {
		t.Fatalf("Plan() error = %v", err)
	}
	request := (*requests)[0]
	var topologyTool *chatTool
	for i := range request.Tools {
		if request.Tools[i].Function.Name == submitTopologyTool {
			topologyTool = &request.Tools[i]
			break
		}
	}
	if topologyTool == nil {
		t.Fatalf("submit_topology tool missing from %#v", request.Tools)
	}
	properties := nestedMap(t, topologyTool.Function.Parameters, "properties")
	nodes := nestedMap(t, properties["nodes"], "items")
	nodeProperties := nestedMap(t, nodes, "properties")
	role := nestedMap(t, nodeProperties, "role")
	gotEnum := role["enum"].([]any)
	wantNames := cat.Names()
	if len(gotEnum) != len(wantNames) {
		t.Fatalf("role enum = %#v, want %v", gotEnum, wantNames)
	}
	for i, name := range wantNames {
		if gotEnum[i] != name {
			t.Errorf("role enum[%d] = %#v, want %q", i, gotEnum[i], name)
		}
	}
	for _, name := range []string{"alpha", "beta"} {
		found := false
		for _, value := range gotEnum {
			if value == name {
				found = true
			}
		}
		if !found {
			t.Errorf("role enum %#v lacks catalog role %q", gotEnum, name)
		}
	}
}
