package verify

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/whoisaliaga/vmforge/internal/spec"
)

const (
	testKeyDeploy = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIEaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa deploy@test"
	testKeyAdmin  = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIEbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb admin@test"
)

func TestDefaultBaseline(t *testing.T) {
	want := []Listener{
		{Port: 22, Proto: "tcp", Scope: "any"},
		{Port: 53, Proto: "tcp", Scope: "loopback"},
		{Port: 53, Proto: "udp", Scope: "loopback"},
	}
	if !reflect.DeepEqual(DefaultBaseline, want) {
		t.Fatalf("DefaultBaseline = %#v, want %#v", DefaultBaseline, want)
	}
}

func TestCheckJSONShape(t *testing.T) {
	encoded, err := json.Marshal(Check{
		ID: "port.tcp/443.listen", Kind: "port",
		Expected: "listening", Observed: "none", Passed: false,
	})
	if err != nil {
		t.Fatalf("json.Marshal(Check) error = %v", err)
	}
	want := `{"id":"port.tcp/443.listen","kind":"port","expected":"listening","observed":"none","passed":false}`
	if string(encoded) != want {
		t.Fatalf("Check JSON = %s, want %s", encoded, want)
	}
}

func TestEvaluateAllChecksPassAndOrdering(t *testing.T) {
	input := fullSpec()
	obs := passingObserved()
	obs.Users["admin"] = UserState{
		Exists: true, Groups: []string{"admin", "sudo"},
		AuthorizedKeys: []string{testKeyAdmin}, KeyLogin: true,
	}
	obs.Interfaces["eth1"] = InterfaceState{
		Exists: true, Up: true, Addresses: []string{"192.0.2.10/24"},
	}
	input.Users = append(input.Users, spec.User{Name: "admin", SSHKeys: []string{testKeyAdmin}, Sudo: true})
	input.Network.Interfaces = append(input.Network.Interfaces, spec.Interface{
		Name: "eth1", Mode: "static", Address: "192.0.2.10/24",
	})

	checks := Evaluate(input, obs, DefaultBaseline)
	wantIDs := []string{
		"pkg.nginx", "pkg.docker.io",
		"user.deploy.exists", "user.deploy.keys", "user.deploy.sudo", "user.deploy.key_login",
		"user.admin.exists", "user.admin.keys", "user.admin.sudo", "user.admin.key_login",
		"svc.nginx.service", "svc.ssh.service",
		"fw.default_deny",
		"fw.allow.tcp/22", "fw.allow.tcp/443", "fw.allow.udp/53",
		"port.tcp/22.listen", "port.tcp/443.listen", "port.udp/53.listen",
		"port.undeclared", "ssh.password_auth_off", "ssh.root_login_off",
		"net.eth0.up", "net.eth0.addr", "net.eth1.up", "net.eth1.addr",
	}
	gotIDs := make([]string, len(checks))
	for i, check := range checks {
		gotIDs[i] = check.ID
		if !check.Passed {
			t.Errorf("%s unexpectedly failed: expected %q, observed %q", check.ID, check.Expected, check.Observed)
		}
	}
	if !reflect.DeepEqual(gotIDs, wantIDs) {
		t.Fatalf("check IDs =\n%q\nwant:\n%q", gotIDs, wantIDs)
	}

	repeated := Evaluate(input, obs, DefaultBaseline)
	if !reflect.DeepEqual(checks, repeated) {
		t.Fatal("Evaluate returned different checks for identical input")
	}
}

