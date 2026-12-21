package verify

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/whoisaliaga/vmforge/internal/catalog"
	"github.com/whoisaliaga/vmforge/internal/spec"
	"github.com/whoisaliaga/vmforge/internal/topology"
	"golang.org/x/crypto/ssh"
)

const (
	testRoleSHA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	ssHeader    = "State Recv-Q Send-Q Local Address:Port Peer Address:Port Process\n"
)

func roleWithChecks(name string, checks ...catalog.Check) catalog.ResolvedRole {
	return catalog.ResolvedRole{
		Role: catalog.Role{
			Role:    name,
			Version: 1,
			Tier:    catalog.TierCurated,
			Summary: "test role",
			Checks:  checks,
		},
		Params: map[string]any{},
	}
}

func topologyObservations(extra map[string]string) map[string]string {
	outputs := map[string]string{
		"ss -tln":    ssHeader,
		"ss -uln":    ssHeader,
		"ip -j link": `[]`,
		"ip -j addr": `[]`,
	}
	for command, output := range extra {
		outputs[command] = output
	}
	return outputs
}

type topologyProber struct {
	*fakeProber
	commandErrs map[string]error
}

func (p *topologyProber) Run(_ context.Context, command string) (string, error) {
	p.commands = append(p.commands, command)
	if err, ok := p.commandErrs[command]; ok {
		return p.outputs[command], err
	}
	if p.runErr != nil {
		return "", p.runErr
	}
	output, ok := p.outputs[command]
	if !ok {
		return "", errors.New("unexpected command: " + command)
	}
	return output, nil
}

func newTopologyProber(extra map[string]string) *topologyProber {
	fake := newFakeProber()
	fake.outputs = topologyObservations(extra)
	return &topologyProber{fakeProber: fake}
}

func TestEvaluateTopologyRoleChecksPassAndExactCommands(t *testing.T) {
	role := roleWithChecks("web",
		catalog.Check{Kind: "systemd_active", Unit: "app.service"},
		catalog.Check{Kind: "tcp_listen", Port: 9100},
		catalog.Check{Kind: "http_get", Port: 9100, Path: "/metrics", Expect: []int{200}},
		catalog.Check{Kind: "file_sha256", Path: "/opt/app/app", SHA256: testRoleSHA},
	)
	prober := newTopologyProber(map[string]string{
		"ss -tln":                         ssHeader + "LISTEN 0 128 0.0.0.0:9100 0.0.0.0:*\n",
		"systemctl is-active app.service": "active\n",
		"curl -sS -o /dev/null -w '%{http_code}' --max-time 5 http://127.0.0.1:9100/metrics": "200\n",
		"sha256sum /opt/app/app": testRoleSHA + "  /opt/app/app\n",
	})
	node := NodeInput{
		Name: "node-1",
		Spec: spec.VMSpec{Firewall: spec.Firewall{Allow: []spec.FirewallRule{{Port: 9100, Proto: "tcp"}}}},
		Role: role,
	}
	checks, err := EvaluateTopology(context.Background(), []NodeInput{node}, map[string]Prober{"node-1": prober}, nil, nil)
	if err != nil {
		t.Fatalf("EvaluateTopology() error = %v", err)
	}

	wantIDs := []string{
		"node-1/role.web.systemd.app.service",
		"node-1/role.web.listen.9100",
		"node-1/role.web.http.9100/metrics",
		"node-1/role.web.file./opt/app/app",
	}
	for _, id := range wantIDs {
		check := findCheck(t, checks, id)
		if !check.Passed {
			t.Errorf("%s failed: expected %q, observed %q", id, check.Expected, check.Observed)
		}
	}
	wantRoleCommands := []string{
		"systemctl is-active app.service",
		"curl -sS -o /dev/null -w '%{http_code}' --max-time 5 http://127.0.0.1:9100/metrics",
		"sha256sum /opt/app/app",
	}
	if len(prober.commands) != 4+len(wantRoleCommands) {
		t.Fatalf("commands = %#v, want 4 observe commands + %d role commands", prober.commands, len(wantRoleCommands))
	}
	if !reflect.DeepEqual(prober.commands[4:], wantRoleCommands) {
		t.Fatalf("role commands = %#v, want %#v", prober.commands[4:], wantRoleCommands)
	}
}

