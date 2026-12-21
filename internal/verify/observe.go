package verify

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/whoisaliaga/vmforge/internal/spec"
)

// undeclaredReobserveDelay is the pause between stability observations of an
// undeclared non-loopback listener.
var undeclaredReobserveDelay = time.Second

// undeclaredReobserveObservations is how many consecutive re-observations an
// undeclared non-loopback listener must survive to be reported. The measured
// transient listeners of the k3s lab (ephemeral UDP sockets bound to
// 0.0.0.0) lasted less than one second and never appeared in two consecutive
// one-second samples; requiring continuous presence across five one-second
// observations (about five seconds) still fails a real undeclared listener
// while dropping startup transients.
var undeclaredReobserveObservations = 5

// Prober abstracts every privileged and unprivileged observation needed by Verify.
// Behavioral probes return acceptance or reachability, not configuration text.
type Prober interface {
	Run(ctx context.Context, command string) (string, error)
	PasswordAuthAccepted(ctx context.Context, user string) (bool, error)
	RootLoginAccepted(ctx context.Context) (bool, error)
	KeyLoginAccepted(ctx context.Context, user string) (bool, error)
	Reachable(ctx context.Context, proto string, port int) (bool, error)
	DefaultDenyReachable(ctx context.Context, declared []spec.FirewallRule) (bool, error)
}

// Observe collects a snapshot from a ready VM without requiring guest sudo access.
func Observe(ctx context.Context, input spec.VMSpec, p Prober) (Observed, error) {
	obs := Observed{
		Packages:   make(map[string]PackageState, len(input.Packages)),
		Users:      make(map[string]UserState, len(input.Users)),
		Services:   make(map[string]ServiceState, len(input.Services)),
		Interfaces: make(map[string]InterfaceState, len(input.Network.Interfaces)),
		Reachable:  make(map[string]bool, len(input.Firewall.Allow)),
	}

	for _, name := range input.Packages {
		command := "dpkg-query -W -f='${Status}' -- " + shellQuote(name) + " 2>/dev/null || true"
		output, err := p.Run(ctx, command)
		if err != nil {
			return obs, observationError("package "+name, err)
		}
		obs.Packages[name] = PackageState{Status: strings.TrimSpace(output)}
	}

	for _, user := range input.Users {
		state := UserState{}
		output, err := p.Run(ctx, "id -- "+shellQuote(user.Name)+" 2>/dev/null || true")
		if err != nil {
			return obs, observationError("user "+user.Name+" existence", err)
		}
		state.Exists = strings.TrimSpace(output) != ""

		output, err = p.Run(ctx, "id -nG -- "+shellQuote(user.Name)+" 2>/dev/null || true")
		if err != nil {
			return obs, observationError("user "+user.Name+" groups", err)
		}
		state.Groups = strings.Fields(output)

		keysPath := "/home/" + user.Name + "/.ssh/authorized_keys"
		output, err = p.Run(ctx, "cat "+shellQuote(keysPath)+" 2>/dev/null || true")
		if err != nil {
			return obs, observationError("user "+user.Name+" authorized keys", err)
		}
		state.AuthorizedKeys = nonEmptyLines(output)

		state.KeyLogin, err = p.KeyLoginAccepted(ctx, user.Name)
		if err != nil {
			return obs, observationError("user "+user.Name+" key login", err)
		}
		obs.Users[user.Name] = state
	}

	for _, service := range input.Services {
		unit := serviceUnit(service)
		command := "systemctl is-active " + shellQuote(unit) + " 2>/dev/null || true"
		output, err := p.Run(ctx, command)
		if err != nil {
			return obs, observationError("service "+unit, err)
		}
		obs.Services[unit] = ServiceState{State: strings.TrimSpace(output)}
	}

	tcpOutput, err := p.Run(ctx, "ss -tln")
	if err != nil {
		return obs, observationError("TCP listeners", err)
	}
	tcpListeners, err := parseListeners(tcpOutput, "tcp")
	if err != nil {
		return obs, observationError("TCP listeners", err)
	}
	obs.Listeners = append(obs.Listeners, tcpListeners...)

	udpOutput, err := p.Run(ctx, "ss -uln")
	if err != nil {
		return obs, observationError("UDP listeners", err)
	}
	udpListeners, err := parseListeners(udpOutput, "udp")
	if err != nil {
		return obs, observationError("UDP listeners", err)
	}
	obs.Listeners = append(obs.Listeners, udpListeners...)
	if err := confirmUndeclaredListeners(ctx, input, p, &obs); err != nil {
		return obs, err
	}

	linkOutput, err := p.Run(ctx, "ip -j link")
	if err != nil {
		return obs, observationError("network links", err)
	}
	if err := observeLinks(&obs, linkOutput); err != nil {
		return obs, observationError("network links", err)
	}

	addressOutput, err := p.Run(ctx, "ip -j addr")
	if err != nil {
		return obs, observationError("network addresses", err)
	}
	if err := observeAddresses(&obs, addressOutput); err != nil {
		return obs, observationError("network addresses", err)
	}

	passwordUser := "root"
	if len(input.Users) > 0 {
		passwordUser = input.Users[0].Name
	}
	obs.PasswordAuthAccepted, err = p.PasswordAuthAccepted(ctx, passwordUser)
	if err != nil {
		return obs, observationError("SSH password authentication", err)
	}
	obs.RootLoginAccepted, err = p.RootLoginAccepted(ctx)
	if err != nil {
		return obs, observationError("SSH root login", err)
	}

	for _, rule := range input.Firewall.Allow {
		reachable, err := p.Reachable(ctx, rule.Proto, rule.Port)
		if err != nil {
			return obs, observationError("reachability of "+portID(rule.Proto, rule.Port), err)
		}
		obs.Reachable[portID(rule.Proto, rule.Port)] = reachable
	}
	obs.DefaultDenyProbeReachable, err = p.DefaultDenyReachable(ctx, input.Firewall.Allow)
	if err != nil {
		return obs, observationError("firewall default-deny probe", err)
	}

	return obs, nil
}

