package verify

import (
	"context"
	"errors"
	"fmt"
	"net"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/whoisaliaga/vmforge/internal/catalog"
	"github.com/whoisaliaga/vmforge/internal/spec"
	"github.com/whoisaliaga/vmforge/internal/topology"
	"golang.org/x/crypto/ssh"
)

var (
	roleUnitPattern     = regexp.MustCompile(`^[a-z0-9][a-z0-9@._-]{0,99}\.service$`)
	roleHTTPPathPattern = regexp.MustCompile(`^/[A-Za-z0-9._~/%+-]*$`)
	roleFilePathPattern = regexp.MustCompile(`^/[A-Za-z0-9._/+-]{1,200}$`)
	roleSHA256Pattern   = regexp.MustCompile(`^[0-9a-f]{64}$`)
	nodeNICNamePattern  = regexp.MustCompile(`^[a-z][a-z0-9]{0,14}$`)
)

// NICExpect declares one topology NIC of a node and the static CIDR address it
// must hold.
type NICExpect struct {
	Name    string
	Address string
}

// NodeInput is one expanded node presented to topology verification. Spec is
// the node's effective VMSpec, Roles are its resolved roles in declaration
// order, and Role keeps a single-role compatibility field; both may be zero for
// a role-less node.
type NodeInput struct {
	Name  string
	Spec  spec.VMSpec
	Role  catalog.ResolvedRole
	Roles []catalog.ResolvedRole
	NICs  []NICExpect
}

func (n NodeInput) resolvedRoles() []catalog.ResolvedRole {
	if len(n.Roles) > 0 {
		return n.Roles
	}
	if n.Role.Role.Role != "" {
		return []catalog.ResolvedRole{n.Role}
	}
	return nil
}

// EvaluateTopology observes every node with its own Prober and evaluates the
// v1 node checks (prefixed with the node name), the node's role checks, and
// finally the cross-node reachability checks.
func EvaluateTopology(ctx context.Context, nodes []NodeInput, probers map[string]Prober, links []topology.Link, baseline []Listener) ([]Check, error) {
	if err := validateTopologyInput(nodes, probers, links); err != nil {
		return nil, err
	}

	checks := make([]Check, 0)
	for _, node := range nodes {
		prober := probers[node.Name]
		obs, err := Observe(ctx, node.Spec, prober)
		if err != nil {
			return nil, fmt.Errorf("node %q: %w", node.Name, err)
		}
		nodeChecks := Evaluate(node.Spec, obs, baseline)
		for i := range nodeChecks {
			nodeChecks[i].ID = node.Name + "/" + nodeChecks[i].ID
		}
		checks = append(checks, nodeChecks...)

		for _, role := range node.resolvedRoles() {
			if role.Role.Role == "" {
				continue
			}
			roleChecks, err := evaluateRoleChecks(ctx, node, role, obs, prober)
			if err != nil {
				return nil, err
			}
			checks = append(checks, roleChecks...)
		}
		checks = append(checks, evaluateNICChecks(node, obs)...)
	}

	reachChecks, err := evaluateReachChecks(ctx, links, probers)
	if err != nil {
		return nil, err
	}
	checks = append(checks, reachChecks...)
	return checks, nil
}

// VerifyTopology is the topology verification entry point; it has the same
// behavior as EvaluateTopology.
func VerifyTopology(ctx context.Context, nodes []NodeInput, probers map[string]Prober, links []topology.Link, baseline []Listener) ([]Check, error) {
	return EvaluateTopology(ctx, nodes, probers, links, baseline)
}

