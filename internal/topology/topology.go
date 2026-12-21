// Package topology defines multi-VM topologies, validates them against the
// role catalog, and expands them into concrete nodes with addresses and MACs.
package topology

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/whoisaliaga/vmforge/internal/catalog"
	"github.com/whoisaliaga/vmforge/internal/spec"
)

const (
	defaultNodeCount = 1
	maxNodeCount     = 16
	dnsLabelMessage  = "must match ^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$"
)

// Resources is the per-node resource request shared with v1 specs.
type Resources = spec.Resources

// Topology is a declarative multi-VM deployment.
type Topology struct {
	Name     string    `yaml:"name" json:"name"`
	Nodes    []Node    `yaml:"nodes" json:"nodes"`
	Networks []Network `yaml:"networks" json:"networks"`
}

// RoleRef is one role declared in a node's roles list.
type RoleRef struct {
	Name   string         `yaml:"name" json:"name"`
	Params map[string]any `yaml:"params,omitempty" json:"params,omitempty"`
}

// Node requests one or several roles, optionally replicated count times.
// A node uses either the role+params shorthand or the roles list, never both.
type Node struct {
	Name      string         `yaml:"name" json:"name"`
	Role      string         `yaml:"role" json:"role,omitempty"`
	Params    map[string]any `yaml:"params,omitempty" json:"params,omitempty"`
	Roles     []RoleRef      `yaml:"roles,omitempty" json:"roles,omitempty"`
	Count     int            `yaml:"count,omitempty" json:"count,omitempty"`
	Resources Resources      `yaml:"resources" json:"resources"`
	Networks  []string       `yaml:"networks,omitempty" json:"networks,omitempty"`
}

// Network declares one isolated virtual network.
type Network struct {
	Name string `yaml:"name" json:"name"`
	Kind string `yaml:"kind" json:"kind"`
	CIDR string `yaml:"cidr" json:"cidr"`
}

// Attachment is one expanded node NIC on a virtual network.
type Attachment struct {
	Network string `yaml:"network" json:"network"`
	CIDR    string `yaml:"cidr" json:"cidr"`
	IP      string `yaml:"ip" json:"ip"`
	MAC     string `yaml:"mac" json:"mac"`
}

// ExpandedNode is one concrete node produced from a Topology. Role and Params
// keep the first role for compatibility with single-role consumers; Roles
// carries every ordered role name and RoleParams its resolved parameters.
type ExpandedNode struct {
	Name       string                    `yaml:"name" json:"name"`
	Role       string                    `yaml:"role" json:"role"`
	Params     map[string]any            `yaml:"params,omitempty" json:"params,omitempty"`
	Roles      []string                  `yaml:"roles,omitempty" json:"roles,omitempty"`
	RoleParams map[string]map[string]any `yaml:"role_params,omitempty" json:"role_params,omitempty"`
	Resources  Resources                 `yaml:"resources" json:"resources"`
	Networks   []Attachment              `yaml:"networks,omitempty" json:"networks,omitempty"`
	Provides   []string                  `yaml:"provides,omitempty" json:"provides,omitempty"`
	Requires   []string                  `yaml:"requires,omitempty" json:"requires,omitempty"`
}

// RoleNames returns the ordered role names of an expanded node, falling back
// to the compatibility Role field for manifests written before multi-role nodes.
func (n ExpandedNode) RoleNames() []string {
	if len(n.Roles) > 0 {
		return append([]string(nil), n.Roles...)
	}
	if n.Role != "" {
		return []string{n.Role}
	}
	return nil
}

// RoleParamsFor returns the resolved parameters of the named role.
func (n ExpandedNode) RoleParamsFor(roleName string) map[string]any {
	if params, ok := n.RoleParams[roleName]; ok {
		return copyParams(params)
	}
	names := n.RoleNames()
	if len(names) == 1 && names[0] == roleName {
		return copyParams(n.Params)
	}
	return nil
}

