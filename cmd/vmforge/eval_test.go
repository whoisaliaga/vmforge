package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/judainho/vmforge/internal/eval"
	"github.com/judainho/vmforge/internal/llm"
	"github.com/judainho/vmforge/internal/spec"
)

type dualGenerator struct{}

func (dualGenerator) Generate(context.Context, string, []llm.FeedbackItem) (spec.VMSpec, error) {
	return spec.VMSpec{}, nil
}

func (dualGenerator) GenerateScript(context.Context, string) (string, error) {
	return "true\n", nil
}

func TestEvalCommandRunsBothArmsAndPrintsComparison(t *testing.T) {
	dir := t.TempDir()
	contents := `prompt: "Crea un servidor con Nginx."
spec:
  name: web
  base: ubuntu-24.04
  resources: {cpus: 1, memory_mb: 1024, disk_gb: 10}
  packages: [nginx]
  users: [{name: deploy, ssh_keys: [], sudo: false}]
  services: [nginx]
  firewall: {default: deny, allow: [{port: 22, proto: tcp}, {port: 80, proto: tcp}]}
  network: {interfaces: [{name: eth0, mode: dhcp}]}
`
	if err := os.WriteFile(filepath.Join(dir, "01-web.yaml"), []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
	factoryCalls := 0
	root := newRootCommandWithEvaluation(func(model string) (llm.SpecGenerator, error) {
		factoryCalls++
		if model != "test-model" {
			t.Errorf("model = %q, want test-model", model)
		}
		return dualGenerator{}, nil
	}, func(_ context.Context, suite []eval.Prompt, arms ...eval.Arm) (eval.Report, error) {
		if len(suite) != 1 || suite[0].ID != "01-web" {
			t.Errorf("suite = %#v", suite)
		}
		if len(arms) != 2 || arms[0].Name() != "vmforge" || arms[1].Name() != "baseline" {
			t.Errorf("arms = %#v", arms)
		}
		return eval.Report{Arms: []eval.ArmReport{
			eval.Aggregate("vmforge", []eval.PromptResult{{Verified: true, FirstAttemptSuccess: true}}),
			eval.Aggregate("baseline", []eval.PromptResult{{Verified: true, FirstAttemptSuccess: true}}),
		}}, nil
	})
	var stdout, stderr bytes.Buffer
	root.SetOut(&stdout)
	root.SetErr(&stderr)
	root.SetArgs([]string{"eval", "--suite", dir, "--model", "test-model"})
	if err := root.Execute(); err != nil {
		t.Fatalf("eval command error = %v, stderr %q", err, stderr.String())
	}
	if factoryCalls != 1 {
		t.Errorf("generator factory calls = %d, want 1 shared Claude generator", factoryCalls)
	}
	for _, fragment := range []string{"| vmforge |", "| baseline |", "100.0%"} {
		if !strings.Contains(stdout.String(), fragment) {
			t.Errorf("eval stdout does not contain %q: %q", fragment, stdout.String())
		}
	}
	if stderr.String() != "" {
		t.Errorf("eval stderr = %q, want empty", stderr.String())
	}
}
