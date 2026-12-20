package main

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"
)

func TestExampleSpecsValidate(t *testing.T) {
	for _, name := range []string{"web-deploy.yaml", "smoke.yaml"} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join("..", "..", "examples", name)
			var stdout, stderr bytes.Buffer
			gotCode := run([]string{"validate", path}, &stdout, &stderr)
			if gotCode != 0 || stdout.String() != "OK\n" || stderr.String() != "" {
				t.Fatalf("run(validate %s) = code %d, stdout %q, stderr %q; want 0, %q, empty stderr", path, gotCode, stdout.String(), stderr.String(), "OK\n")
			}
		})
	}
}

func TestExampleTopologyValidatesThroughCLI(t *testing.T) {
	tests := []struct {
		name      string
		fragments []string
	}{
		{name: "lab-exporters.yaml", fragments: []string{"lab-exporters", "nodes: 2", "networks: 1", "cpus: 2", "memory_mb: 2048"}},
		{name: "lab-monitoring.yaml", fragments: []string{"lab-monitoring", "nodes: 3", "networks: 1", "cpus: 3", "memory_mb: 3584"}},
		{name: "lab-k3s.yaml", fragments: []string{"lab-k3s", "nodes: 3", "networks: 1", "cpus: 4", "memory_mb: 4096"}},
		{name: "web-docker-tls.yaml", fragments: []string{"web-docker-tls", "nodes: 1", "networks: 1", "cpus: 2", "memory_mb: 2048"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join("..", "..", "examples", tt.name)
			var stdout, stderr bytes.Buffer
			gotCode := run([]string{"validate", path}, &stdout, &stderr)
			if gotCode != 0 || stderr.String() != "" {
				t.Fatalf("run(validate %s) = code %d, stderr %q; want 0 and empty stderr", path, gotCode, stderr.String())
			}
			if !strings.HasPrefix(stdout.String(), "OK\n") {
				t.Fatalf("validate topology stdout = %q, want leading OK", stdout.String())
			}
			for _, fragment := range tt.fragments {
				if !strings.Contains(stdout.String(), fragment) {
					t.Errorf("validate topology stdout = %q, want fragment %q", stdout.String(), fragment)
				}
			}
		})
	}
}
