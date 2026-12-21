package catalog_test

import (
	"strings"
	"testing"
	"testing/fstest"

	"github.com/whoisaliaga/vmforge/internal/catalog"
)

func roleWithTemplateMode(modeLine string) fstest.MapFS {
	yaml := `role: mode-probe
version: 1
tier: curated
summary: write_template mode validation
sources:
  - id: tarball
    kind: archive
    url: https://github.com/prometheus/node_exporter/releases/download/v1.8.2/node_exporter-1.8.2.linux-amd64.tar.gz
    sha256: 6809dd0b3ec45fd6e992c19071d6b5253aed3ead7bf0686885a51d85c6643c66
actions:
  - do: write_template
    template: probe.conf
    dest: /etc/probe.conf
` + modeLine
	return fstest.MapFS{"roles/mode-probe.yaml": &fstest.MapFile{Data: []byte(yaml)}}
}

func TestWriteTemplateModeIsValidatedAgainstAClosedSet(t *testing.T) {
	for _, line := range []string{"", "    mode: \"0644\"\n", "    mode: \"0640\"\n", "    mode: \"0600\"\n"} {
		if _, err := catalog.Load(roleWithTemplateMode(line)); err != nil {
			t.Errorf("mode line %q rejected: %v", strings.TrimSpace(line), err)
		}
	}
	for _, line := range []string{"    mode: \"0777\"\n", "    mode: \"0755\"\n", "    mode: \"644\"\n", "    mode: \"rw-r--r--\"\n"} {
		if _, err := catalog.Load(roleWithTemplateMode(line)); err == nil {
			t.Errorf("mode line %q must be rejected for write_template", strings.TrimSpace(line))
		}
	}
}
