package eval

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/whoisaliaga/vmforge/internal/llm"
	"github.com/whoisaliaga/vmforge/internal/pipeline"
	"github.com/whoisaliaga/vmforge/internal/policy"
	"github.com/whoisaliaga/vmforge/internal/spec"
	"gopkg.in/yaml.v3"
)

const validPromptYAML = `prompt: "Crea un servidor Ubuntu con el usuario deploy y SSH por llave."
spec:
  name: test-server
  base: ubuntu-24.04
  resources: {cpus: 1, memory_mb: 1024, disk_gb: 10}
  packages: []
  users: [{name: deploy, ssh_keys: [], sudo: false}]
  services: []
  firewall: {default: deny, allow: [{port: 22, proto: tcp}]}
  network: {interfaces: [{name: eth0, mode: dhcp}]}
`

func TestRepositorySuiteContainsThirtyValidReferenceSpecs(t *testing.T) {
	suite, err := LoadSuite("../../prompts")
	if err != nil {
		t.Fatalf("LoadSuite(../../prompts) error = %v", err)
	}
	if len(suite) != 30 {
		t.Fatalf("suite length = %d, want 30", len(suite))
	}
	entries, err := os.ReadDir("../../prompts")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 30 {
		t.Errorf("prompts directory entries = %d, want exactly 30 files", len(entries))
	}

	var hasSSHKey, hasSudo, hasNginx, hasDocker, hasDatabase bool
	for i, prompt := range suite {
		if prompt.Order != i+1 {
			t.Errorf("suite[%d].Order = %d, want %d", i, prompt.Order, i+1)
		}
		if prompt.ID == "" || strings.TrimSpace(prompt.Text) == "" {
			t.Errorf("suite[%d] has an empty ID or prompt: %#v", i, prompt)
		}
		if validationErrors := spec.Validate(prompt.Reference); len(validationErrors) != 0 {
			t.Errorf("%s reference spec is invalid: %v", prompt.ID, validationErrors)
		}
		if violations := policy.Default().Check(prompt.Reference); len(violations) != 0 {
			t.Errorf("%s reference spec violates policy: %v", prompt.ID, violations)
		}
		for _, user := range prompt.Reference.Users {
			hasSSHKey = hasSSHKey || len(user.SSHKeys) > 0
			hasSudo = hasSudo || user.Sudo
		}
		for _, pkg := range prompt.Reference.Packages {
			hasNginx = hasNginx || pkg == "nginx"
			hasDocker = hasDocker || pkg == "docker.io"
			hasDatabase = hasDatabase || pkg == "postgresql" || pkg == "mariadb-server"
		}
	}
	for name, covered := range map[string]bool{
		"SSH keys": hasSSHKey, "sudo": hasSudo, "nginx": hasNginx, "docker": hasDocker, "database": hasDatabase,
	} {
		if !covered {
			t.Errorf("repository suite does not cover %s", name)
		}
	}
}

func TestLoadSuiteSortsPromptsByNumericOrder(t *testing.T) {
	dir := t.TempDir()
	second := strings.Replace(validPromptYAML, "name: test-server", "name: second-server", 1)
	if err := os.WriteFile(filepath.Join(dir, "02-second.yaml"), []byte(second), 0o600); err != nil {
		t.Fatal(err)
	}
	first := strings.Replace(validPromptYAML, "Crea un servidor", "Crea el primer servidor", 1)
	if err := os.WriteFile(filepath.Join(dir, "01-first.yaml"), []byte(first), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("ignored"), 0o600); err != nil {
		t.Fatal(err)
	}

	suite, err := LoadSuite(dir)
	if err != nil {
		t.Fatalf("LoadSuite() error = %v", err)
	}
	if len(suite) != 2 || suite[0].ID != "01-first" || suite[0].Order != 1 || suite[1].ID != "02-second" || suite[1].Order != 2 {
		t.Fatalf("LoadSuite() = %#v, want numeric filename order", suite)
	}
	if !strings.Contains(suite[0].Text, "primer servidor") || suite[1].Reference.Name != "second-server" {
		t.Errorf("prompt text or reference spec was not loaded: %#v", suite)
	}
}

