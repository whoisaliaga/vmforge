// Package verify derives behavioral checks from a VMSpec and evaluates VM observations.
package verify

import (
	"bytes"
	"fmt"
	"net"
	"sort"
	"strconv"
	"strings"

	"github.com/whoisaliaga/vmforge/internal/spec"
	"golang.org/x/crypto/ssh"
)

const (
	// ScopeAny identifies a listener on a non-loopback address.
	ScopeAny = "any"
	// ScopeLoopback identifies a listener restricted to IPv4 or IPv6 loopback.
	ScopeLoopback = "loopback"
)

// Check is one structured verification result.
type Check struct {
	ID       string `json:"id"`
	Kind     string `json:"kind"`
	Expected string `json:"expected"`
	Observed string `json:"observed"`
	Passed   bool   `json:"passed"`
}

// Listener is a listening socket summarized by its port, protocol, and scope.
type Listener struct {
	Port  int    `json:"port"`
	Proto string `json:"proto"`
	Scope string `json:"scope"`
}

// DefaultBaseline is the listener baseline measured on the supported Ubuntu cloud image.
var DefaultBaseline = []Listener{
	{Port: 22, Proto: "tcp", Scope: ScopeAny},
	{Port: 53, Proto: "tcp", Scope: ScopeLoopback},
	{Port: 53, Proto: "udp", Scope: ScopeLoopback},
}

// PackageState records the dpkg status reported for a package.
type PackageState struct {
	Status string `json:"status"`
}

// UserState records account, authorization, group, and SSH key-login observations.
type UserState struct {
	Exists         bool     `json:"exists"`
	Groups         []string `json:"groups"`
	AuthorizedKeys []string `json:"authorized_keys"`
	KeyLogin       bool     `json:"key_login"`
}

// ServiceState records the state returned by systemctl is-active.
type ServiceState struct {
	State string `json:"state"`
}

// InterfaceState records the existence, link state, and addresses of an interface.
type InterfaceState struct {
	Exists    bool     `json:"exists"`
	Up        bool     `json:"up"`
	Addresses []string `json:"addresses"`
}

// Observed is a complete snapshot used by the pure evaluator.
type Observed struct {
	Packages                  map[string]PackageState   `json:"packages"`
	Users                     map[string]UserState      `json:"users"`
	Services                  map[string]ServiceState   `json:"services"`
	Listeners                 []Listener                `json:"listeners"`
	Interfaces                map[string]InterfaceState `json:"interfaces"`
	PasswordAuthAccepted      bool                      `json:"password_auth_accepted"`
	RootLoginAccepted         bool                      `json:"root_login_accepted"`
	Reachable                 map[string]bool           `json:"reachable"`
	DefaultDenyProbeReachable bool                      `json:"default_deny_probe_reachable"`
}

// Evaluate derives and evaluates every check in a deterministic order.
func Evaluate(input spec.VMSpec, obs Observed, baseline []Listener) []Check {
	checks := make([]Check, 0)
	add := func(id, kind, expected, observed string, passed bool) {
		checks = append(checks, Check{
			ID: id, Kind: kind, Expected: expected, Observed: observed, Passed: passed,
		})
	}

	for _, name := range input.Packages {
		status := obs.Packages[name].Status
		observed := status
		if observed == "" {
			observed = "not installed"
		}
		add("pkg."+name, "package", "install ok installed", observed, status == "install ok installed")
	}

	for _, user := range input.Users {
		state := obs.Users[user.Name]
		prefix := "user." + user.Name
		observed := "user exists"
		if !state.Exists {
			observed = "user does not exist"
		}
		add(prefix+".exists", "user", "user exists", observed, state.Exists)

		keysPresent := declaredKeysPresent(user.SSHKeys, state.AuthorizedKeys)
		observed = "all declared keys present"
		if !keysPresent {
			observed = "one or more declared keys missing"
		}
		add(prefix+".keys", "user", "all declared SSH keys authorized", observed, keysPresent)

		inSudoGroup := containsString(state.Groups, "sudo")
		expected := "not a member of sudo group"
		if user.Sudo {
			expected = "member of sudo group"
		}
		observed = "not a member of sudo group"
		if inSudoGroup {
			observed = "member of sudo group"
		}
		add(prefix+".sudo", "user", expected, observed, inSudoGroup == user.Sudo)

		observed = "SSH key login rejected"
		if state.KeyLogin {
			observed = "SSH key login accepted"
		}
		add(prefix+".key_login", "user", "SSH key login accepted", observed, state.KeyLogin)
	}

	for _, service := range input.Services {
		unit := serviceUnit(service)
		state := obs.Services[unit].State
		observed := state
		if observed == "" {
			observed = "unknown"
		}
		add("svc."+unit, "service", "active", observed, state == "active")
	}

	add(
		"fw.default_deny", "firewall",
		"temporary undeclared listener unreachable from host",
		reachabilityObservation(obs.DefaultDenyProbeReachable, "temporary undeclared listener"),
		!obs.DefaultDenyProbeReachable,
	)

	declared := make(map[string]struct{}, len(input.Firewall.Allow))
	for _, rule := range input.Firewall.Allow {
		declared[portID(rule.Proto, rule.Port)] = struct{}{}
		reachable := obs.Reachable[portID(rule.Proto, rule.Port)]
		add(
			"fw.allow."+portID(rule.Proto, rule.Port), "firewall",
			portID(rule.Proto, rule.Port)+" reachable from host",
			reachabilityObservation(reachable, portID(rule.Proto, rule.Port)),
			reachable,
		)
	}

	for _, rule := range input.Firewall.Allow {
		listening := false
		for _, listener := range obs.Listeners {
			if listener.Port == rule.Port && listener.Proto == rule.Proto && listener.Scope == ScopeAny {
				listening = true
				break
			}
		}
		observed := "no non-loopback listener"
		if listening {
			observed = "non-loopback listener present"
		}
		add(
			"port."+portID(rule.Proto, rule.Port)+".listen", "port",
			portID(rule.Proto, rule.Port)+" listening on a non-loopback address",
			observed, listening,
		)
	}

	undeclared := undeclaredListeners(obs.Listeners, declared, baselineWithDHCP(input, baseline))
	observed := "none"
	if len(undeclared) > 0 {
		observed = strings.Join(undeclared, ", ")
	}
	add(
		"port.undeclared", "port",
		"no non-loopback listeners outside declared ports and baseline",
		observed, len(undeclared) == 0,
	)

	observed = "password authentication rejected"
	if obs.PasswordAuthAccepted {
		observed = "password authentication accepted"
	}
	add("ssh.password_auth_off", "ssh", "password authentication rejected", observed, !obs.PasswordAuthAccepted)

	observed = "root login rejected"
	if obs.RootLoginAccepted {
		observed = "root login accepted"
	}
	add("ssh.root_login_off", "ssh", "root login rejected", observed, !obs.RootLoginAccepted)

	for _, iface := range input.Network.Interfaces {
		state := obs.Interfaces[iface.Name]
		up := state.Exists && state.Up
		observed := "interface exists and is up"
		switch {
		case !state.Exists:
			observed = "interface does not exist"
		case !state.Up:
			observed = "interface is down"
		}
		add("net."+iface.Name+".up", "network", "interface exists and is up", observed, up)

		addresses := append([]string(nil), state.Addresses...)
		sort.Strings(addresses)
		observed = "none"
		if len(addresses) > 0 {
			observed = strings.Join(addresses, ", ")
		}
		if iface.Mode == "static" {
			expected := iface.Address + " present"
			add("net."+iface.Name+".addr", "network", expected, observed, hasAddress(state.Addresses, iface.Address))
		} else {
			add("net."+iface.Name+".addr", "network", "at least one address present", observed, len(state.Addresses) > 0)
		}
	}

	return checks
}

