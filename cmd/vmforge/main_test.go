package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/whoisaliaga/vmforge/internal/llm"
	"github.com/whoisaliaga/vmforge/internal/manifest"
	"github.com/whoisaliaga/vmforge/internal/pipeline"
	"github.com/whoisaliaga/vmforge/internal/spec"
	"github.com/whoisaliaga/vmforge/internal/verify"
)

type meteredGenerator struct {
	*llm.FakeGenerator
	usage llm.TokenUsage
}

func (g *meteredGenerator) Generate(ctx context.Context, prompt string, feedback []llm.FeedbackItem) (spec.VMSpec, error) {
	generated, err := g.FakeGenerator.Generate(ctx, prompt, feedback)
	g.usage.TokensIn += 100
	g.usage.TokensOut += 50
	g.usage.CacheTokens += 20
	return generated, err
}

func (g *meteredGenerator) Usage() llm.TokenUsage { return g.usage }

const cliValidSpec = `name: web-deploy
base: ubuntu-24.04
resources: { cpus: 2, memory_mb: 2048, disk_gb: 20 }
packages: [nginx, docker.io]
users:
  - name: deploy
    ssh_keys: ["ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIAABAgMEBQYHCAkKCwwNDg8QERITFBUWFxgZGhscHR4f"]
    sudo: false
services: [nginx, docker]
firewall:
  default: deny
  allow: [{ port: 22, proto: tcp }, { port: 443, proto: tcp }]
network:
  interfaces: [{ name: eth0, mode: dhcp }]
`

func TestValidateCommand(t *testing.T) {
	tests := []struct {
		name       string
		contents   string
		wantCode   int
		wantStdout string
		wantStderr string
	}{
		{name: "valid", contents: cliValidSpec, wantCode: 0, wantStdout: "OK\n", wantStderr: ""},
		{name: "schema error", contents: strings.Replace(cliValidSpec, "cpus: 2", "cpus: 0", 1), wantCode: 1, wantStdout: "", wantStderr: "resources.cpus: must be at least 1\n"},
		{name: "policy error", contents: strings.Replace(cliValidSpec, "default: deny", "default: allow", 1), wantCode: 1, wantStdout: "", wantStderr: "firewall.default: firewall default must be deny (rule: firewall_default_deny)\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "spec.yaml")
			if err := os.WriteFile(path, []byte(tt.contents), 0o600); err != nil {
				t.Fatal(err)
			}
			var stdout, stderr bytes.Buffer
			gotCode := run([]string{"validate", path}, &stdout, &stderr)
			if gotCode != tt.wantCode || stdout.String() != tt.wantStdout || stderr.String() != tt.wantStderr {
				t.Fatalf("run(validate) = code %d, stdout %q, stderr %q; want %d, %q, %q", gotCode, stdout.String(), stderr.String(), tt.wantCode, tt.wantStdout, tt.wantStderr)
			}
		})
	}
}

