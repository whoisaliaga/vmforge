package topology_test

import (
	"testing"

	"github.com/whoisaliaga/vmforge/internal/topology"
)

func TestLooksLikeTopology(t *testing.T) {
	tests := []struct {
		name string
		data string
		want bool
	}{
		{
			name: "topology yaml",
			data: "name: lab\nnodes:\n  - name: web\n    role: node-exporter\n    resources: {cpus: 1, memory_mb: 512, disk_gb: 5}\n",
			want: true,
		},
		{
			name: "topology json",
			data: `{"name":"lab","nodes":[{"name":"web","role":"node-exporter","resources":{"cpus":1,"memory_mb":512,"disk_gb":5}}]}`,
			want: true,
		},
		{
			name: "topology without other keys",
			data: "nodes: []\n",
			want: true,
		},
		{
			name: "v1 spec",
			data: "name: web\nbase: ubuntu-24.04\nresources: {cpus: 1, memory_mb: 512, disk_gb: 5}\npackages: []\nusers:\n  - name: deploy\n    sudo: false\nservices: []\nfirewall: {default: deny, allow: []}\nnetwork: {interfaces: []}\n",
			want: false,
		},
		{
			name: "nested nodes is not top level",
			data: "name: web\nfirewall:\n  nodes: []\n",
			want: false,
		},
		{
			name: "empty",
			data: "",
			want: false,
		},
		{
			name: "scalar",
			data: "hello\n",
			want: false,
		},
		{
			name: "invalid yaml",
			data: "name: [unterminated\n",
			want: false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := topology.LooksLikeTopology([]byte(tt.data)); got != tt.want {
				t.Errorf("LooksLikeTopology(%q) = %v, want %v", tt.data, got, tt.want)
			}
		})
	}
}