func TestEvaluateTopologyHTTPSGetCheckExactCommand(t *testing.T) {
	role := roleWithChecks("nginx",
		catalog.Check{Kind: "http_get", Scheme: "https", Port: 443, Path: "/", Expect: []int{200}},
	)
	const httpsCommand = "curl -k -sS -o /dev/null -w '%{http_code}' --max-time 5 https://127.0.0.1:443/"
	prober := newTopologyProber(map[string]string{
		httpsCommand: "200\n",
	})
	node := NodeInput{Name: "web", Spec: spec.VMSpec{}, Role: role}
	checks, err := EvaluateTopology(context.Background(), []NodeInput{node}, map[string]Prober{"web": prober}, nil, nil)
	if err != nil {
		t.Fatalf("EvaluateTopology() error = %v", err)
	}
	check := findCheck(t, checks, "web/role.nginx.https.443/")
	if !check.Passed || check.Observed != "200" {
		t.Fatalf("https check = %#v, want passed observed 200", check)
	}
	if len(prober.commands) != 5 || prober.commands[4] != httpsCommand {
		t.Fatalf("commands = %#v, want observe commands + exact %q", prober.commands, httpsCommand)
	}
}

func TestEvaluateTopologyRoleChecksFail(t *testing.T) {
	tests := []struct {
		name      string
		check     catalog.Check
		extra     map[string]string
		commandEr map[string]error
		wantID    string
	}{
		{
			name:      "systemd inactive with remote exit error",
			check:     catalog.Check{Kind: "systemd_active", Unit: "app.service"},
			extra:     map[string]string{"systemctl is-active app.service": "inactive\n"},
			commandEr: map[string]error{"systemctl is-active app.service": &ssh.ExitError{}},
			wantID:    "node-1/role.web.systemd.app.service",
		},
		{
			name:   "tcp listener loopback only",
			check:  catalog.Check{Kind: "tcp_listen", Port: 9100},
			extra:  map[string]string{"ss -tln": ssHeader + "LISTEN 0 128 127.0.0.1:9100 0.0.0.0:*\n"},
			wantID: "node-1/role.web.listen.9100",
		},
		{
			name:   "http status outside expected list",
			check:  catalog.Check{Kind: "http_get", Port: 9100, Path: "/metrics", Expect: []int{200, 204}},
			extra:  map[string]string{"curl -sS -o /dev/null -w '%{http_code}' --max-time 5 http://127.0.0.1:9100/metrics": "500\n"},
			wantID: "node-1/role.web.http.9100/metrics",
		},
		{
			name:   "file hash mismatch",
			check:  catalog.Check{Kind: "file_sha256", Path: "/opt/app/app", SHA256: testRoleSHA},
			extra:  map[string]string{"sha256sum /opt/app/app": strings.Repeat("b", 64) + "  /opt/app/app\n"},
			wantID: "node-1/role.web.file./opt/app/app",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			prober := newTopologyProber(tt.extra)
			prober.commandErrs = tt.commandEr
			node := NodeInput{Name: "node-1", Spec: spec.VMSpec{}, Role: roleWithChecks("web", tt.check)}
			checks, err := EvaluateTopology(context.Background(), []NodeInput{node}, map[string]Prober{"node-1": prober}, nil, nil)
			if err != nil {
				t.Fatalf("EvaluateTopology() error = %v", err)
			}
			check := findCheck(t, checks, tt.wantID)
			if check.Passed {
				t.Fatalf("%s passed, want failure: %#v", tt.wantID, check)
			}
			if check.Expected == "" || check.Observed == "" || check.Kind == "" {
				t.Errorf("failed check lacks structured detail: %#v", check)
			}
		})
	}
}

