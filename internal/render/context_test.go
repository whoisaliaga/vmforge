package render_test

import (
	"strings"
	"testing"
	"testing/fstest"

	"github.com/whoisaliaga/vmforge/internal/catalog"
	"github.com/whoisaliaga/vmforge/internal/render"
	"github.com/whoisaliaga/vmforge/internal/topology"
)

func templateContextRole() catalog.Role {
	return catalog.Role{
		Role:    "scrape-conf",
		Version: 1,
		Tier:    catalog.TierCurated,
		Summary: "render context test",
		Params: map[string]catalog.Param{
			"label": {Type: "string", Pattern: "^[a-z]+$", Default: "edge"},
		},
		Actions: []catalog.Action{
			{Do: "write_template", Template: "node.tmpl", Dest: "/etc/node.conf", Mode: "0600"},
		},
		Secrets: []catalog.Secret{{Name: "shared_token", Bytes: 32}},
	}
}

func TestFromRoleRendersTemplateContext(t *testing.T) {
	role := templateContextRole()
	resolved, err := role.Resolve(nil)
	if err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}
	templates := fstest.MapFS{
		"node.tmpl": &fstest.MapFile{Data: []byte(
			"label={{ .Params.label }}\n" +
				"self={{ .Self.Name }}@{{ .Self.IP }}/{{ index .Self.IPs \"lab\" }}\n" +
				"{{ range .Peers }}peer={{ .Name }}@{{ .IP }}\n{{ end }}" +
				"{{ range index .Providers \"metrics-endpoint\" }}provider={{ .Name }}@{{ .IP }}:{{ .Port }}/{{ .Proto }}\n{{ end }}" +
				"secret={{ index .Secrets \"shared_token\" }}\n",
		)},
	}
	ctx := topology.TemplateContext{
		Params: map[string]any{"label": "edge"},
		Self: topology.TemplateSelf{
			Name: "hub",
			IPs:  map[string]string{"lab": "10.10.0.10"},
			IP:   "10.10.0.10",
		},
		Peers: []topology.TemplateNode{{Name: "peer", IP: "10.10.0.11"}},
		Providers: map[string][]topology.TemplateProvider{
			"metrics-endpoint": {{Name: "prov", IP: "10.20.0.10", Port: 9100, Proto: "tcp"}},
		},
		Secrets: map[string]string{"shared_token": "deadbeef"},
	}
	artifacts, err := render.FromRole(resolved, templates, ctx)
	if err != nil {
		t.Fatalf("FromRole() error = %v", err)
	}
	if len(artifacts.Files) != 1 {
		t.Fatalf("files = %#v, want one rendered template", artifacts.Files)
	}
	want := "label=edge\n" +
		"self=hub@10.10.0.10/10.10.0.10\n" +
		"peer=peer@10.10.0.11\n" +
		"provider=prov@10.20.0.10:9100/tcp\n" +
		"secret=deadbeef\n"
	if got := string(artifacts.Files[0].Content); got != want {
		t.Fatalf("rendered content =\n%s\nwant:\n%s", got, want)
	}
}

func TestFromRoleTemplateOutsideContextFailsNamingRoleTemplateField(t *testing.T) {
	role := templateContextRole()
	resolved, err := role.Resolve(nil)
	if err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}
	tests := []struct {
		name      string
		source    string
		wantField string
	}{
		{name: "top level", source: "value={{ .Outside }}\n", wantField: "Outside"},
		{name: "nested param", source: "value={{ .Params.missing }}\n", wantField: "missing"},
		{name: "self field", source: "value={{ .Self.Nope }}\n", wantField: "Nope"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			templates := fstest.MapFS{"node.tmpl": &fstest.MapFile{Data: []byte(tt.source)}}
			ctx := topology.TemplateContext{
				Params:    map[string]any{"label": "edge"},
				Providers: map[string][]topology.TemplateProvider{},
				Secrets:   map[string]string{"shared_token": "super-secret"},
			}
			_, err := render.FromRole(resolved, templates, ctx)
			if err == nil {
				t.Fatal("FromRole() accepted a template field outside the context")
			}
			for _, fragment := range []string{"scrape-conf", "node.tmpl", tt.wantField} {
				if !strings.Contains(err.Error(), fragment) {
					t.Errorf("FromRole() error = %v, want fragment %q", err, fragment)
				}
			}
			if strings.Contains(err.Error(), "super-secret") {
				t.Errorf("FromRole() error leaked a secret value: %v", err)
			}
		})
	}
}
