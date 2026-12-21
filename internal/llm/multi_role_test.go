package llm

import (
	"context"
	"reflect"
	"testing"

	"github.com/whoisaliaga/vmforge/internal/topology"
)

func TestClientPlanTopologySchemaAcceptsRolesListAndDecodesIt(t *testing.T) {
	cat := planTestCatalog(t)
	want := topology.Topology{
		Name: "lab",
		Nodes: []topology.Node{{
			Name: "hub",
			Roles: []topology.RoleRef{
				{Name: "alpha", Params: map[string]any{"label": "edge"}},
				{Name: "beta"},
			},
			Resources: topology.Resources{CPUs: 1, MemoryMB: 512, DiskGB: 5},
			Networks:  []string{"lab"},
		}},
		Networks: []topology.Network{{Name: "lab", Kind: "isolated", CIDR: "10.10.0.0/24"}},
	}
	client, requests, _ := newPlanTestClient(t, toolResponse(t, submitTopologyTool, want))
	plan, err := client.Plan(context.Background(), "prompt", nil)
	if err != nil {
		t.Fatalf("Plan() error = %v", err)
	}
	if plan.Kind != PlanTopology || !reflect.DeepEqual(plan.Topology, want) {
		t.Fatalf("Plan().Topology = %#v, want %#v", plan.Topology, want)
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
	roles := nestedMap(t, nodeProperties, "roles")
	items := nestedMap(t, roles, "items")
	itemProperties := nestedMap(t, items, "properties")
	name := nestedMap(t, itemProperties, "name")
	gotEnum := name["enum"].([]any)
	wantNames := cat.Names()
	if len(gotEnum) != len(wantNames) {
		t.Fatalf("roles name enum = %#v, want %v", gotEnum, wantNames)
	}
	for i, roleName := range wantNames {
		if gotEnum[i] != roleName {
			t.Errorf("roles name enum[%d] = %#v, want %q", i, gotEnum[i], roleName)
		}
	}
	if _, ok := itemProperties["params"]; !ok {
		t.Error("roles[] items schema lacks params")
	}
	if _, ok := nodeProperties["params"]; !ok {
		t.Error("node schema lacks single-role params")
	}
	anyOf, ok := nodes["anyOf"].([]any)
	if !ok || len(anyOf) != 2 {
		t.Fatalf("node schema anyOf = %#v, want two forms (role or roles)", nodes["anyOf"])
	}
}