func validateTopologyInput(nodes []NodeInput, probers map[string]Prober, links []topology.Link) error {
	for _, node := range nodes {
		prober, ok := probers[node.Name]
		if !ok || prober == nil {
			return fmt.Errorf("node %q: prober is missing", node.Name)
		}
		if err := validateNodeNICs(node); err != nil {
			return err
		}
		for _, resolved := range node.resolvedRoles() {
			role := resolved.Role
			if role.Role == "" {
				continue
			}
			for i, check := range role.Checks {
				if err := validateRoleCheck(node.Name, role.Role, i, check); err != nil {
					return err
				}
			}
		}
	}
	for i, link := range links {
		if err := validateLink(i, link, probers); err != nil {
			return err
		}
	}
	return nil
}

func validateNodeNICs(node NodeInput) error {
	seen := make(map[string]struct{}, len(node.NICs))
	for i, nic := range node.NICs {
		prefix := fmt.Sprintf("node %q NICs[%d]", node.Name, i)
		if !nodeNICNamePattern.MatchString(nic.Name) {
			return fmt.Errorf("%s: name %q must match ^[a-z][a-z0-9]{0,14}$", prefix, nic.Name)
		}
		if _, exists := seen[nic.Name]; exists {
			return fmt.Errorf("%s: name %q must not be duplicated", prefix, nic.Name)
		}
		seen[nic.Name] = struct{}{}
		ip, network, err := net.ParseCIDR(nic.Address)
		if err != nil || ip.To4() == nil || network == nil || strings.Contains(nic.Address, ":") {
			return fmt.Errorf("%s: address %q must be an IPv4 CIDR", prefix, nic.Address)
		}
	}
	return nil
}

func evaluateNICChecks(node NodeInput, obs Observed) []Check {
	checks := make([]Check, 0, len(node.NICs))
	for _, nic := range node.NICs {
		state := obs.Interfaces[nic.Name]
		present := state.Exists || len(state.Addresses) > 0
		addresses := append([]string(nil), state.Addresses...)
		sort.Strings(addresses)
		observed := "interface does not exist"
		if present {
			if len(addresses) == 0 {
				observed = "no addresses"
			} else {
				observed = strings.Join(addresses, ", ")
			}
		}
		checks = append(checks, Check{
			ID:       node.Name + "/net." + nic.Name + ".addr",
			Kind:     "network",
			Expected: fmt.Sprintf("interface %s exists with address %s", nic.Name, nic.Address),
			Observed: observed,
			Passed:   present && hasAddress(state.Addresses, nic.Address),
		})
	}
	return checks
}

func validateRoleCheck(nodeName, roleName string, index int, check catalog.Check) error {
	prefix := fmt.Sprintf("node %q role %q checks[%d]", nodeName, roleName, index)
	switch check.Kind {
	case "systemd_active":
		if !roleUnitPattern.MatchString(check.Unit) {
			return fmt.Errorf("%s: unit %q must match ^[a-z0-9][a-z0-9@._-]{0,99}\\.service$", prefix, check.Unit)
		}
	case "tcp_listen":
		if check.Port < 1 || check.Port > 65535 {
			return fmt.Errorf("%s: port %d must be between 1 and 65535", prefix, check.Port)
		}
	case "http_get":
		if check.Port < 1 || check.Port > 65535 {
			return fmt.Errorf("%s: port %d must be between 1 and 65535", prefix, check.Port)
		}
		if check.Method != "" && check.Method != "GET" {
			return fmt.Errorf("%s: method %q must be GET", prefix, check.Method)
		}
		if check.Scheme != "" && check.Scheme != "http" && check.Scheme != "https" {
			return fmt.Errorf("%s: scheme %q must be http or https", prefix, check.Scheme)
		}
		if !roleHTTPPathPattern.MatchString(check.Path) {
			return fmt.Errorf("%s: path %q must match ^/[A-Za-z0-9._~%%/+-]*$", prefix, check.Path)
		}
		if len(check.Expect) == 0 {
			return fmt.Errorf("%s: at least one expected HTTP status is required", prefix)
		}
		for _, status := range check.Expect {
			if status < 100 || status > 599 {
				return fmt.Errorf("%s: expected HTTP status %d must be between 100 and 599", prefix, status)
			}
		}
	case "file_sha256":
		if !roleFilePathPattern.MatchString(check.Path) {
			return fmt.Errorf("%s: path %q must match ^/[A-Za-z0-9._/+-]{1,200}$", prefix, check.Path)
		}
		if strings.Contains(check.Path, "..") {
			return fmt.Errorf("%s: path %q must not contain ..", prefix, check.Path)
		}
		if !roleSHA256Pattern.MatchString(check.SHA256) {
			return fmt.Errorf("%s: sha256 must be 64 lowercase hex characters", prefix)
		}
	case "cluster_members":
		// Rejecting is safer than silently skipping: an unsupported check must
		// never disappear and let a topology report verified.
		return fmt.Errorf("%s: check kind %q is not supported yet", prefix, check.Kind)
	default:
		return fmt.Errorf("%s: unsupported check kind %q", prefix, check.Kind)
	}
	return nil
}

