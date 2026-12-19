package verify

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/judainho/vmforge/internal/spec"
)

func TestVerifyWithFakeProber(t *testing.T) {
	input := fullSpec()
	prober := newFakeProber()
	prober.outputs = map[string]string{
		"dpkg-query -W -f='${Status}' -- 'nginx' 2>/dev/null || true":     "install ok installed",
		"dpkg-query -W -f='${Status}' -- 'docker.io' 2>/dev/null || true": "install ok installed",
		"id -- 'deploy' 2>/dev/null || true":                              "uid=1000(deploy) gid=1000(deploy) groups=1000(deploy)",
		"id -nG -- 'deploy' 2>/dev/null || true":                          "deploy",
		"cat '/home/deploy/.ssh/authorized_keys' 2>/dev/null || true":     testKeyDeploy + "\n",
		"systemctl is-active 'nginx.service' 2>/dev/null || true":         "active\n",
		"systemctl is-active 'ssh.service' 2>/dev/null || true":           "active\n",
		"ss -tln": "State Recv-Q Send-Q Local Address:Port Peer Address:Port Process\n" +
			"LISTEN 0 128 0.0.0.0:22 0.0.0.0:*\n" +
			"LISTEN 0 128 [::]:443 [::]:*\n" +
			"LISTEN 0 128 127.0.0.53%lo:53 0.0.0.0:*\n" +
			"LISTEN 0 128 [::1]:9000 [::]:*\n",
		"ss -uln": "State Recv-Q Send-Q Local Address:Port Peer Address:Port Process\n" +
			"UNCONN 0 0 10.0.2.15:53 0.0.0.0:*\n" +
			"UNCONN 0 0 127.0.0.53%lo:53 0.0.0.0:*\n",
		"ip -j link": `[{"ifname":"lo","operstate":"UNKNOWN","flags":["LOOPBACK","UP"]},{"ifname":"eth0","operstate":"UP","flags":["BROADCAST","UP"]}]`,
		"ip -j addr": `[{"ifname":"eth0","addr_info":[{"family":"inet","local":"10.0.2.15","prefixlen":24},{"family":"inet6","local":"fe80::1","prefixlen":64}]}]`,
	}
	prober.passwordAccepted = false
	prober.rootAccepted = false
	prober.keyLogin = map[string]bool{"deploy": true}
	prober.reachable = map[string]bool{"tcp/22": true, "tcp/443": true, "udp/53": true}
	prober.defaultDenyReachable = false

	checks, err := Verify(context.Background(), input, prober)
	if err != nil {
		t.Fatalf("Verify() error = %v", err)
	}
	for _, check := range checks {
		if !check.Passed {
			t.Errorf("%s failed: expected %q, observed %q", check.ID, check.Expected, check.Observed)
		}
	}
	if got, want := len(checks), 20; got != want {
		t.Errorf("Verify() returned %d checks, want %d", got, want)
	}
	if !reflect.DeepEqual(prober.passwordUsers, []string{"deploy"}) {
		t.Errorf("password probe users = %q, want [deploy]", prober.passwordUsers)
	}
	if !reflect.DeepEqual(prober.keyUsers, []string{"deploy"}) {
		t.Errorf("key login users = %q, want [deploy]", prober.keyUsers)
	}
	if prober.rootProbes != 1 || prober.defaultDenyProbes != 1 {
		t.Errorf("root/default-deny probes = %d/%d, want 1/1", prober.rootProbes, prober.defaultDenyProbes)
	}
	if !reflect.DeepEqual(prober.defaultDenyDeclared, input.Firewall.Allow) {
		t.Errorf("default-deny declared rules = %#v, want %#v", prober.defaultDenyDeclared, input.Firewall.Allow)
	}
}