func TestValidateCommandRejectsUnknownField(t *testing.T) {
	path := filepath.Join(t.TempDir(), "spec.yaml")
	if err := os.WriteFile(path, []byte(cliValidSpec+"runcmd: [reboot]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	gotCode := run([]string{"validate", path}, &stdout, &stderr)
	if gotCode != 1 || stdout.String() != "" || !strings.Contains(stderr.String(), "$:") || !strings.Contains(stderr.String(), "field runcmd not found") {
		t.Fatalf("run(validate unknown field) = code %d, stdout %q, stderr %q", gotCode, stdout.String(), stderr.String())
	}
}

func TestValidateCommandReadError(t *testing.T) {
	var stdout, stderr bytes.Buffer
	path := filepath.Join(t.TempDir(), "missing.yaml")
	gotCode := run([]string{"validate", path}, &stdout, &stderr)
	if gotCode != 1 || stdout.String() != "" || !strings.HasPrefix(stderr.String(), "read spec: ") {
		t.Fatalf("run(validate missing file) = code %d, stdout %q, stderr %q", gotCode, stdout.String(), stderr.String())
	}
}

func TestManifestCommand(t *testing.T) {
	dir := t.TempDir()
	imagePath := filepath.Join(dir, "web.qcow2")
	want := manifest.Manifest{
		Version:     1,
		ImagePath:   imagePath,
		ImageSHA256: "image-sha",
		Verified:    false,
		Checks: []verify.Check{{
			ID: "svc.nginx.service", Kind: "service",
			Expected: "active", Observed: "inactive", Passed: false,
		}},
	}
	if err := manifest.Save(manifest.PathForImage(imagePath), want); err != nil {
		t.Fatalf("Save() error = %v", err)
	}

	var stdout, stderr bytes.Buffer
	gotCode := run([]string{"manifest", imagePath}, &stdout, &stderr)
	if gotCode != 0 || stderr.String() != "" {
		t.Fatalf("run(manifest) = code %d, stderr %q; want code 0 and empty stderr", gotCode, stderr.String())
	}
	if !strings.HasPrefix(stdout.String(), "{\n  \"version\": 1,") {
		t.Errorf("manifest output is not indented JSON: %q", stdout.String())
	}
	var got manifest.Manifest
	if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
		t.Fatalf("manifest output is invalid JSON: %v", err)
	}
	if got.Version != want.Version || got.ImagePath != want.ImagePath || got.ImageSHA256 != want.ImageSHA256 || got.Verified != want.Verified || len(got.Checks) != 1 || got.Checks[0] != want.Checks[0] {
		t.Errorf("manifest output = %#v, want %#v", got, want)
	}
}

func TestVerifyCommandRequiresManifest(t *testing.T) {
	imagePath := filepath.Join(t.TempDir(), "image.qcow2")
	var stdout, stderr bytes.Buffer
	gotCode := run([]string{"verify", imagePath}, &stdout, &stderr)
	if gotCode != 1 || stdout.String() != "" {
		t.Fatalf("run(verify without manifest) = code %d, stdout %q", gotCode, stdout.String())
	}
	if !strings.Contains(stderr.String(), "load manifest") || !strings.Contains(stderr.String(), manifest.PathForImage(imagePath)) {
		t.Fatalf("run(verify without manifest) stderr = %q, want manifest path and load error", stderr.String())
	}
}

func TestPromptCommandsRequireExactlyOneDescription(t *testing.T) {
	tests := [][]string{
		{"spec"},
		{"spec", "one", "two"},
		{"build"},
		{"build", "one", "two"},
	}
	for _, args := range tests {
		t.Run(strings.Join(args, "_"), func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			gotCode := run(args, &stdout, &stderr)
			if gotCode != 1 || stdout.String() != "" || !strings.Contains(stderr.String(), "arg(s)") {
				t.Fatalf("run(%v) = code %d, stdout %q, stderr %q; want argument error", args, gotCode, stdout.String(), stderr.String())
			}
		})
	}
}

func TestSpecCommandGeneratesValidSpec(t *testing.T) {
	want := spec.VMSpec{
		Name: "web", Base: spec.SupportedBase,
		Resources: spec.Resources{CPUs: 2, MemoryMB: 2048, DiskGB: 20},
		Packages:  []string{"nginx"}, Users: []spec.User{{Name: "deploy", SSHKeys: []string{}}},
		Services: []string{"nginx"},
		Firewall: spec.Firewall{Default: "deny", Allow: []spec.FirewallRule{{Port: 22, Proto: "tcp"}}},
		Network:  spec.Network{Interfaces: []spec.Interface{{Name: "eth0", Mode: "dhcp"}}},
	}
	generator := &meteredGenerator{FakeGenerator: llm.NewFakeGenerator(llm.FakeResponse{Spec: want})}
	generator.ModelID = llm.DefaultModel
	root := newRootCommandWithGenerator(func(model string) (llm.SpecGenerator, error) {
		if model != "test-model" {
			t.Errorf("model = %q, want test-model", model)
		}
		return generator, nil
	})
	var stdout, stderr bytes.Buffer
	root.SetOut(&stdout)
	root.SetErr(&stderr)
	root.SetArgs([]string{"spec", "--model", "test-model", "Ubuntu with Nginx"})
	if err := root.Execute(); err != nil {
		t.Fatalf("spec command error = %v, stderr %q", err, stderr.String())
	}
	var got spec.VMSpec
	if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
		t.Fatalf("spec output is not JSON: %v\n%s", err, stdout.String())
	}
	if got.Name != want.Name || got.Base != want.Base || len(generator.Calls) != 1 || generator.Calls[0].Prompt != "Ubuntu with Nginx" {
		t.Errorf("spec output/calls = %#v/%#v", got, generator.Calls)
	}
	wantStderr := "tokens: 100 in, 50 out, 20 cache; cost: $0.000034\n"
	if stderr.String() != wantStderr {
		t.Errorf("spec stderr = %q, want %q", stderr.String(), wantStderr)
	}
}