func validateLink(index int, link topology.Link, probers map[string]Prober) error {
	if link.From == "" {
		return fmt.Errorf("links[%d]: from is required", index)
	}
	if link.To == "" {
		return fmt.Errorf("links[%d]: to is required", index)
	}
	if link.Proto != "tcp" && link.Proto != "udp" {
		return fmt.Errorf("links[%d] (%s -> %s): proto %q must be tcp or udp", index, link.From, link.To, link.Proto)
	}
	if link.Port < 1 || link.Port > 65535 {
		return fmt.Errorf("links[%d] (%s -> %s): port %d must be between 1 and 65535", index, link.From, link.To, link.Port)
	}
	parsed := net.ParseIP(link.ToIP)
	if parsed == nil || parsed.To4() == nil || strings.Contains(link.ToIP, ":") {
		return fmt.Errorf("links[%d] (%s -> %s): ToIP %q must be an IPv4 address", index, link.From, link.To, link.ToIP)
	}
	prober, ok := probers[link.From]
	if !ok || prober == nil {
		return fmt.Errorf("node %q: prober is missing", link.From)
	}
	return nil
}

func evaluateRoleChecks(ctx context.Context, node NodeInput, resolved catalog.ResolvedRole, obs Observed, prober Prober) ([]Check, error) {
	role := resolved.Role
	prefix := node.Name + "/role." + role.Role + "."
	checks := make([]Check, 0, len(role.Checks))
	for _, check := range role.Checks {
		switch check.Kind {
		case "systemd_active":
			command := "systemctl is-active " + check.Unit
			output, _, err := runProbeCommand(ctx, prober, command)
			if err != nil {
				return nil, fmt.Errorf("node %q role %q: observe systemd unit %s: %w", node.Name, role.Role, check.Unit, err)
			}
			observed := strings.TrimSpace(output)
			if observed == "" {
				observed = "unknown"
			}
			checks = append(checks, Check{
				ID:       prefix + "systemd." + check.Unit,
				Kind:     "systemd_active",
				Expected: "active",
				Observed: observed,
				Passed:   observed == "active",
			})
		case "tcp_listen":
			listening := false
			for _, listener := range obs.Listeners {
				if listener.Port == check.Port && listener.Proto == "tcp" && listener.Scope == ScopeAny {
					listening = true
					break
				}
			}
			observed := "no non-loopback listener"
			if listening {
				observed = "non-loopback listener present"
			}
			checks = append(checks, Check{
				ID:       prefix + "listen." + strconv.Itoa(check.Port),
				Kind:     "tcp_listen",
				Expected: fmt.Sprintf("tcp/%d listening on a non-loopback address", check.Port),
				Observed: observed,
				Passed:   listening,
			})
		case "http_get":
			scheme := check.Scheme
			if scheme == "" {
				scheme = "http"
			}
			command := fmt.Sprintf("curl -sS -o /dev/null -w '%%{http_code}' --max-time 5 %s://127.0.0.1:%d%s", scheme, check.Port, check.Path)
			if scheme == "https" {
				command = fmt.Sprintf("curl -k -sS -o /dev/null -w '%%{http_code}' --max-time 5 https://127.0.0.1:%d%s", check.Port, check.Path)
			}
			output, _, err := runProbeCommand(ctx, prober, command)
			if err != nil {
				return nil, fmt.Errorf("node %q role %q: observe HTTP %d%s: %w", node.Name, role.Role, check.Port, check.Path, err)
			}
			statusText := strings.TrimSpace(output)
			status, parseErr := strconv.Atoi(statusText)
			observed := statusText
			if observed == "" {
				observed = "no HTTP status"
			}
			checks = append(checks, Check{
				ID:       prefix + scheme + "." + strconv.Itoa(check.Port) + check.Path,
				Kind:     "http_get",
				Expected: "HTTP status in [" + joinHTTPStatuses(check.Expect) + "]",
				Observed: observed,
				Passed:   parseErr == nil && containsHTTPStatus(check.Expect, status),
			})
		case "file_sha256":
			command := "sha256sum " + check.Path
			output, _, err := runProbeCommand(ctx, prober, command)
			if err != nil {
				return nil, fmt.Errorf("node %q role %q: observe file %s: %w", node.Name, role.Role, check.Path, err)
			}
			fields := strings.Fields(output)
			observed := "no output"
			passed := false
			if len(fields) > 0 {
				observed = fields[0]
				passed = fields[0] == check.SHA256
			}
			checks = append(checks, Check{
				ID:       prefix + "file." + check.Path,
				Kind:     "file_sha256",
				Expected: check.SHA256,
				Observed: observed,
				Passed:   passed,
			})
		default:
			return nil, fmt.Errorf("node %q role %q: unsupported check kind %q", node.Name, role.Role, check.Kind)
		}
	}
	return checks, nil
}