// Link is one capability connection from a requiring node to a provider node.
type Link struct {
	From       string `json:"from"`
	To         string `json:"to"`
	Capability string `json:"capability"`
	Proto      string `json:"proto"`
	Port       int    `json:"port"`
	ToIP       string `json:"to_ip"`
}

// LooksLikeTopology reports whether data is a mapping whose top level has a
// "nodes" key. A v1 VMSpec never has one, so callers can route both formats.
func LooksLikeTopology(data []byte) bool {
	var document yaml.Node
	if err := yaml.Unmarshal(data, &document); err != nil {
		return false
	}
	if document.Kind == 0 || len(document.Content) == 0 {
		return false
	}
	root := document.Content[0]
	if root.Kind != yaml.MappingNode {
		return false
	}
	for i := 0; i+1 < len(root.Content); i += 2 {
		if root.Content[i].Value == "nodes" {
			return true
		}
	}
	return false
}

// Parse decodes exactly one YAML or JSON document and rejects unknown fields.
func Parse(data []byte) (Topology, []spec.ValidationError) {
	var parsed Topology
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)

	if err := decoder.Decode(&parsed); err != nil {
		if err == io.EOF {
			return Topology{}, []spec.ValidationError{{Field: "$", Message: "document is empty"}}
		}
		return Topology{}, []spec.ValidationError{{Field: "$", Message: err.Error()}}
	}

	var extra any
	err := decoder.Decode(&extra)
	switch {
	case err == nil:
		return Topology{}, []spec.ValidationError{{Field: "$", Message: "only one YAML or JSON document is allowed"}}
	case err != io.EOF:
		return Topology{}, []spec.ValidationError{{Field: "$", Message: err.Error()}}
	}
	return parsed, nil
}

