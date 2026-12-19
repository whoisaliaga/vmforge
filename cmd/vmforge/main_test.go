package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/judainho/vmforge/internal/manifest"
	"github.com/judainho/vmforge/internal/verify"
)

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

func TestStubCommandsReturnNotImplemented(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want string
	}{
		{name: "build prompt", args: []string{"build", "Ubuntu with Nginx"}, want: "build: not implemented\n"},
		{name: "spec", args: []string{"spec", "Ubuntu with Nginx"}, want: "spec: not implemented\n"},
		{name: "eval", args: []string{"eval", "--suite", "prompts/"}, want: "eval: not implemented\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			gotCode := run(tt.args, &stdout, &stderr)
			if gotCode != 1 || stdout.String() != "" || stderr.String() != tt.want {
				t.Fatalf("run(%v) = code %d, stdout %q, stderr %q; want code 1, empty stdout, stderr %q", tt.args, gotCode, stdout.String(), stderr.String(), tt.want)
			}
		})
	}
}
