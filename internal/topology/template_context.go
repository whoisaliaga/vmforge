package topology

import "github.com/whoisaliaga/vmforge/internal/catalog"

// TemplateSelf describes the node a role template is rendered for.
type TemplateSelf struct {
	Name string
	IPs  map[string]string
	IP   string
}

// TemplateNode is one peer node in a role template context.
type TemplateNode struct {
	Name string
	IP   string
}

// TemplateProvider is one provider endpoint of a capability a role requires.
type TemplateProvider struct {
	Name  string
	IP    string
	Port  int
	Proto string
}

// TemplateContext is the complete data available to a role template. Templates
// never receive anything outside this context.
type TemplateContext struct {
	Params    map[string]any
	Self      TemplateSelf
	Peers     []TemplateNode
	Providers map[string][]TemplateProvider
	Secrets   map[string]string
}

// BuildTemplateContext derives the template context of one role of a node from
// the expanded topology, the capability links, and the build-time secrets. It
// is pure and deterministic.
func BuildTemplateContext(node ExpandedNode, resolved catalog.ResolvedRole, nodes []ExpandedNode, links []Link, secrets map[string]string) TemplateContext {
	roleName := resolved.Role.Role
	ips := make(map[string]string, len(node.Networks))
	for _, attachment := range node.Networks {
		ips[attachment.Network] = attachment.IP
	}
	selfIP := ""
	if len(node.Networks) > 0 {
		selfIP = node.Networks[0].IP
	}
	context := TemplateContext{
		Params: copyParams(resolved.Params),
		Self: TemplateSelf{
			Name: node.Name,
			IPs:  ips,
			IP:   selfIP,
		},
		Providers: make(map[string][]TemplateProvider, len(resolved.Role.Requires)),
		Secrets:   make(map[string]string, len(resolved.Role.Secrets)),
	}
	required := make(map[string]struct{}, len(resolved.Role.Requires))
	for _, capability := range resolved.Role.Requires {
		if _, exists := required[capability]; exists {
			continue
		}
		required[capability] = struct{}{}
		context.Providers[capability] = []TemplateProvider{}
	}
	for _, link := range links {
		if link.From != node.Name {
			continue
		}
		if _, exists := required[link.Capability]; !exists {
			continue
		}
		context.Providers[link.Capability] = append(context.Providers[link.Capability], TemplateProvider{
			Name:  link.To,
			IP:    link.ToIP,
			Port:  link.Port,
			Proto: link.Proto,
		})
	}
	for _, other := range nodes {
		if other.Name == node.Name {
			continue
		}
		if !containsString(other.RoleNames(), roleName) {
			continue
		}
		peerIP := ""
		if len(other.Networks) > 0 {
			peerIP = other.Networks[0].IP
		}
		context.Peers = append(context.Peers, TemplateNode{Name: other.Name, IP: peerIP})
	}
	for _, secret := range resolved.Role.Secrets {
		context.Secrets[secret.Name] = secrets[secret.Name]
	}
	return context
}