// Validate checks every topology invariant against the role catalog.
func Validate(t Topology, c *catalog.Catalog) []spec.ValidationError {
	var errs []spec.ValidationError
	add := func(field, message string) {
		errs = append(errs, spec.ValidationError{Field: field, Message: message})
	}

	if t.Name == "" {
		add("name", "name is required")
	} else if !spec.ValidDNSLabel(t.Name) {
		add("name", dnsLabelMessage)
	}

	roles := make([]catalog.Role, len(t.Nodes))
	roleOK := make([]bool, len(t.Nodes))
	baseNames := make(map[string]int, len(t.Nodes))
	expandedNamesSeen := make(map[string]int, len(t.Nodes))

	for i, node := range t.Nodes {
		prefix := fmt.Sprintf("nodes[%d]", i)
		if node.Name == "" {
			add(prefix+".name", "name is required")
		} else if !spec.ValidDNSLabel(node.Name) {
			add(prefix+".name", dnsLabelMessage)
		}
		if node.Name != "" {
			if previous, exists := baseNames[node.Name]; exists {
				add(prefix+".name", fmt.Sprintf("must not be duplicated (also nodes[%d])", previous))
			} else {
				baseNames[node.Name] = i
			}
		}

		count := effectiveCount(node.Count)
		countValid := true
		if node.Count < 0 {
			add(prefix+".count", "must be at least 1")
			countValid = false
		}
		if node.Count > maxNodeCount {
			add(prefix+".count", fmt.Sprintf("must be at most %d", maxNodeCount))
			countValid = false
		}
		if node.Name != "" && countValid {
			for _, expanded := range expandedNodeNames(node.Name, count) {
				if !spec.ValidDNSLabel(expanded) {
					add(prefix+".name", fmt.Sprintf("expanded node name %q %s", expanded, dnsLabelMessage))
					break
				}
				if previous, exists := expandedNamesSeen[expanded]; exists && previous != i {
					if t.Nodes[previous].Name != node.Name {
						add(prefix+".name", fmt.Sprintf("expanded node name %q collides with nodes[%d]", expanded, previous))
					}
				} else if !exists {
					expandedNamesSeen[expanded] = i
				}
			}
		}

		if node.Resources.CPUs < 1 {
			add(prefix+".resources.cpus", "must be at least 1")
		}
		if node.Resources.MemoryMB < 256 {
			add(prefix+".resources.memory_mb", "must be at least 256 MB")
		}
		if node.Resources.DiskGB < 2 {
			add(prefix+".resources.disk_gb", "must be at least 2 GB")
		}

		hasRole := node.Role != ""
		hasRoles := len(node.Roles) > 0
		var resolvedRoles []catalog.ResolvedRole
		resolveOK := true
		switch {
		case hasRole && hasRoles:
			add(prefix+".role", "must not be set together with roles")
			resolveOK = false
		case !hasRole && !hasRoles:
			add(prefix+".role", "is required (set role or roles)")
			resolveOK = false
		case hasRole:
			role, ok := c.Get(node.Role)
			if !ok {
				add(prefix+".role", fmt.Sprintf("unknown role %q", node.Role))
				resolveOK = false
			} else if resolved, err := role.Resolve(node.Params); err != nil {
				appendResolveErrors(add, prefix, err)
				resolveOK = false
			} else {
				resolvedRoles = append(resolvedRoles, resolved)
			}
		default:
			seenRoles := make(map[string]int, len(node.Roles))
			for j, ref := range node.Roles {
				refPrefix := fmt.Sprintf("%s.roles[%d]", prefix, j)
				if ref.Name == "" {
					add(refPrefix+".name", "name is required")
					resolveOK = false
					continue
				}
				if previous, exists := seenRoles[ref.Name]; exists {
					add(refPrefix+".name", fmt.Sprintf("must not be duplicated (also roles[%d])", previous))
					resolveOK = false
					continue
				}
				seenRoles[ref.Name] = j
				role, ok := c.Get(ref.Name)
				if !ok {
					add(refPrefix+".name", fmt.Sprintf("unknown role %q", ref.Name))
					resolveOK = false
					continue
				}
				resolved, err := role.Resolve(ref.Params)
				if err != nil {
					appendResolveErrors(add, refPrefix, err)
					resolveOK = false
					continue
				}
				resolvedRoles = append(resolvedRoles, resolved)
			}
		}
		if resolveOK && len(resolvedRoles) > 0 {
			merged, err := catalog.MergeRoles(resolvedRoles)
			if err != nil {
				field := prefix + ".role"
				if len(node.Roles) > 0 {
					field = prefix + ".roles"
				}
				add(field, err.Error())
			} else {
				roles[i] = merged.Role
				roleOK[i] = true
			}
		}
	}

	networkNames := make(map[string]struct{}, len(t.Networks))
	for i, network := range t.Networks {
		prefix := fmt.Sprintf("networks[%d]", i)
		if network.Name == "" {
			add(prefix+".name", "name is required")
		} else if _, exists := networkNames[network.Name]; exists {
			add(prefix+".name", "must not be duplicated")
		} else {
			networkNames[network.Name] = struct{}{}
		}
		if network.Kind != "isolated" {
			add(prefix+".kind", "must be isolated")
		}
		if _, _, err := parseIPv4CIDR(network.CIDR); err != nil {
			add(prefix+".cidr", err.Error())
		}
	}

	for i, node := range t.Nodes {
		prefix := fmt.Sprintf("nodes[%d]", i)
		seen := make(map[string]struct{}, len(node.Networks))
		for j, networkName := range node.Networks {
			field := fmt.Sprintf("%s.networks[%d]", prefix, j)
			if _, exists := networkNames[networkName]; !exists {
				add(field, fmt.Sprintf("unknown network %q", networkName))
			}
			if _, exists := seen[networkName]; exists {
				add(field, "must not be duplicated")
			} else {
				seen[networkName] = struct{}{}
			}
		}
	}

	providedCapabilities := make(map[string]struct{})
	for i := range t.Nodes {
		if !roleOK[i] {
			continue
		}
		for _, provided := range roles[i].Provides {
			providedCapabilities[provided.Name] = struct{}{}
		}
	}
	for i, node := range t.Nodes {
		if !roleOK[i] {
			continue
		}
		for _, capability := range roles[i].Requires {
			if _, provided := providedCapabilities[capability]; !provided {
				add(fmt.Sprintf("nodes[%d].requires", i), fmt.Sprintf("node %q requires capability %q, but no node provides it", node.Name, capability))
				continue
			}
			anyProvider := false
			shared := false
			for j := range t.Nodes {
				if j == i || !roleOK[j] || !roleProvides(roles[j], capability) {
					continue
				}
				anyProvider = true
				if nodesShareNetwork(node, t.Nodes[j]) {
					shared = true
					break
				}
			}
			if !shared && (anyProvider || roleProvides(roles[i], capability)) {
				add(fmt.Sprintf("nodes[%d].requires", i), fmt.Sprintf("node %q requires capability %q, but shares no network with any provider (missing shared network)", node.Name, capability))
			}
		}
	}

	if cycle := detectCycle(t.Nodes, roles, roleOK); len(cycle) > 0 {
		names := make([]string, len(cycle))
		for i, index := range cycle {
			names[i] = t.Nodes[index].Name
		}
		add("nodes", "dependency cycle: "+strings.Join(names, " -> "))
	}

	return errs
}

