package pipeline

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/whoisaliaga/vmforge/internal/llm"
	"github.com/whoisaliaga/vmforge/internal/manifest"
	"github.com/whoisaliaga/vmforge/internal/spec"
	"github.com/whoisaliaga/vmforge/internal/verify"
)

func promptTestSpec(name string) spec.VMSpec {
	return spec.VMSpec{
		Name:      name,
		Base:      spec.SupportedBase,
		Resources: spec.Resources{CPUs: 2, MemoryMB: 2048, DiskGB: 20},
		Packages:  []string{"nginx"},
		Users:     []spec.User{{Name: "deploy"}},
		Services:  []string{"nginx"},
		Firewall:  spec.Firewall{Default: "deny", Allow: []spec.FirewallRule{{Port: 22, Proto: "tcp"}}},
		Network:   spec.Network{Interfaces: []spec.Interface{{Name: "eth0", Mode: "dhcp"}}},
	}
}

type fakeBuildStep struct {
	results []Result
	calls   []spec.VMSpec
}

func (f *fakeBuildStep) build(_ context.Context, input spec.VMSpec, _ Options) (Result, error) {
	f.calls = append(f.calls, input)
	if len(f.results) == 0 {
		return Result{}, errors.New("unexpected build")
	}
	result := f.results[0]
	f.results = f.results[1:]
	result.Manifest.Spec = input
	return result, nil
}

func passingResult() Result {
	checks := []verify.Check{{ID: "svc.nginx.service", Expected: "active", Observed: "active", Passed: true}}
	return Result{ImagePath: "web.qcow2", Checks: checks, Verified: true, Manifest: manifest.Manifest{Checks: checks, Verified: true}}
}

func failingResult() Result {
	checks := []verify.Check{{ID: "svc.nginx.service", Expected: "active", Observed: "inactive", Passed: false}}
	return Result{ImagePath: "web.qcow2", Checks: checks, Verified: false, Manifest: manifest.Manifest{Checks: checks, Verified: false}}
}

func TestRunPromptSucceedsOnFirstAttemptAndRecordsManifest(t *testing.T) {
	input := promptTestSpec("web")
	generator := llm.NewFakeGenerator(llm.FakeResponse{Spec: input})
	generator.ModelID = "test-model"
	manifestPath := filepath.Join(t.TempDir(), "web.qcow2.manifest.json")
	buildResult := passingResult()
	buildResult.ManifestPath = manifestPath
	builder := &fakeBuildStep{results: []Result{buildResult}}

	result, err := RunPrompt(context.Background(), "Ubuntu with Nginx", generator, Options{Build: builder.build})
	if err != nil {
		t.Fatalf("RunPrompt() error = %v", err)
	}
	if !result.Verified || len(builder.calls) != 1 || len(generator.Calls) != 1 {
		t.Fatalf("RunPrompt() verified/builds/generations = %t/%d/%d", result.Verified, len(builder.calls), len(generator.Calls))
	}
	if len(generator.Calls[0].Feedback) != 0 {
		t.Errorf("initial feedback = %#v, want none", generator.Calls[0].Feedback)
	}
	if result.Manifest.Prompt != "Ubuntu with Nginx" || result.Manifest.Model != "test-model" || result.Manifest.Retries != 0 {
		t.Errorf("manifest metadata = prompt %q, model %q, retries %d", result.Manifest.Prompt, result.Manifest.Model, result.Manifest.Retries)
	}
	stored, err := manifest.Load(manifestPath)
	if err != nil {
		t.Fatalf("load stored manifest: %v", err)
	}
	if stored.Prompt != "Ubuntu with Nginx" || stored.Model != "test-model" || stored.Retries != 0 || !stored.Verified {
		t.Errorf("stored manifest metadata = %#v", stored)
	}
}

func TestRunPromptCorrectsDryValidationAndPolicyFailuresWithoutBuilding(t *testing.T) {
	invalid := promptTestSpec("invalid")
	invalid.Resources.CPUs = 0
	invalid.Firewall.Default = "allow"
	valid := promptTestSpec("corrected")
	generator := llm.NewFakeGenerator(llm.FakeResponse{Spec: invalid}, llm.FakeResponse{Spec: valid})
	builder := &fakeBuildStep{results: []Result{passingResult()}}

	result, err := RunPrompt(context.Background(), "prompt", generator, Options{Build: builder.build})
	if err != nil {
		t.Fatalf("RunPrompt() error = %v", err)
	}
	if !result.Verified || len(builder.calls) != 1 || !reflect.DeepEqual(builder.calls[0], valid) {
		t.Fatalf("verified/build calls = %t/%#v, want one build of corrected spec", result.Verified, builder.calls)
	}
	if result.Manifest.Retries != 1 {
		t.Errorf("Retries = %d, want 1", result.Manifest.Retries)
	}
	if len(generator.Calls) != 2 || len(generator.Calls[1].Feedback) != 2 {
		t.Fatalf("generation feedback = %#v, want validation and policy failures", generator.Calls)
	}
	classes := []llm.FailureClass{generator.Calls[1].Feedback[0].Class, generator.Calls[1].Feedback[1].Class}
	if !reflect.DeepEqual(classes, []llm.FailureClass{llm.FailureValidation, llm.FailurePolicy}) {
		t.Errorf("feedback classes = %v", classes)
	}
}