func TestEvaluateTopologyRejectsInvalidInputBeforeAnyCommand(t *testing.T) {
	tests := []struct {
		name      string
		role      catalog.ResolvedRole
		links     []topology.Link
		wantError string
	}{
		{
			name:      "invalid systemd unit",
			role:      roleWithChecks("web", catalog.Check{Kind: "systemd_active", Unit: "bad unit.service"}),
			wantError: "unit",
		},
		{
			name:      "systemd unit with leading hyphen",
			role:      roleWithChecks("web", catalog.Check{Kind: "systemd_active", Unit: "-x.service"}),
			wantError: "unit",
		},
		{
			name:      "systemd unit with leading dashes injection",
			role:      roleWithChecks("web", catalog.Check{Kind: "systemd_active", Unit: "--now.service"}),
			wantError: "unit",
		},
		{
			name:      "invalid http path",
			role:      roleWithChecks("web", catalog.Check{Kind: "http_get", Port: 9100, Path: "/health x", Expect: []int{200}}),
			wantError: "path",
		},
		{
			name:      "invalid http port",
			role:      roleWithChecks("web", catalog.Check{Kind: "http_get", Port: 70000, Path: "/health", Expect: []int{200}}),
			wantError: "port",
		},
		{
			name:      "invalid http scheme",
			role:      roleWithChecks("web", catalog.Check{Kind: "http_get", Scheme: "ftp", Port: 443, Path: "/", Expect: []int{200}}),
			wantError: "scheme",
		},
		{
			name:      "invalid listener port",
			role:      roleWithChecks("web", catalog.Check{Kind: "tcp_listen", Port: 0}),
			wantError: "port",
		},
		{
			name:      "invalid file path traversal",
			role:      roleWithChecks("web", catalog.Check{Kind: "file_sha256", Path: "/opt/../etc/passwd", SHA256: testRoleSHA}),
			wantError: "path",
		},
		{
			name:      "invalid file path relative",
			role:      roleWithChecks("web", catalog.Check{Kind: "file_sha256", Path: "opt/app", SHA256: testRoleSHA}),
			wantError: "path",
		},
		{
			name: "invalid reach IP",
			links: []topology.Link{
				{From: "node-1", To: "node-2", Proto: "tcp", Port: 80, ToIP: "not-an-ip"},
			},
			wantError: "IPv4",
		},
		{
			name: "invalid reach IPv6 address",
			links: []topology.Link{
				{From: "node-1", To: "node-2", Proto: "tcp", Port: 80, ToIP: "::1"},
			},
			wantError: "IPv4",
		},
		{
			name: "invalid reach port",
			links: []topology.Link{
				{From: "node-1", To: "node-2", Proto: "tcp", Port: 0, ToIP: "10.10.0.10"},
			},
			wantError: "port",
		},
		{
			// Rejection is the safer option: silently skipping cluster_members
			// would let an unverified cluster pass as verified.
			name:      "cluster_members rejected as unsupported",
			role:      roleWithChecks("web", catalog.Check{Kind: "cluster_members"}),
			wantError: "cluster_members",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			prober := newTopologyProber(nil)
			node := NodeInput{Name: "node-1", Spec: spec.VMSpec{}, Role: tt.role}
			_, err := EvaluateTopology(context.Background(), []NodeInput{node}, map[string]Prober{"node-1": prober}, tt.links, nil)
			if err == nil {
				t.Fatal("EvaluateTopology() succeeded, want validation error")
			}
			if !strings.Contains(err.Error(), tt.wantError) {
				t.Fatalf("EvaluateTopology() error = %v, want message containing %q", err, tt.wantError)
			}
			if len(prober.commands) != 0 {
				t.Fatalf("commands ran before rejection: %#v", prober.commands)
			}
		})
	}
}