func effectiveCount(count int) int {
	if count <= 0 {
		return defaultNodeCount
	}
	return count
}

func expandedNodeNames(base string, count int) []string {
	if count <= 1 {
		return []string{base}
	}
	names := make([]string, count)
	for i := 0; i < count; i++ {
		names[i] = fmt.Sprintf("%s-%d", base, i+1)
	}
	return names
}

func appendResolveErrors(add func(string, string), prefix string, err error) {
	var validationErrors catalog.ValidationErrors
	if errors.As(err, &validationErrors) {
		for _, item := range validationErrors {
			add(prefix+"."+item.Field, item.Message)
		}
		return
	}
	add(prefix+".params", err.Error())
}

func parseIPv4CIDR(cidr string) (*net.IPNet, int, error) {
	if cidr == "" {
		return nil, 0, fmt.Errorf("must be a valid CIDR")
	}
	ip, network, err := net.ParseCIDR(cidr)
	if err != nil {
		return nil, 0, fmt.Errorf("must be a valid CIDR")
	}
	if ip.To4() == nil {
		return nil, 0, fmt.Errorf("must be an IPv4 CIDR")
	}
	ones, bits := network.Mask.Size()
	if bits != 32 || ones < 16 || ones > 28 {
		// Static IPs start at base+10, so a /29 (8 addresses) could never hold one.
		return nil, 0, fmt.Errorf("prefix must be between /16 and /28")
	}
	return network, ones, nil
}

func detectCycle(nodes []Node, roles []catalog.Role, roleOK []bool) []int {
	dependencies := make([][]int, len(nodes))
	for i := range nodes {
		if !roleOK[i] {
			continue
		}
		seen := make(map[int]struct{})
		for _, capability := range roles[i].Requires {
			for j := range nodes {
				if j == i || !roleOK[j] || !roleProvides(roles[j], capability) {
					continue
				}
				if _, exists := seen[j]; exists {
					continue
				}
				seen[j] = struct{}{}
				dependencies[i] = append(dependencies[i], j)
			}
		}
	}

	state := make([]int, len(nodes))
	var stack []int
	var cycle []int
	var visit func(int) bool
	visit = func(i int) bool {
		state[i] = 1
		stack = append(stack, i)
		for _, dependency := range dependencies[i] {
			switch state[dependency] {
			case 0:
				if visit(dependency) {
					return true
				}
			case 1:
				start := 0
				for k, item := range stack {
					if item == dependency {
						start = k
						break
					}
				}
				cycle = append([]int(nil), stack[start:]...)
				cycle = append(cycle, dependency)
				return true
			}
		}
		stack = stack[:len(stack)-1]
		state[i] = 2
		return false
	}
	for i := range nodes {
		if state[i] == 0 && visit(i) {
			break
		}
	}
	return cycle
}