func TestEvaluateFailures(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*spec.VMSpec, *Observed)
		id     string
	}{
		{
			name: "package absent",
			mutate: func(_ *spec.VMSpec, obs *Observed) {
				state := obs.Packages["nginx"]
				state.Status = "unknown ok not-installed"
				obs.Packages["nginx"] = state
			},
			id: "pkg.nginx",
		},
		{
			name: "user absent",
			mutate: func(_ *spec.VMSpec, obs *Observed) {
				state := obs.Users["deploy"]
				state.Exists = false
				obs.Users["deploy"] = state
			},
			id: "user.deploy.exists",
		},
		{
			name: "authorized key absent",
			mutate: func(_ *spec.VMSpec, obs *Observed) {
				state := obs.Users["deploy"]
				state.AuthorizedKeys = nil
				obs.Users["deploy"] = state
			},
			id: "user.deploy.keys",
		},
		{
			name: "sudo required but absent",
			mutate: func(input *spec.VMSpec, _ *Observed) {
				input.Users[0].Sudo = true
			},
			id: "user.deploy.sudo",
		},
		{
			name: "sudo forbidden but present",
			mutate: func(_ *spec.VMSpec, obs *Observed) {
				state := obs.Users["deploy"]
				state.Groups = append(state.Groups, "sudo")
				obs.Users["deploy"] = state
			},
			id: "user.deploy.sudo",
		},
		{
			name: "key login rejected",
			mutate: func(_ *spec.VMSpec, obs *Observed) {
				state := obs.Users["deploy"]
				state.KeyLogin = false
				obs.Users["deploy"] = state
			},
			id: "user.deploy.key_login",
		},
		{
			name: "service inactive",
			mutate: func(_ *spec.VMSpec, obs *Observed) {
				obs.Services["nginx.service"] = ServiceState{State: "inactive"}
			},
			id: "svc.nginx.service",
		},
		{
			name: "default deny reachable",
			mutate: func(_ *spec.VMSpec, obs *Observed) {
				obs.DefaultDenyProbeReachable = true
			},
			id: "fw.default_deny",
		},
		{
			name: "allowed port unreachable",
			mutate: func(_ *spec.VMSpec, obs *Observed) {
				obs.Reachable["tcp/443"] = false
			},
			id: "fw.allow.tcp/443",
		},
		{
			name: "declared port loopback only",
			mutate: func(_ *spec.VMSpec, obs *Observed) {
				obs.Listeners = replaceListener(obs.Listeners, Listener{Port: 443, Proto: "tcp", Scope: "loopback"})
			},
			id: "port.tcp/443.listen",
		},
		{
			name: "undeclared listener",
			mutate: func(_ *spec.VMSpec, obs *Observed) {
				obs.Listeners = append(obs.Listeners, Listener{Port: 8080, Proto: "tcp", Scope: "any"})
			},
			id: "port.undeclared",
		},
		{
			name: "password auth accepted",
			mutate: func(_ *spec.VMSpec, obs *Observed) {
				obs.PasswordAuthAccepted = true
			},
			id: "ssh.password_auth_off",
		},
		{
			name: "root login accepted",
			mutate: func(_ *spec.VMSpec, obs *Observed) {
				obs.RootLoginAccepted = true
			},
			id: "ssh.root_login_off",
		},
		{
			name: "interface absent",
			mutate: func(_ *spec.VMSpec, obs *Observed) {
				obs.Interfaces["eth0"] = InterfaceState{}
			},
			id: "net.eth0.up",
		},
		{
			name: "interface down",
			mutate: func(_ *spec.VMSpec, obs *Observed) {
				state := obs.Interfaces["eth0"]
				state.Up = false
				obs.Interfaces["eth0"] = state
			},
			id: "net.eth0.up",
		},
		{
			name: "dhcp address absent",
			mutate: func(_ *spec.VMSpec, obs *Observed) {
				state := obs.Interfaces["eth0"]
				state.Addresses = nil
				obs.Interfaces["eth0"] = state
			},
			id: "net.eth0.addr",
		},
		{
			name: "static address absent",
			mutate: func(input *spec.VMSpec, obs *Observed) {
				input.Network.Interfaces[0].Mode = "static"
				input.Network.Interfaces[0].Address = "192.0.2.50/24"
			},
			id: "net.eth0.addr",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			input := fullSpec()
			obs := passingObserved()
			tt.mutate(&input, &obs)
			check := findCheck(t, Evaluate(input, obs, DefaultBaseline), tt.id)
			if check.Passed {
				t.Fatalf("%s passed; expected failure (expected %q, observed %q)", tt.id, check.Expected, check.Observed)
			}
			if check.Expected == "" || check.Observed == "" || check.Kind == "" {
				t.Errorf("failed check lacks structured detail: %#v", check)
			}
		})
	}
}

func TestEvaluatePortBaselineAndLoopbackRules(t *testing.T) {
	t.Run("any baseline permits otherwise undeclared non-loopback socket", func(t *testing.T) {
		input := fullSpec()
		input.Firewall.Allow = nil
		obs := passingObserved()
		obs.Listeners = []Listener{{Port: 22, Proto: "tcp", Scope: "any"}}
		obs.Reachable = map[string]bool{}
		check := findCheck(t, Evaluate(input, obs, DefaultBaseline), "port.undeclared")
		if !check.Passed {
			t.Fatalf("baseline tcp/22 any was rejected: %#v", check)
		}
	})

	t.Run("loopback baseline does not permit non-loopback socket", func(t *testing.T) {
		input := fullSpec()
		input.Firewall.Allow = nil
		obs := passingObserved()
		obs.Listeners = []Listener{{Port: 53, Proto: "tcp", Scope: "any"}}
		obs.Reachable = map[string]bool{}
		check := findCheck(t, Evaluate(input, obs, DefaultBaseline), "port.undeclared")
		if check.Passed {
			t.Fatalf("non-loopback tcp/53 passed using loopback baseline: %#v", check)
		}
	})

	t.Run("all loopback listeners are ignored", func(t *testing.T) {
		input := fullSpec()
		input.Firewall.Allow = nil
		obs := passingObserved()
		obs.Listeners = []Listener{
			{Port: 53, Proto: "tcp", Scope: "loopback"},
			{Port: 9000, Proto: "tcp", Scope: "loopback"},
			{Port: 9000, Proto: "udp", Scope: "loopback"},
		}
		obs.Reachable = map[string]bool{}
		check := findCheck(t, Evaluate(input, obs, DefaultBaseline), "port.undeclared")
		if !check.Passed {
			t.Fatalf("loopback listeners were not ignored: %#v", check)
		}
	})

	t.Run("undeclared findings have deterministic unique ordering", func(t *testing.T) {
		input := fullSpec()
		input.Firewall.Allow = nil
		obs := passingObserved()
		obs.Listeners = []Listener{
			{Port: 9000, Proto: "udp", Scope: "any"},
			{Port: 8080, Proto: "tcp", Scope: "any"},
			{Port: 80, Proto: "tcp", Scope: "any"},
			{Port: 8080, Proto: "tcp", Scope: "any"},
		}
		obs.Reachable = map[string]bool{}
		check := findCheck(t, Evaluate(input, obs, DefaultBaseline), "port.undeclared")
		if check.Observed != "tcp/80, tcp/8080, udp/9000" {
			t.Fatalf("port.undeclared observed = %q, want sorted unique findings", check.Observed)
		}
	})
}