func TestLoadSuiteRejectsInvalidFiles(t *testing.T) {
	tests := []struct {
		name     string
		filename string
		contents string
		want     string
	}{
		{name: "bad filename", filename: "prompt.yaml", contents: validPromptYAML, want: "NN-slug.yaml"},
		{name: "unknown field", filename: "01-test.yaml", contents: validPromptYAML + "unexpected: true\n", want: "unexpected"},
		{name: "invalid spec", filename: "01-test.yaml", contents: strings.Replace(validPromptYAML, "cpus: 1", "cpus: 0", 1), want: "resources.cpus"},
		{name: "policy violation", filename: "01-test.yaml", contents: strings.Replace(validPromptYAML, "default: deny", "default: allow", 1), want: "firewall_default_deny"},
		{name: "empty prompt", filename: "01-test.yaml", contents: strings.Replace(validPromptYAML, `prompt: "Crea un servidor Ubuntu con el usuario deploy y SSH por llave."`, `prompt: ""`, 1), want: "prompt is required"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, tt.filename), []byte(tt.contents), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := LoadSuite(dir); err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("LoadSuite() error = %v, want error containing %q", err, tt.want)
			}
		})
	}
}

func TestAggregate(t *testing.T) {
	results := []PromptResult{
		{ID: "01", Verified: true, FirstAttemptSuccess: true, Attempts: 1, Retries: 0, Duration: 2 * time.Second, TokensIn: 10, TokensOut: 20, CacheTokens: 1, CostUSD: floatPointer(0.001), PolicyViolationsBlocked: 1},
		{ID: "02", Verified: true, FirstAttemptSuccess: false, Attempts: 2, Retries: 1, Duration: 3 * time.Second, TokensIn: 30, TokensOut: 40, CacheTokens: 2, CostUSD: floatPointer(0.002)},
		{ID: "03", Verified: false, FirstAttemptSuccess: false, Attempts: 3, Retries: 2, Duration: 5 * time.Second, TokensIn: 50, TokensOut: 60, CacheTokens: 3, CostUSD: floatPointer(0.003), PolicyViolationsBlocked: 2, Error: "not verified"},
	}
	got := Aggregate("vmforge", results)
	if got.Arm != "vmforge" || !reflect.DeepEqual(got.Results, results) {
		t.Fatalf("Aggregate() identity/results = %#v", got)
	}
	if math.Abs(got.FirstAttemptSuccessRate-1.0/3.0) > 1e-9 || math.Abs(got.SuccessRate-2.0/3.0) > 1e-9 {
		t.Errorf("success rates = %f/%f, want 1/3 and 2/3", got.FirstAttemptSuccessRate, got.SuccessRate)
	}
	if got.MeanRetries != 1 || got.TotalDuration != 10*time.Second {
		t.Errorf("mean retries/total duration = %f/%v, want 1/10s", got.MeanRetries, got.TotalDuration)
	}
	if got.TokensIn != 90 || got.TokensOut != 120 || got.CacheTokens != 6 || got.PolicyViolationsBlocked != 3 {
		t.Errorf("token/policy totals = %d/%d/%d/%d, want 90/120/6/3", got.TokensIn, got.TokensOut, got.CacheTokens, got.PolicyViolationsBlocked)
	}
	if got.CostUSD == nil || math.Abs(*got.CostUSD-0.006) > 1e-12 {
		t.Errorf("cost total = %v, want 0.006", got.CostUSD)
	}
	if empty := Aggregate("empty", nil); empty.FirstAttemptSuccessRate != 0 || empty.SuccessRate != 0 || empty.MeanRetries != 0 {
		t.Errorf("Aggregate(empty) rates are not zero: %#v", empty)
	}
}