func roleProvides(role catalog.Role, capability string) bool {
	_, ok := roleProvide(role, capability)
	return ok
}

func roleProvide(role catalog.Role, capability string) (catalog.Provide, bool) {
	for _, provided := range role.Provides {
		if provided.Name == capability {
			return provided, true
		}
	}
	return catalog.Provide{}, false
}

func roleExpose(role catalog.Role, name string) (catalog.Expose, bool) {
	for _, exposed := range role.Expose {
		if exposed.Name == name {
			return exposed, true
		}
	}
	return catalog.Expose{}, false
}

func roleProvideNames(provides []catalog.Provide) []string {
	if len(provides) == 0 {
		return nil
	}
	names := make([]string, len(provides))
	for i, provided := range provides {
		names[i] = provided.Name
	}
	return names
}

func nodesShareNetwork(a, b Node) bool {
	for _, left := range a.Networks {
		for _, right := range b.Networks {
			if left == right {
				return true
			}
		}
	}
	return false
}

type networkState struct {
	cidr      string
	network   *net.IPNet
	nextIndex int
}

func (s *networkState) allocate() (net.IP, error) {
	base := s.network.IP.To4()
	if base == nil {
		return nil, fmt.Errorf("CIDR %s is not IPv4", s.cidr)
	}
	baseValue := binary.BigEndian.Uint32(base)
	ones, bits := s.network.Mask.Size()
	size := uint64(1) << uint(bits-ones)
	offset := uint64(10 + s.nextIndex)
	if offset >= size-1 {
		return nil, fmt.Errorf("address space exhausted after %d attachments", s.nextIndex)
	}
	address := baseValue + uint32(offset)
	ip := net.IP{byte(address >> 24), byte(address >> 16), byte(address >> 8), byte(address)}
	if !s.network.Contains(ip) {
		return nil, fmt.Errorf("address %s is outside CIDR %s", ip.String(), s.cidr)
	}
	s.nextIndex++
	return ip, nil
}

// Expand turns a validated topology into concrete nodes in deterministic order.
//
// Per-network addresses start at the network base address + 10 (.10) and
// increment by one for each attachment in expanded node order.
//
// NIC MAC addresses are 52:54:00:aa:XX:YY, where 0xaa is a fixed byte and XX:YY
// are the 16-bit big-endian global attachment index (0-based) across the
// expanded topology. The management NIC keeps 52:54:00:12:34:56 (ADR-0021) and
// is not represented here.
func Expand(t Topology, c *catalog.Catalog) ([]ExpandedNode, error) {
	if errs := Validate(t, c); len(errs) > 0 {
		return nil, fmt.Errorf("invalid topology: %v", errs)
	}

	networks := make(map[string]*networkState, len(t.Networks))
	for _, network := range t.Networks {
		parsed, _, err := parseIPv4CIDR(network.CIDR)
		if err != nil {
			return nil, fmt.Errorf("network %q: %w", network.Name, err)
		}
		networks[network.Name] = &networkState{cidr: network.CIDR, network: parsed}
	}

	var expanded []ExpandedNode
	attachmentIndex := 0
	for _, node := range t.Nodes {
		resolvedRoles, err := resolveTopologyNodeRoles(node, c)
		if err != nil {
			return nil, fmt.Errorf("node %q: %w", node.Name, err)
		}
		merged, err := catalog.MergeRoles(resolvedRoles)
		if err != nil {
			return nil, fmt.Errorf("node %q: %w", node.Name, err)
		}
		roleNames := make([]string, len(resolvedRoles))
		for i, resolved := range resolvedRoles {
			roleNames[i] = resolved.Role.Role
		}
		count := effectiveCount(node.Count)
		for _, name := range expandedNodeNames(node.Name, count) {
			out := ExpandedNode{
				Name:      name,
				Role:      roleNames[0],
				Params:    copyParams(resolvedRoles[0].Params),
				Roles:     append([]string(nil), roleNames...),
				Resources: node.Resources,
				Provides:  roleProvideNames(merged.Role.Provides),
				Requires:  append([]string(nil), merged.Role.Requires...),
			}
			if len(resolvedRoles) > 1 {
				out.RoleParams = make(map[string]map[string]any, len(resolvedRoles))
				for _, resolved := range resolvedRoles {
					out.RoleParams[resolved.Role.Role] = copyParams(resolved.Params)
				}
			}
			for _, networkName := range node.Networks {
				state := networks[networkName]
				ip, allocateErr := state.allocate()
				if allocateErr != nil {
					return nil, fmt.Errorf("network %q cannot hold node %q: %w", networkName, name, allocateErr)
				}
				if attachmentIndex > 0xffff {
					return nil, fmt.Errorf("too many network attachments for MAC allocation")
				}
				mac := fmt.Sprintf("52:54:00:aa:%02x:%02x", attachmentIndex>>8, attachmentIndex&0xff)
				out.Networks = append(out.Networks, Attachment{
					Network: networkName,
					CIDR:    state.cidr,
					IP:      ip.String(),
					MAC:     mac,
				})
				attachmentIndex++
			}
			expanded = append(expanded, out)
		}
	}
	return expanded, nil
}