func TestObserveBuildsCompleteSnapshot(t *testing.T) {
	input := fullSpec()
	input.Users[0].Sudo = true
	prober := newFakeProber()
	prober.outputs = map[string]string{
		"dpkg-query -W -f='${Status}' -- 'nginx' 2>/dev/null || true":     "install ok installed\n",
		"dpkg-query -W -f='${Status}' -- 'docker.io' 2>/dev/null || true": "deinstall ok config-files\n",
		"id -- 'deploy' 2>/dev/null || true":                              "uid=1000(deploy)",
		"id -nG -- 'deploy' 2>/dev/null || true":                          "deploy sudo docker\n",
		"cat '/home/deploy/.ssh/authorized_keys' 2>/dev/null || true":     "# managed\n" + testKeyDeploy + "\n",
		"systemctl is-active 'nginx.service' 2>/dev/null || true":         "activating\n",
		"systemctl is-active 'ssh.service' 2>/dev/null || true":           "active\n",
		"ss -tln": "State Recv-Q Send-Q Local Address:Port Peer Address:Port Process\n" +
			"LISTEN 0 128 127.0.0.1:8080 0.0.0.0:*\n",
		"ss -uln": "State Recv-Q Send-Q Local Address:Port Peer Address:Port Process\n" +
			"UNCONN 0 0 [::]:53 [::]:*\n",
		"ip -j link": `[{"ifname":"eth0","flags":["UP"]}]`,
		"ip -j addr": `[{"ifname":"eth0","addr_info":[{"local":"192.0.2.20","prefixlen":26}]}]`,
	}
	prober.keyLogin = map[string]bool{"deploy": false}
	prober.passwordAccepted = true
	prober.rootAccepted = true
	prober.reachable = map[string]bool{"tcp/22": false, "tcp/443": true, "udp/53": false}
	prober.defaultDenyReachable = true

	obs, err := Observe(context.Background(), input, prober)
	if err != nil {
		t.Fatalf("Observe() error = %v", err)
	}
	if got := obs.Packages["docker.io"].Status; got != "deinstall ok config-files" {
		t.Errorf("docker.io status = %q", got)
	}
	if got := obs.Users["deploy"]; !got.Exists || !reflect.DeepEqual(got.Groups, []string{"deploy", "sudo", "docker"}) || len(got.AuthorizedKeys) != 2 || got.KeyLogin {
		t.Errorf("deploy observation = %#v", got)
	}
	if got := obs.Services["nginx.service"].State; got != "activating" {
		t.Errorf("nginx state = %q, want activating", got)
	}
	wantListeners := []Listener{
		{Port: 8080, Proto: "tcp", Scope: "loopback"},
		{Port: 53, Proto: "udp", Scope: "any"},
	}
	if !reflect.DeepEqual(obs.Listeners, wantListeners) {
		t.Errorf("listeners = %#v, want %#v", obs.Listeners, wantListeners)
	}
	if got := obs.Interfaces["eth0"]; !got.Exists || !got.Up || !reflect.DeepEqual(got.Addresses, []string{"192.0.2.20/26"}) {
		t.Errorf("eth0 observation = %#v", got)
	}
	if !obs.PasswordAuthAccepted || !obs.RootLoginAccepted || !obs.DefaultDenyProbeReachable {
		t.Errorf("behavioral observations were not retained: %#v", obs)
	}
	if !reflect.DeepEqual(obs.Reachable, prober.reachable) {
		t.Errorf("reachability = %#v, want %#v", obs.Reachable, prober.reachable)
	}
}

func TestObservePropagatesCommandAndProbeErrors(t *testing.T) {
	t.Run("command", func(t *testing.T) {
		prober := newFakeProber()
		prober.outputs = map[string]string{}
		prober.runErr = errors.New("SSH disconnected")
		_, err := Observe(context.Background(), spec.VMSpec{Packages: []string{"nginx"}}, prober)
		if err == nil || !strings.Contains(err.Error(), "observe package nginx") {
			t.Fatalf("Observe() error = %v, want package context", err)
		}
	})

	t.Run("behavioral probe", func(t *testing.T) {
		prober := newFakeProber()
		prober.outputs = map[string]string{
			"id -- 'deploy' 2>/dev/null || true":                          "",
			"id -nG -- 'deploy' 2>/dev/null || true":                      "",
			"cat '/home/deploy/.ssh/authorized_keys' 2>/dev/null || true": "",
			"ss -tln":    "",
			"ss -uln":    "",
			"ip -j link": `[]`,
			"ip -j addr": `[]`,
		}
		prober.passwordErr = errors.New("SSH disconnected")
		_, err := Observe(context.Background(), spec.VMSpec{Users: []spec.User{{Name: "deploy"}}}, prober)
		if err == nil || !strings.Contains(err.Error(), "password authentication") {
			t.Fatalf("Observe() error = %v, want password probe context", err)
		}
	})
}

type fakeProber struct {
	outputs              map[string]string
	commands             []string
	runErr               error
	passwordAccepted     bool
	passwordUsers        []string
	passwordErr          error
	rootAccepted         bool
	rootProbes           int
	rootErr              error
	keyLogin             map[string]bool
	keyUsers             []string
	keyErr               error
	reachable            map[string]bool
	reachabilityErr      error
	defaultDenyReachable bool
	defaultDenyProbes    int
	defaultDenyDeclared  []spec.FirewallRule
	defaultDenyErr       error
}

func newFakeProber() *fakeProber {
	return &fakeProber{keyLogin: map[string]bool{}, reachable: map[string]bool{}}
}

func (p *fakeProber) Run(_ context.Context, command string) (string, error) {
	p.commands = append(p.commands, command)
	if p.runErr != nil {
		return "", p.runErr
	}
	output, ok := p.outputs[command]
	if !ok {
		return "", errors.New("unexpected command: " + command)
	}
	return output, nil
}

func (p *fakeProber) PasswordAuthAccepted(_ context.Context, user string) (bool, error) {
	p.passwordUsers = append(p.passwordUsers, user)
	return p.passwordAccepted, p.passwordErr
}

func (p *fakeProber) RootLoginAccepted(context.Context) (bool, error) {
	p.rootProbes++
	return p.rootAccepted, p.rootErr
}

func (p *fakeProber) KeyLoginAccepted(_ context.Context, user string) (bool, error) {
	p.keyUsers = append(p.keyUsers, user)
	return p.keyLogin[user], p.keyErr
}

func (p *fakeProber) Reachable(_ context.Context, proto string, port int) (bool, error) {
	return p.reachable[portID(proto, port)], p.reachabilityErr
}

func (p *fakeProber) DefaultDenyReachable(_ context.Context, declared []spec.FirewallRule) (bool, error) {
	p.defaultDenyProbes++
	p.defaultDenyDeclared = append([]spec.FirewallRule(nil), declared...)
	return p.defaultDenyReachable, p.defaultDenyErr
}