type fakeArm struct {
	name    string
	results map[string]PromptResult
	errs    map[string]error
	calls   []string
}

func (a *fakeArm) Name() string { return a.name }

func (a *fakeArm) Run(_ context.Context, prompt Prompt) (PromptResult, error) {
	a.calls = append(a.calls, prompt.ID)
	return a.results[prompt.ID], a.errs[prompt.ID]
}

func TestRunSuiteRunsEveryArmAndRecordsPromptErrors(t *testing.T) {
	suite := []Prompt{{ID: "01", Order: 1, Text: "one"}, {ID: "02", Order: 2, Text: "two"}}
	vmforge := &fakeArm{name: "vmforge", results: map[string]PromptResult{
		"01": {Verified: true, FirstAttemptSuccess: true, Attempts: 1, Duration: time.Second},
		"02": {Attempts: 2, Retries: 1, Duration: 2 * time.Second},
	}, errs: map[string]error{"02": errors.New("generation exhausted")}}
	baseline := &fakeArm{name: "baseline", results: map[string]PromptResult{
		"01": {Verified: false, Attempts: 1, Duration: 3 * time.Second},
		"02": {Verified: true, FirstAttemptSuccess: true, Attempts: 1, Duration: 4 * time.Second},
	}}

	report, err := RunSuite(context.Background(), suite, vmforge, baseline)
	if err != nil {
		t.Fatalf("RunSuite() error = %v", err)
	}
	if len(report.Arms) != 2 || report.Arms[0].Arm != "vmforge" || report.Arms[1].Arm != "baseline" {
		t.Fatalf("report arms = %#v", report.Arms)
	}
	if !reflect.DeepEqual(vmforge.calls, []string{"01", "02"}) || !reflect.DeepEqual(baseline.calls, []string{"01", "02"}) {
		t.Errorf("arm calls = %v/%v", vmforge.calls, baseline.calls)
	}
	failed := report.Arms[0].Results[1]
	if failed.ID != "02" || failed.Arm != "vmforge" || failed.Verified || failed.Error != "generation exhausted" {
		t.Errorf("arm error was not recorded per prompt: %#v", failed)
	}
	if report.Arms[0].SuccessRate != 0.5 || report.Arms[1].SuccessRate != 0.5 || report.Arms[0].TotalDuration != 3*time.Second {
		t.Errorf("RunSuite aggregation = %#v", report.Arms)
	}
}

func TestRunSuiteRejectsDuplicateArmNames(t *testing.T) {
	one := &fakeArm{name: "same"}
	two := &fakeArm{name: "same"}
	if _, err := RunSuite(context.Background(), []Prompt{{ID: "01"}}, one, two); err == nil || !strings.Contains(err.Error(), "duplicate arm") {
		t.Fatalf("RunSuite() error = %v, want duplicate arm error", err)
	}
}

func TestRenderTableAndJSON(t *testing.T) {
	report := Report{Arms: []ArmReport{
		Aggregate("vmforge", []PromptResult{{Verified: true, FirstAttemptSuccess: true, Attempts: 1, Duration: 90 * time.Second, TokensIn: 100, TokensOut: 200, CacheTokens: 20, CostUSD: floatPointer(0.105604)}}),
		Aggregate("baseline", []PromptResult{{Verified: false, Attempts: 1, Retries: 0, Duration: 30 * time.Second, TokensIn: 50, TokensOut: 75, CacheTokens: 5, CostUSD: floatPointer(0.041401)}}),
	}}
	table := RenderTable(report)
	for _, fragment := range []string{"| Arm |", "First-attempt success", "Mean retries", "Policy violations blocked", "Cache tokens", "Cost (USD)", "| vmforge | 100.0% | 100.0%", "| baseline | 0.0% | 0.0%", "| total |", "$0.105604", "$0.041401", "$0.147005", "1m30s"} {
		if !strings.Contains(table, fragment) {
			t.Errorf("RenderTable() does not contain %q:\n%s", fragment, table)
		}
	}
	encoded, err := RenderJSON(report)
	if err != nil {
		t.Fatalf("RenderJSON() error = %v", err)
	}
	var decoded Report
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatalf("RenderJSON() returned invalid JSON: %v\n%s", err, encoded)
	}
	if len(decoded.Arms) != 2 || decoded.Arms[0].TokensOut != 200 || decoded.Arms[0].CacheTokens != 20 || decoded.Arms[0].CostUSD == nil || *decoded.Arms[0].CostUSD != 0.105604 || len(decoded.Arms[0].Results) != 1 {
		t.Errorf("JSON report = %#v", decoded)
	}
}