func nodeRoleRefs(node Node) []RoleRef {
	if len(node.Roles) > 0 {
		refs := make([]RoleRef, len(node.Roles))
		for i, ref := range node.Roles {
			refs[i] = RoleRef{Name: ref.Name, Params: ref.Params}
		}
		return refs
	}
	if node.Role != "" {
		return []RoleRef{{Name: node.Role, Params: node.Params}}
	}
	return nil
}

func resolveTopologyNodeRoles(node Node, c *catalog.Catalog) ([]catalog.ResolvedRole, error) {
	refs := nodeRoleRefs(node)
	if len(refs) == 0 {
		return nil, fmt.Errorf("role is required (set role or roles)")
	}
	resolved := make([]catalog.ResolvedRole, 0, len(refs))
	for _, ref := range refs {
		role, ok := c.Get(ref.Name)
		if !ok {
			return nil, fmt.Errorf("unknown role %q", ref.Name)
		}
		item, err := role.Resolve(ref.Params)
		if err != nil {
			return nil, err
		}
		resolved = append(resolved, item)
	}
	return resolved, nil
}

// ResolveNodeRoles resolves every role of an expanded node in declaration order.
func ResolveNodeRoles(node ExpandedNode, c *catalog.Catalog) ([]catalog.ResolvedRole, error) {
	if c == nil {
		return nil, fmt.Errorf("topology: catalog is required")
	}
	names := node.RoleNames()
	if len(names) == 0 {
		return nil, fmt.Errorf("topology: node %q has no roles", node.Name)
	}
	resolved := make([]catalog.ResolvedRole, 0, len(names))
	for _, name := range names {
		role, ok := c.Get(name)
		if !ok {
			return nil, fmt.Errorf("topology: node %q has unknown role %q", node.Name, name)
		}
		item, err := role.Resolve(node.RoleParamsFor(name))
		if err != nil {
			return nil, fmt.Errorf("topology: node %q role %q: %w", node.Name, name, err)
		}
		resolved = append(resolved, item)
	}
	return resolved, nil
}

func mergedRoleForNode(node ExpandedNode, c *catalog.Catalog) (catalog.ResolvedRole, error) {
	resolved, err := ResolveNodeRoles(node, c)
	if err != nil {
		return catalog.ResolvedRole{}, err
	}
	merged, err := catalog.MergeRoles(resolved)
	if err != nil {
		return catalog.ResolvedRole{}, fmt.Errorf("topology: node %q: %w", node.Name, err)
	}
	return merged, nil
}

func copyParams(params map[string]any) map[string]any {
	copied := make(map[string]any, len(params))
	for name, value := range params {
		copied[name] = value
	}
	return copied
}