func TestEvaluateTopologyReachChecks(t *testing.T) {
	reachCommand := "python3 -c 'import socket,sys; socket.create_connection((sys.argv[1], int(sys.argv[2])), 3).close()' 10.10.0.12 9100"
	link := topology.Link{From: "worker", To: "control", Capability: "metrics-endpoint", Proto: "tcp", Port: 9100, ToIP: "10.10.0.12"}
	nodes := []NodeInput{
		{Name: "worker", Spec: spec.VMSpec{}},
		{Name: "control", Spec: spec.VMSpec{}},
	}

	t.Run("reachable", func(t *testing.T) {
		worker := newTopologyProber(map[string]string{reachCommand: ""})
		control := newTopologyProber(nil)
		checks, err := EvaluateTopology(context.Background(), nodes, map[string]Prober{"worker": worker, "control": control}, []topology.Link{link}, nil)
		if err != nil {
			t.Fatalf("EvaluateTopology() error = %v", err)
		}
		check := findCheck(t, checks, "reach.worker->control:tcp/9100")
		if !check.Passed || check.Observed != "reachable" {
			t.Fatalf("reach check = %#v, want passed observed reachable", check)
		}
		if want := "tcp/9100 on control (10.10.0.12) reachable from worker"; check.Expected != want {
			t.Fatalf("reach expected = %q, want %q", check.Expected, want)
		}
		if worker.commands[len(worker.commands)-1] != reachCommand {
			t.Fatalf("reach command = %q, want %q", worker.commands[len(worker.commands)-1], reachCommand)
		}
	})

	t.Run("connection failed is a failed check", func(t *testing.T) {
		worker := newTopologyProber(nil)
		worker.commandErrs = map[string]error{reachCommand: &ssh.ExitError{}}
		control := newTopologyProber(nil)
		checks, err := EvaluateTopology(context.Background(), nodes, map[string]Prober{"worker": worker, "control": control}, []topology.Link{link}, nil)
		if err != nil {
			t.Fatalf("EvaluateTopology() error = %v", err)
		}
		check := findCheck(t, checks, "reach.worker->control:tcp/9100")
		if check.Passed || check.Observed != "connection failed" {
			t.Fatalf("reach check = %#v, want failed observed connection failed", check)
		}
	})

	t.Run("transport error names node", func(t *testing.T) {
		worker := newTopologyProber(nil)
		worker.commandErrs = map[string]error{reachCommand: errors.New("SSH session closed")}
		control := newTopologyProber(nil)
		checks, err := EvaluateTopology(context.Background(), nodes, map[string]Prober{"worker": worker, "control": control}, []topology.Link{link}, nil)
		if err == nil {
			t.Fatal("EvaluateTopology() succeeded, want transport error")
		}
		if !strings.Contains(err.Error(), "worker") {
			t.Fatalf("EvaluateTopology() error = %v, want failing node name", err)
		}
		if checks != nil {
			t.Fatalf("EvaluateTopology() checks = %#v, want nil on operational error", checks)
		}
	})

	t.Run("udp links are skipped", func(t *testing.T) {
		udpLink := link
		udpLink.Proto = "udp"
		udpLink.Port = 5353
		worker := newTopologyProber(nil)
		control := newTopologyProber(nil)
		checks, err := EvaluateTopology(context.Background(), nodes, map[string]Prober{"worker": worker, "control": control}, []topology.Link{udpLink}, nil)
		if err != nil {
			t.Fatalf("EvaluateTopology() error = %v", err)
		}
		for _, check := range checks {
			if strings.HasPrefix(check.ID, "reach.") {
				t.Fatalf("UDP link produced reach check: %#v", check)
			}
		}
		for _, command := range worker.commands {
			if strings.HasPrefix(command, "python3 -c ") {
				t.Fatalf("UDP link ran reach command: %q", command)
			}
		}
	})
}