func evaluateReachChecks(ctx context.Context, links []topology.Link, probers map[string]Prober) ([]Check, error) {
	checks := make([]Check, 0, len(links))
	for _, link := range links {
		if link.Proto != "tcp" {
			continue
		}
		prober := probers[link.From]
		command := fmt.Sprintf("python3 -c 'import socket,sys; socket.create_connection((sys.argv[1], int(sys.argv[2])), 3).close()' %s %d", link.ToIP, link.Port)
		_, remoteFailed, err := runProbeCommand(ctx, prober, command)
		if err != nil {
			return nil, fmt.Errorf("node %q: reach %q -> %q: %w", link.From, link.From, link.To, err)
		}
		observed := "reachable"
		passed := true
		if remoteFailed {
			observed = "connection failed"
			passed = false
		}
		checks = append(checks, Check{
			ID:       fmt.Sprintf("reach.%s->%s:%s/%d", link.From, link.To, link.Proto, link.Port),
			Kind:     "reach",
			Expected: fmt.Sprintf("%s/%d on %s (%s) reachable from %s", link.Proto, link.Port, link.To, link.ToIP, link.From),
			Observed: observed,
			Passed:   passed,
		})
	}
	return checks, nil
}

func runProbeCommand(ctx context.Context, prober Prober, command string) (string, bool, error) {
	output, err := prober.Run(ctx, command)
	if err == nil {
		return output, false, nil
	}
	var exitErr *ssh.ExitError
	if errors.As(err, &exitErr) {
		return output, true, nil
	}
	return "", false, err
}

func joinHTTPStatuses(statuses []int) string {
	parts := make([]string, len(statuses))
	for i, status := range statuses {
		parts[i] = strconv.Itoa(status)
	}
	return strings.Join(parts, ", ")
}

func containsHTTPStatus(statuses []int, wanted int) bool {
	for _, status := range statuses {
		if status == wanted {
			return true
		}
	}
	return false
}