func TestRunPromptCorrectsFailedChecks(t *testing.T) {
	first := promptTestSpec("first")
	second := promptTestSpec("second")
	generator := llm.NewFakeGenerator(llm.FakeResponse{Spec: first}, llm.FakeResponse{Spec: second})
	builder := &fakeBuildStep{results: []Result{failingResult(), passingResult()}}

	result, err := RunPrompt(context.Background(), "prompt", generator, Options{Build: builder.build})
	if err != nil {
		t.Fatalf("RunPrompt() error = %v", err)
	}
	if !result.Verified || len(builder.calls) != 2 || result.Manifest.Retries != 1 {
		t.Fatalf("verified/builds/retries = %t/%d/%d", result.Verified, len(builder.calls), result.Manifest.Retries)
	}
	feedback := generator.Calls[1].Feedback
	want := []llm.FeedbackItem{{Class: llm.FailureCheck, ID: "svc.nginx.service", Expected: "active", Observed: "inactive"}}
	if !reflect.DeepEqual(feedback, want) {
		t.Errorf("check feedback = %#v, want %#v", feedback, want)
	}
}

func TestRunPromptDoesNotRebuildIdenticalFailedSpec(t *testing.T) {
	input := promptTestSpec("same")
	generator := llm.NewFakeGenerator(llm.FakeResponse{Spec: input}, llm.FakeResponse{Spec: input})
	builder := &fakeBuildStep{results: []Result{failingResult()}}

	result, err := RunPrompt(context.Background(), "prompt", generator, Options{Build: builder.build})
	if err != nil {
		t.Fatalf("RunPrompt() error = %v, want failed verification result", err)
	}
	if result.Verified || len(builder.calls) != 1 || len(generator.Calls) != 2 {
		t.Fatalf("verified/builds/generations = %t/%d/%d, want false/1/2", result.Verified, len(builder.calls), len(generator.Calls))
	}
	if result.Manifest.Retries != 1 {
		t.Errorf("Retries = %d, want 1", result.Manifest.Retries)
	}
}

func TestRunPromptStopsAfterThreeFailedBuilds(t *testing.T) {
	generator := llm.NewFakeGenerator(
		llm.FakeResponse{Spec: promptTestSpec("first")},
		llm.FakeResponse{Spec: promptTestSpec("second")},
		llm.FakeResponse{Spec: promptTestSpec("third")},
	)
	builder := &fakeBuildStep{results: []Result{failingResult(), failingResult(), failingResult()}}

	result, err := RunPrompt(context.Background(), "prompt", generator, Options{Build: builder.build})
	if err != nil {
		t.Fatalf("RunPrompt() error = %v, want failed verification result", err)
	}
	if result.Verified || len(builder.calls) != 3 || len(generator.Calls) != 3 || result.Manifest.Retries != 2 {
		t.Fatalf("verified/builds/generations/retries = %t/%d/%d/%d", result.Verified, len(builder.calls), len(generator.Calls), result.Manifest.Retries)
	}
}

func TestRunPromptStopsAfterThreeInvalidSpecsWithoutBuilding(t *testing.T) {
	invalid := promptTestSpec("invalid")
	invalid.Resources.CPUs = 0
	generator := llm.NewFakeGenerator(llm.FakeResponse{Spec: invalid}, llm.FakeResponse{Spec: invalid}, llm.FakeResponse{Spec: invalid})
	builder := &fakeBuildStep{}

	result, err := RunPrompt(context.Background(), "prompt", generator, Options{Build: builder.build})
	if err == nil || !strings.Contains(err.Error(), "3 attempts") {
		t.Fatalf("RunPrompt() error = %v, want three-attempt exhaustion", err)
	}
	if len(builder.calls) != 0 || len(generator.Calls) != 3 || result.Verified {
		t.Fatalf("builds/generations/verified = %d/%d/%t", len(builder.calls), len(generator.Calls), result.Verified)
	}
}

func TestRunPromptReturnsGeneratorAndBuildErrors(t *testing.T) {
	generatorErr := errors.New("generator failed")
	generator := llm.NewFakeGenerator(llm.FakeResponse{Err: generatorErr})
	if _, err := RunPrompt(context.Background(), "prompt", generator, Options{Build: (&fakeBuildStep{}).build}); !errors.Is(err, generatorErr) {
		t.Fatalf("generator error = %v, want wrapped generator error", err)
	}

	buildErr := errors.New("build failed")
	input := promptTestSpec("web")
	generator = llm.NewFakeGenerator(llm.FakeResponse{Spec: input})
	build := func(context.Context, spec.VMSpec, Options) (Result, error) { return Result{}, buildErr }
	if _, err := RunPrompt(context.Background(), "prompt", generator, Options{Build: build}); !errors.Is(err, buildErr) {
		t.Fatalf("build error = %v, want wrapped build error", err)
	}
}