// confirmUndeclaredListeners re-observes undeclared non-loopback listeners
// across a bounded stability window and drops any candidate that is not
// continuously present in every observation. Transient client sockets vanish
// within the window; persistent listeners remain and still fail the check.
// Declared and baseline listeners from the first snapshot are preserved.
func confirmUndeclaredListeners(ctx context.Context, input spec.VMSpec, p Prober, obs *Observed) error {
	declared := make(map[string]struct{}, len(input.Firewall.Allow))
	for _, rule := range input.Firewall.Allow {
		declared[portID(rule.Proto, rule.Port)] = struct{}{}
	}
	baselineIDs := make(map[string]struct{})
	for _, listener := range baselineWithDHCP(input, DefaultBaseline) {
		if listener.Scope != ScopeAny {
			continue
		}
		baselineIDs[portID(listener.Proto, listener.Port)] = struct{}{}
	}
	candidates := make(map[string]struct{})
	for _, listener := range obs.Listeners {
		if listener.Scope != ScopeAny {
			continue
		}
		id := portID(listener.Proto, listener.Port)
		if _, ok := declared[id]; ok {
			continue
		}
		if _, ok := baselineIDs[id]; ok {
			continue
		}
		candidates[id] = struct{}{}
	}
	if len(candidates) == 0 {
		return nil
	}

	observations := undeclaredReobserveObservations
	if observations < 1 {
		observations = 1
	}
	for observation := 0; observation < observations && len(candidates) > 0; observation++ {
		select {
		case <-ctx.Done():
			return observationError("undeclared listener re-observation", ctx.Err())
		case <-time.After(undeclaredReobserveDelay):
		}
		seen, err := observeListenerIDs(ctx, p)
		if err != nil {
			return err
		}
		for id := range candidates {
			if _, present := seen[id]; !present {
				delete(candidates, id)
			}
		}
	}

	filtered := make([]Listener, 0, len(obs.Listeners))
	for _, listener := range obs.Listeners {
		if listener.Scope != ScopeAny {
			filtered = append(filtered, listener)
			continue
		}
		id := portID(listener.Proto, listener.Port)
		if _, ok := declared[id]; ok {
			filtered = append(filtered, listener)
			continue
		}
		if _, ok := baselineIDs[id]; ok {
			filtered = append(filtered, listener)
			continue
		}
		if _, ok := candidates[id]; ok {
			filtered = append(filtered, listener)
		}
	}
	obs.Listeners = filtered
	return nil
}

