package main

import (
	"bytes"
	"path/filepath"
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