func TestSpecCommandRejectsInvalidGeneratedSpec(t *testing.T) {
	input := spec.VMSpec{Firewall: spec.Firewall{Default: "allow"}}
	generator := llm.NewFakeGenerator(llm.FakeResponse{Spec: input})
	root := newRootCommandWithGenerator(func(string) (llm.SpecGenerator, error) { return generator, nil })
	var stdout, stderr bytes.Buffer
	root.SetOut(&stdout)
	root.SetErr(&stderr)
	root.SetArgs([]string{"spec", "prompt"})
	if err := root.Execute(); !errors.Is(err, errValidation) {
		t.Fatalf("spec command error = %v, want errValidation", err)
	}
	if stdout.String() != "" || !strings.Contains(stderr.String(), "firewall_default_deny") {
		t.Errorf("spec invalid stdout/stderr = %q/%q", stdout.String(), stderr.String())
	}
}

func TestBuildFromDoesNotConstructGenerator(t *testing.T) {
	calls := 0
	root := newRootCommandWithGenerator(func(string) (llm.SpecGenerator, error) {
		calls++
		return nil, errors.New("unexpected generator construction")
	})
	var stdout, stderr bytes.Buffer
	root.SetOut(&stdout)
	root.SetErr(&stderr)
	root.SetArgs([]string{"build", "--from", filepath.Join(t.TempDir(), "missing.yaml")})
	if err := root.Execute(); err == nil || !strings.HasPrefix(err.Error(), "read spec: ") {
		t.Fatalf("build --from error = %v, want spec read error", err)
	}
	if calls != 0 {
		t.Errorf("generator factory calls = %d, want 0", calls)
	}
}

func TestPrintBuildSummaryPreservesBuildFromOutput(t *testing.T) {
	result := pipeline.Result{
		ImagePath: "web.qcow2", ManifestPath: "web.qcow2.manifest.json", Verified: false,
		Checks: []verify.Check{
			{ID: "passed.check", Passed: true},
			{ID: "svc.nginx.service", Expected: "active", Observed: "inactive", Passed: false},
		},
		AsBuiltChecks: []verify.Check{
			{ID: "passed.asbuilt", Passed: true},
			{ID: "pkg.nginx", Expected: "install ok installed", Observed: "not installed", Passed: false},
		},
	}
	var output bytes.Buffer
	printBuildSummary(&output, result)
	want := "image: web.qcow2\n" +
		"manifest: web.qcow2.manifest.json\n" +
		"verified: false\n" +
		"failed: svc.nginx.service\n" +
		"  expected: active\n" +
		"  observed: inactive\n" +
		"checks: 1 passed, 1 failed\n" +
		"failed as-built: pkg.nginx\n" +
		"  expected: install ok installed\n" +
		"  observed: not installed\n" +
		"as-built: 1 passed, 1 failed\n"
	if output.String() != want {
		t.Errorf("printBuildSummary() = %q, want %q", output.String(), want)
	}
}

func TestPrintBuildSummaryIncludesPromptUsageAndCost(t *testing.T) {
	cost := 0.03364
	result := pipeline.Result{
		ImagePath: "web.qcow2", ManifestPath: "web.qcow2.manifest.json", Verified: true, Attempts: 1,
		TokensIn: 100000, TokensOut: 50000, CacheTokens: 20000,
		Manifest: manifest.Manifest{CostUSD: &cost},
	}
	var output bytes.Buffer
	printBuildSummary(&output, result)
	if !strings.Contains(output.String(), "tokens: 100000 in, 50000 out, 20000 cache; cost: $0.033640\n") {
		t.Errorf("printBuildSummary() lacks prompt tokens/USD:\n%s", output.String())
	}
}

func TestEvalCommandRequiresSuite(t *testing.T) {
	var stdout, stderr bytes.Buffer
	gotCode := run([]string{"eval"}, &stdout, &stderr)
	if gotCode != 1 || stdout.String() != "" || !strings.Contains(stderr.String(), "suite") {
		t.Fatalf("run(eval without suite) = code %d, stdout %q, stderr %q", gotCode, stdout.String(), stderr.String())
	}
}