func TestEvaluateTopologyOrderingPrefixingAndNoRole(t *testing.T) {
	betaRole := roleWithChecks("r", catalog.Check{Kind: "systemd_active", Unit: "svc.service"})
	alphaRole := roleWithChecks("r", catalog.Check{Kind: "systemd_active", Unit: "svc.service"})
	beta := newTopologyProber(map[string]string{
		"systemctl is-active svc.service": "active\n",
		"python3 -c 'import socket,sys; socket.create_connection((sys.argv[1], int(sys.argv[2])), 3).close()' 10.0.0.2 80": "",
	})
	alpha := newTopologyProber(map[string]string{
		"systemctl is-active svc.service": "active\n",
		"python3 -c 'import socket,sys; socket.create_connection((sys.argv[1], int(sys.argv[2])), 3).close()' 10.0.0.1 443": "",
	})
	links := []topology.Link{
		{From: "beta", To: "alpha", Proto: "tcp", Port: 80, ToIP: "10.0.0.2"},
		{From: "alpha", To: "beta", Proto: "tcp", Port: 443, ToIP: "10.0.0.1"},
	}
	nodes := []NodeInput{
		{Name: "beta", Spec: spec.VMSpec{}, Role: betaRole},
		{Name: "alpha", Spec: spec.VMSpec{}, Role: alphaRole},
	}
	probers := map[string]Prober{"beta": beta, "alpha": alpha}
	checks, err := EvaluateTopology(context.Background(), nodes, probers, links, nil)
	if err != nil {
		t.Fatalf("EvaluateTopology() error = %v", err)
	}
	v1IDs := []string{"fw.default_deny", "port.undeclared", "ssh.password_auth_off", "ssh.root_login_off"}
	wantIDs := make([]string, 0, 2*len(v1IDs)+2+len(links))
	for _, node := range []string{"beta", "alpha"} {
		for _, id := range v1IDs {
			wantIDs = append(wantIDs, node+"/"+id)
		}
		wantIDs = append(wantIDs, node+"/role.r.systemd.svc.service")
	}
	wantIDs = append(wantIDs, "reach.beta->alpha:tcp/80", "reach.alpha->beta:tcp/443")
	gotIDs := make([]string, len(checks))
	for i, check := range checks {
		gotIDs[i] = check.ID
	}
	if !reflect.DeepEqual(gotIDs, wantIDs) {
		t.Fatalf("check IDs =\n%q\nwant:\n%q", gotIDs, wantIDs)
	}
	repeated, err := EvaluateTopology(context.Background(), nodes, map[string]Prober{"beta": newTopologyProber(map[string]string{
		"systemctl is-active svc.service": "active\n",
		"python3 -c 'import socket,sys; socket.create_connection((sys.argv[1], int(sys.argv[2])), 3).close()' 10.0.0.2 80": "",
	}), "alpha": newTopologyProber(map[string]string{
		"systemctl is-active svc.service": "active\n",
		"python3 -c 'import socket,sys; socket.create_connection((sys.argv[1], int(sys.argv[2])), 3).close()' 10.0.0.1 443": "",
	})}, links, nil)
	if err != nil {
		t.Fatalf("second EvaluateTopology() error = %v", err)
	}
	if !reflect.DeepEqual(checks, repeated) {
		t.Fatal("EvaluateTopology returned different checks for identical input")
	}
}

func TestEvaluateTopologyNodeWithoutRole(t *testing.T) {
	prober := newTopologyProber(nil)
	nodes := []NodeInput{{Name: "bare", Spec: spec.VMSpec{}, Role: catalog.ResolvedRole{}}}
	checks, err := EvaluateTopology(context.Background(), nodes, map[string]Prober{"bare": prober}, nil, nil)
	if err != nil {
		t.Fatalf("EvaluateTopology() error = %v", err)
	}
	wantIDs := []string{
		"bare/fw.default_deny", "bare/port.undeclared", "bare/ssh.password_auth_off", "bare/ssh.root_login_off",
	}
	gotIDs := make([]string, len(checks))
	for i, check := range checks {
		gotIDs[i] = check.ID
	}
	if !reflect.DeepEqual(gotIDs, wantIDs) {
		t.Fatalf("check IDs = %q, want %q", gotIDs, wantIDs)
	}
}

func TestV1VerifyStillReturnsUnprefixedIDs(t *testing.T) {
	prober := newTopologyProber(nil)
	checks, err := Verify(context.Background(), spec.VMSpec{}, prober)
	if err != nil {
		t.Fatalf("Verify() error = %v", err)
	}
	wantIDs := []string{"fw.default_deny", "port.undeclared", "ssh.password_auth_off", "ssh.root_login_off"}
	gotIDs := make([]string, len(checks))
	for i, check := range checks {
		gotIDs[i] = check.ID
	}
	if !reflect.DeepEqual(gotIDs, wantIDs) {
		t.Fatalf("v1 check IDs = %q, want %q", gotIDs, wantIDs)
	}
}

func TestVerifyTopologyMatchesEvaluateTopology(t *testing.T) {
	nodes := []NodeInput{{Name: "bare", Spec: spec.VMSpec{}}}
	evaluated, err := EvaluateTopology(context.Background(), nodes, map[string]Prober{"bare": newTopologyProber(nil)}, nil, nil)
	if err != nil {
		t.Fatalf("EvaluateTopology() error = %v", err)
	}
	verified, err := VerifyTopology(context.Background(), nodes, map[string]Prober{"bare": newTopologyProber(nil)}, nil, nil)
	if err != nil {
		t.Fatalf("VerifyTopology() error = %v", err)
	}
	if !reflect.DeepEqual(evaluated, verified) {
		t.Fatalf("VerifyTopology() = %#v, want %#v", verified, evaluated)
	}
}