func floatPointer(value float64) *float64 { return &value }

func TestVMForgeArmMapsPipelineMetrics(t *testing.T) {
	generator := llm.NewFakeGenerator(llm.FakeResponse{Spec: validEvalSpec("web")})
	arm := NewVMForgeArm(generator, pipeline.Options{Build: func(context.Context, spec.VMSpec, pipeline.Options) (pipeline.Result, error) {
		return pipeline.Result{Verified: true}, nil
	}})
	got, err := arm.Run(context.Background(), Prompt{ID: "01-web", Text: "Nginx"})
	if err != nil {
		t.Fatalf("VMForgeArm.Run() error = %v", err)
	}
	if arm.Name() != "vmforge" || !got.Verified || !got.FirstAttemptSuccess || got.Attempts != 1 || got.Retries != 0 || got.Arm != "vmforge" || got.ID != "01-web" {
		t.Errorf("VMForgeArm.Run() = %#v", got)
	}
}

func TestBaselineSeedContainsOnlyTemporaryHarnessUser(t *testing.T) {
	seed, err := baselineSeed(validEvalSpec("reference"), "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIAABAgMEBQYHCAkKCwwNDg8QERITFBUWFxgZGhscHR4f", "i-test")
	if err != nil {
		t.Fatalf("baselineSeed() error = %v", err)
	}
	var userData struct {
		Users []struct {
			Name string   `yaml:"name"`
			Sudo string   `yaml:"sudo"`
			Keys []string `yaml:"ssh_authorized_keys"`
		} `yaml:"users"`
	}
	if err := yaml.Unmarshal(seed.UserData, &userData); err != nil {
		t.Fatalf("decode baseline user-data: %v\n%s", err, seed.UserData)
	}
	if len(userData.Users) != 1 || userData.Users[0].Name != "vmforge" || userData.Users[0].Sudo != "ALL=(ALL) NOPASSWD:ALL" || len(userData.Users[0].Keys) != 1 {
		t.Errorf("baseline users = %#v, want only root-capable vmforge", userData.Users)
	}
	if strings.Contains(string(seed.UserData), "nginx") || strings.Contains(string(seed.UserData), "deploy") {
		t.Errorf("baseline seed pre-provisions reference configuration:\n%s", seed.UserData)
	}
	if len(seed.MetaData) == 0 || len(seed.NetworkConfig) == 0 {
		t.Errorf("baseline seed metadata/network config is incomplete: %#v", seed)
	}
}

func validEvalSpec(name string) spec.VMSpec {
	return spec.VMSpec{
		Name:      name,
		Base:      spec.SupportedBase,
		Resources: spec.Resources{CPUs: 1, MemoryMB: 1024, DiskGB: 10},
		Packages:  []string{"nginx"},
		Users:     []spec.User{{Name: "deploy", SSHKeys: []string{}, Sudo: false}},
		Services:  []string{"nginx"},
		Firewall:  spec.Firewall{Default: "deny", Allow: []spec.FirewallRule{{Port: 22, Proto: "tcp"}}},
		Network:   spec.Network{Interfaces: []spec.Interface{{Name: "eth0", Mode: "dhcp"}}},
	}
}