func TestEvaluateDHCPClientListener(t *testing.T) {
	input := fullSpec()
	obs := passingObserved()
	obs.Listeners = append(obs.Listeners, Listener{Port: 68, Proto: "udp", Scope: "any"})

	check := findCheck(t, Evaluate(input, obs, DefaultBaseline), "port.undeclared")
	if !check.Passed {
		t.Fatalf("DHCP client udp/68 was rejected for a DHCP interface: %#v", check)
	}

	input.Network.Interfaces[0].Mode = "static"
	input.Network.Interfaces[0].Address = "192.0.2.10/24"
	check = findCheck(t, Evaluate(input, obs, DefaultBaseline), "port.undeclared")
	if check.Passed || check.Observed != "udp/68" {
		t.Fatalf("DHCP client udp/68 was accepted without a DHCP interface: %#v", check)
	}
}

func TestEvaluateServiceUnitNaming(t *testing.T) {
	input := spec.VMSpec{Services: []string{"nginx", "ssh.service", "containerd.service"}}
	obs := Observed{Services: map[string]ServiceState{
		"nginx.service":      {State: "active"},
		"ssh.service":        {State: "active"},
		"containerd.service": {State: "active"},
	}}
	checks := Evaluate(input, obs, nil)
	for _, id := range []string{"svc.nginx.service", "svc.ssh.service", "svc.containerd.service"} {
		if check := findCheck(t, checks, id); !check.Passed {
			t.Errorf("%s failed: %#v", id, check)
		}
	}
	for _, check := range checks {
		if strings.Contains(check.ID, ".service.service") {
			t.Errorf("service suffix was duplicated: %s", check.ID)
		}
	}
}

func fullSpec() spec.VMSpec {
	return spec.VMSpec{
		Packages: []string{"nginx", "docker.io"},
		Users: []spec.User{{
			Name: "deploy", SSHKeys: []string{testKeyDeploy}, Sudo: false,
		}},
		Services: []string{"nginx", "ssh.service"},
		Firewall: spec.Firewall{Default: "deny", Allow: []spec.FirewallRule{
			{Port: 22, Proto: "tcp"},
			{Port: 443, Proto: "tcp"},
			{Port: 53, Proto: "udp"},
		}},
		Network: spec.Network{Interfaces: []spec.Interface{{Name: "eth0", Mode: "dhcp"}}},
	}
}

func passingObserved() Observed {
	return Observed{
		Packages: map[string]PackageState{
			"nginx": {Status: "install ok installed"}, "docker.io": {Status: "install ok installed"},
		},
		Users: map[string]UserState{
			"deploy": {
				Exists: true, Groups: []string{"deploy"}, AuthorizedKeys: []string{testKeyDeploy}, KeyLogin: true,
			},
		},
		Services: map[string]ServiceState{
			"nginx.service": {State: "active"}, "ssh.service": {State: "active"},
		},
		Listeners: []Listener{
			{Port: 22, Proto: "tcp", Scope: "any"},
			{Port: 443, Proto: "tcp", Scope: "any"},
			{Port: 53, Proto: "udp", Scope: "any"},
			{Port: 53, Proto: "tcp", Scope: "loopback"},
			{Port: 9000, Proto: "tcp", Scope: "loopback"},
		},
		Interfaces: map[string]InterfaceState{
			"eth0": {Exists: true, Up: true, Addresses: []string{"10.0.2.15/24"}},
		},
		PasswordAuthAccepted:      false,
		RootLoginAccepted:         false,
		Reachable:                 map[string]bool{"tcp/22": true, "tcp/443": true, "udp/53": true},
		DefaultDenyProbeReachable: false,
	}
}

func replaceListener(listeners []Listener, replacement Listener) []Listener {
	result := append([]Listener(nil), listeners...)
	for i, listener := range result {
		if listener.Port == replacement.Port && listener.Proto == replacement.Proto {
			result[i] = replacement
		}
	}
	return result
}

func findCheck(t *testing.T, checks []Check, id string) Check {
	t.Helper()
	for _, check := range checks {
		if check.ID == id {
			return check
		}
	}
	t.Fatalf("check %q not found in %#v", id, checks)
	return Check{}
}