func serviceUnit(name string) string {
	if strings.Contains(name, ".") {
		return name
	}
	return name + ".service"
}

func portID(proto string, port int) string {
	return proto + "/" + strconv.Itoa(port)
}

func reachabilityObservation(reachable bool, subject string) string {
	if reachable {
		return subject + " reachable"
	}
	return subject + " unreachable"
}

func declaredKeysPresent(declared, authorized []string) bool {
	for _, declaredKey := range declared {
		found := false
		for _, authorizedKey := range authorized {
			if sameSSHKey(declaredKey, authorizedKey) {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

func sameSSHKey(declared, authorized string) bool {
	if strings.TrimSpace(declared) == strings.TrimSpace(authorized) {
		return true
	}
	declaredKey, _, _, _, declaredErr := ssh.ParseAuthorizedKey([]byte(declared))
	authorizedKey, _, _, _, authorizedErr := ssh.ParseAuthorizedKey([]byte(authorized))
	return declaredErr == nil && authorizedErr == nil && bytes.Equal(declaredKey.Marshal(), authorizedKey.Marshal())
}

func containsString(values []string, wanted string) bool {
	for _, value := range values {
		if value == wanted {
			return true
		}
	}
	return false
}

func baselineWithDHCP(input spec.VMSpec, baseline []Listener) []Listener {
	for _, iface := range input.Network.Interfaces {
		if iface.Mode == "dhcp" {
			derived := append([]Listener(nil), baseline...)
			return append(derived, Listener{Port: 68, Proto: "udp", Scope: ScopeAny})
		}
	}
	return baseline
}

func undeclaredListeners(listeners []Listener, declared map[string]struct{}, baseline []Listener) []string {
	unexpected := make(map[string]Listener)
	for _, listener := range listeners {
		if listener.Scope != ScopeAny {
			continue
		}
		id := portID(listener.Proto, listener.Port)
		if _, ok := declared[id]; ok {
			continue
		}
		baselined := false
		for _, allowed := range baseline {
			if allowed.Scope == ScopeAny && allowed.Port == listener.Port && allowed.Proto == listener.Proto {
				baselined = true
				break
			}
		}
		if !baselined {
			unexpected[id] = listener
		}
	}

	result := make([]Listener, 0, len(unexpected))
	for _, listener := range unexpected {
		result = append(result, listener)
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].Proto != result[j].Proto {
			return result[i].Proto < result[j].Proto
		}
		return result[i].Port < result[j].Port
	})
	ids := make([]string, len(result))
	for i, listener := range result {
		ids[i] = portID(listener.Proto, listener.Port)
	}
	return ids
}

func hasAddress(observed []string, wanted string) bool {
	wantedIP, wantedNetwork, err := net.ParseCIDR(wanted)
	if err != nil {
		return containsString(observed, wanted)
	}
	wantedOnes, wantedBits := wantedNetwork.Mask.Size()
	for _, address := range observed {
		observedIP, observedNetwork, parseErr := net.ParseCIDR(address)
		if parseErr != nil {
			continue
		}
		observedOnes, observedBits := observedNetwork.Mask.Size()
		if observedBits == wantedBits && observedOnes == wantedOnes && observedIP.Equal(wantedIP) {
			return true
		}
	}
	return false
}

func observationError(subject string, err error) error {
	return fmt.Errorf("observe %s: %w", subject, err)
}