// observeListenerIDs reads the current non-loopback TCP and UDP listeners of
// the guest as port identifiers.
func observeListenerIDs(ctx context.Context, p Prober) (map[string]struct{}, error) {
	seen := make(map[string]struct{})
	for _, snapshot := range []struct {
		command string
		proto   string
		label   string
	}{
		{command: "ss -tln", proto: "tcp", label: "TCP listeners re-observation"},
		{command: "ss -uln", proto: "udp", label: "UDP listeners re-observation"},
	} {
		output, err := p.Run(ctx, snapshot.command)
		if err != nil {
			return nil, observationError(snapshot.label, err)
		}
		listeners, err := parseListeners(output, snapshot.proto)
		if err != nil {
			return nil, observationError(snapshot.label, err)
		}
		for _, listener := range listeners {
			if listener.Scope != ScopeAny {
				continue
			}
			seen[portID(listener.Proto, listener.Port)] = struct{}{}
		}
	}
	return seen, nil
}

// Verify observes a ready VM and evaluates it against the versioned default baseline.
func Verify(ctx context.Context, input spec.VMSpec, p Prober) ([]Check, error) {
	obs, err := Observe(ctx, input, p)
	if err != nil {
		return nil, err
	}
	return Evaluate(input, obs, DefaultBaseline), nil
}

func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", `'"'"'`) + "'"
}

func nonEmptyLines(output string) []string {
	lines := make([]string, 0)
	for _, line := range strings.Split(output, "\n") {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			lines = append(lines, trimmed)
		}
	}
	return lines
}

func parseListeners(output, proto string) ([]Listener, error) {
	listeners := make([]Listener, 0)
	for lineNumber, line := range strings.Split(output, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 || fields[0] == "State" {
			continue
		}
		if len(fields) < 4 {
			return nil, fmt.Errorf("line %d: expected at least four columns", lineNumber+1)
		}
		host, port, err := splitSocketAddress(fields[3])
		if err != nil {
			return nil, fmt.Errorf("line %d: %w", lineNumber+1, err)
		}
		scope := ScopeAny
		if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
			scope = ScopeLoopback
		}
		listeners = append(listeners, Listener{Port: port, Proto: proto, Scope: scope})
	}
	return listeners, nil
}

func splitSocketAddress(address string) (string, int, error) {
	host, portText, err := net.SplitHostPort(address)
	if err != nil {
		separator := strings.LastIndex(address, ":")
		if separator < 0 {
			return "", 0, fmt.Errorf("invalid socket address %q", address)
		}
		host = strings.Trim(address[:separator], "[]")
		portText = address[separator+1:]
	}
	if zone := strings.LastIndex(host, "%"); zone >= 0 {
		host = host[:zone]
	}
	port, err := strconv.Atoi(portText)
	if err != nil || port < 0 || port > 65535 {
		return "", 0, fmt.Errorf("invalid socket port in %q", address)
	}
	return host, port, nil
}

func observeLinks(obs *Observed, output string) error {
	var links []struct {
		Name      string   `json:"ifname"`
		OperState string   `json:"operstate"`
		Flags     []string `json:"flags"`
	}
	if err := json.Unmarshal([]byte(output), &links); err != nil {
		return err
	}
	for _, link := range links {
		state := obs.Interfaces[link.Name]
		state.Exists = true
		if link.OperState != "" {
			state.Up = strings.EqualFold(link.OperState, "up")
		} else {
			state.Up = containsString(link.Flags, "UP")
		}
		obs.Interfaces[link.Name] = state
	}
	return nil
}

func observeAddresses(obs *Observed, output string) error {
	var interfaces []struct {
		Name      string `json:"ifname"`
		Addresses []struct {
			Local     string `json:"local"`
			PrefixLen int    `json:"prefixlen"`
		} `json:"addr_info"`
	}
	if err := json.Unmarshal([]byte(output), &interfaces); err != nil {
		return err
	}
	for _, iface := range interfaces {
		state := obs.Interfaces[iface.Name]
		for _, address := range iface.Addresses {
			if address.Local == "" {
				continue
			}
			state.Addresses = append(state.Addresses, address.Local+"/"+strconv.Itoa(address.PrefixLen))
		}
		obs.Interfaces[iface.Name] = state
	}
	return nil
}