// BootOrder groups expanded nodes into dependency waves. Nodes in the same wave
// have no dependency between them and may boot in parallel.
func BootOrder(nodes []ExpandedNode) [][]ExpandedNode {
	total := len(nodes)
	if total == 0 {
		return nil
	}

	indegree := make([]int, total)
	dependents := make([][]int, total)
	for consumer := 0; consumer < total; consumer++ {
		seenProvider := make(map[int]struct{})
		for _, capability := range nodes[consumer].Requires {
			for provider := 0; provider < total; provider++ {
				if provider == consumer || !containsString(nodes[provider].Provides, capability) {
					continue
				}
				if _, exists := seenProvider[provider]; exists {
					continue
				}
				seenProvider[provider] = struct{}{}
				dependents[provider] = append(dependents[provider], consumer)
				indegree[consumer]++
			}
		}
	}

	placed := make([]bool, total)
	remaining := total
	var waves [][]ExpandedNode
	for remaining > 0 {
		var waveIndexes []int
		for i := 0; i < total; i++ {
			if !placed[i] && indegree[i] == 0 {
				waveIndexes = append(waveIndexes, i)
			}
		}
		if len(waveIndexes) == 0 {
			// Invalid cyclic input: preserve every node in a final deterministic wave.
			var wave []ExpandedNode
			for i := 0; i < total; i++ {
				if !placed[i] {
					wave = append(wave, nodes[i])
					placed[i] = true
					remaining--
				}
			}
			if len(wave) > 0 {
				waves = append(waves, wave)
			}
			break
		}

		wave := make([]ExpandedNode, 0, len(waveIndexes))
		for _, index := range waveIndexes {
			placed[index] = true
			remaining--
			wave = append(wave, nodes[index])
		}
		for _, index := range waveIndexes {
			for _, dependent := range dependents[index] {
				if !placed[dependent] {
					indegree[dependent]--
				}
			}
		}
		waves = append(waves, wave)
	}
	return waves
}

// Links derives one link for every requiring node and every other node whose
// role provides the required capability. Links are ordered by requirer
// expansion order, then capability name, then provider order. ToIP is the
// provider's address on the first network shared with the requirer, following
// the requirer's attachment order.
func Links(nodes []ExpandedNode, c *catalog.Catalog) ([]Link, error) {
	if c == nil {
		return nil, fmt.Errorf("topology: catalog is required")
	}
	merged := make([]catalog.ResolvedRole, len(nodes))
	for i, node := range nodes {
		item, err := mergedRoleForNode(node, c)
		if err != nil {
			return nil, err
		}
		merged[i] = item
	}
	links := make([]Link, 0)
	for i, requirer := range nodes {
		capabilities := append([]string(nil), merged[i].Role.Requires...)
		sort.Strings(capabilities)
		seenCapability := make(map[string]struct{}, len(capabilities))
		for _, capability := range capabilities {
			if _, seen := seenCapability[capability]; seen {
				continue
			}
			seenCapability[capability] = struct{}{}
			for j, provider := range nodes {
				if i == j {
					continue
				}
				provided, ok := roleProvide(merged[j].Role, capability)
				if !ok {
					continue
				}
				exposed, ok := roleExpose(merged[j].Role, provided.Via)
				if !ok {
					return nil, fmt.Errorf("topology: node %q role %q provides %q via unknown expose %q", provider.Name, merged[j].Role.Role, capability, provided.Via)
				}
				toIP, ok := sharedIP(requirer, provider)
				if !ok {
					return nil, fmt.Errorf("topology: link %q -> %q for capability %q has no shared network", requirer.Name, provider.Name, capability)
				}
				links = append(links, Link{
					From:       requirer.Name,
					To:         provider.Name,
					Capability: capability,
					Proto:      exposed.Proto,
					Port:       exposed.Port,
					ToIP:       toIP,
				})
			}
		}
	}
	return links, nil
}

func sharedIP(requirer, provider ExpandedNode) (string, bool) {
	for _, wanted := range requirer.Networks {
		for _, candidate := range provider.Networks {
			if candidate.Network == wanted.Network {
				return candidate.IP, true
			}
		}
	}
	return "", false
}

func containsString(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}
