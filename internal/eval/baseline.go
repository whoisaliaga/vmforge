package eval

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/whoisaliaga/vmforge/internal/build"
	"github.com/whoisaliaga/vmforge/internal/llm"
	"github.com/whoisaliaga/vmforge/internal/pipeline"
	"github.com/whoisaliaga/vmforge/internal/render"
	"github.com/whoisaliaga/vmforge/internal/runner"
	"github.com/whoisaliaga/vmforge/internal/spec"
	"github.com/whoisaliaga/vmforge/internal/verify"
	"gopkg.in/yaml.v3"
)

const defaultScriptTimeout = 5 * time.Minute

// BaselineArm evaluates one direct script generation without specs or retries.
type BaselineArm struct {
	generator     llm.ScriptGenerator
	options       pipeline.Options
	scriptTimeout time.Duration
}

// NewBaselineArm constructs the direct-script evaluation arm.
func NewBaselineArm(generator llm.ScriptGenerator, options pipeline.Options) *BaselineArm {
	return &BaselineArm{generator: generator, options: options, scriptTimeout: defaultScriptTimeout}
}

// Name returns the stable report identifier.
func (a *BaselineArm) Name() string { return "baseline" }

// Run generates and executes one script, then applies the reference spec's
// checks. A failed script is recorded, but verification still determines success.
func (a *BaselineArm) Run(ctx context.Context, prompt Prompt) (result PromptResult, returnErr error) {
	started := time.Now()
	defer func() { result.Duration = time.Since(started) }()
	result.ID = prompt.ID
	result.Arm = a.Name()
	result.Attempts = 1
	if a.generator == nil {
		return result, fmt.Errorf("script generator is required")
	}

	var usageBefore llm.TokenUsage
	usageReporter, reportsUsage := a.generator.(llm.UsageReporter)
	if reportsUsage {
		usageBefore = usageReporter.Usage()
	}
	script, err := a.generator.GenerateScript(ctx, prompt.Text)
	if reportsUsage {
		usageAfter := usageReporter.Usage()
		result.TokensIn = usageAfter.TokensIn - usageBefore.TokensIn
		result.TokensOut = usageAfter.TokensOut - usageBefore.TokensOut
		result.CacheTokens = usageAfter.CacheTokens - usageBefore.CacheTokens
		model := ""
		if identified, ok := a.generator.(llm.ModelIdentifier); ok {
			model = identified.Model()
		}
		usage := llm.TokenUsage{TokensIn: result.TokensIn, TokensOut: result.TokensOut, CacheTokens: result.CacheTokens}
		if cost, ok := llm.CostUSD(usage, model); ok {
			result.CostUSD = &cost
		}
	}
	if err != nil {
		return result, fmt.Errorf("generate baseline script: %w", err)
	}

	verified, scriptErr, err := a.runInVM(ctx, prompt.Reference, script)
	if scriptErr != nil {
		result.Error = scriptErr.Error()
	}
	if err != nil {
		return result, err
	}
	result.Verified = verified
	result.FirstAttemptSuccess = verified
	return result, nil
}

func (a *BaselineArm) runInVM(ctx context.Context, reference spec.VMSpec, script string) (verified bool, scriptErr error, returnErr error) {
	workDir, cleanup, err := baselineWorkDir(a.options.WorkDir)
	if err != nil {
		return false, nil, err
	}
	defer cleanup()
	cacheDir := a.options.CacheDir
	if cacheDir == "" {
		cacheDir, err = build.DefaultCacheDir()
		if err != nil {
			return false, nil, fmt.Errorf("resolve baseline cache directory: %w", err)
		}
	}
	key, err := pipeline.GenerateBuildKey(workDir)
	if err != nil {
		return false, nil, err
	}
	defer func() { _ = os.Remove(key.PrivateKeyPath) }()
	instanceID, err := pipeline.NewInstanceID()
	if err != nil {
		return false, nil, err
	}
	seed, err := baselineSeed(reference, key.PublicKey, instanceID)
	if err != nil {
		return false, nil, err
	}
	seedISOPath := filepath.Join(workDir, "seed.iso")
	if err := build.WriteSeedISO(seedISOPath, seed); err != nil {
		return false, nil, err
	}
	base, ok := build.Catalog[reference.Base]
	if !ok {
		return false, nil, fmt.Errorf("unknown base image %q", reference.Base)
	}
	basePath, err := build.EnsureBase(ctx, cacheDir, base)
	if err != nil {
		return false, nil, err
	}
	overlayPath := filepath.Join(workDir, "overlay.qcow2")
	if err := build.CreateOverlay(basePath, overlayPath); err != nil {
		return false, nil, err
	}
	extraForwards, hostForwards, err := pipeline.ComputeHostForwards(reference)
	if err != nil {
		return false, nil, err
	}

	vm, err := runner.Start(ctx, runner.Options{
		OverlayPath:       overlayPath,
		SeedISOPath:       seedISOPath,
		CPUs:              reference.Resources.CPUs,
		MemoryMB:          reference.Resources.MemoryMB,
		SSHUser:           "vmforge",
		SSHKeyPath:        key.PrivateKeyPath,
		ExtraHostForwards: extraForwards,
		SerialLogPath:     filepath.Join(workDir, "serial.log"),
		// The hand-built baseline seed has no actions interpreter.
		RequireActionsMarker: false,
	})
	if err != nil {
		return false, nil, fmt.Errorf("start baseline VM: %w", err)
	}
	defer func() {
		if err := vm.Stop(); err != nil {
			returnErr = errors.Join(returnErr, fmt.Errorf("stop baseline VM: %w", err))
		}
	}()
	if err := vm.WaitReady(ctx); err != nil {
		return false, nil, err
	}

	timeout := a.scriptTimeout
	if timeout <= 0 {
		timeout = defaultScriptTimeout
	}
	scriptCtx, cancel := context.WithTimeout(ctx, timeout)
	_, scriptErr = vm.RunStdin(scriptCtx, "sudo bash -s", strings.NewReader(script))
	cancel()
	if scriptErr != nil {
		scriptErr = fmt.Errorf("execute baseline script: %w", scriptErr)
	}

	// Like the declarative renderer, authorize the ephemeral verification key
	// for each requested account without creating or configuring that account.
	keyScript := verificationKeyScript(reference.Users, key.PublicKey)
	if _, err := vm.RunStdin(ctx, "sudo bash -s", strings.NewReader(keyScript)); err != nil {
		return false, scriptErr, fmt.Errorf("authorize baseline verification key: %w", err)
	}
	prober, err := verify.NewVMProber(vm, key.PrivateKeyPath, "", hostForwards)
	if err != nil {
		return false, scriptErr, fmt.Errorf("create baseline VM prober: %w", err)
	}
	checks, err := verify.Verify(ctx, reference, sudoObservationProber{VMProber: prober})
	if err != nil {
		return false, scriptErr, fmt.Errorf("verify baseline image: %w", err)
	}
	return checksPassed(checks), scriptErr, nil
}

func baselineWorkDir(configured string) (string, func(), error) {
	if configured != "" {
		if err := os.MkdirAll(configured, 0o755); err != nil {
			return "", func() {}, fmt.Errorf("create baseline work directory: %w", err)
		}
	}
	dir, err := os.MkdirTemp(configured, "vmforge-baseline-")
	if err != nil {
		return "", func() {}, fmt.Errorf("create baseline work directory: %w", err)
	}
	return dir, func() { _ = os.RemoveAll(dir) }, nil
}

type baselineUserData struct {
	Hostname        string         `yaml:"hostname"`
	DisableRoot     bool           `yaml:"disable_root"`
	SSHPasswordAuth bool           `yaml:"ssh_pwauth"`
	Users           []baselineUser `yaml:"users"`
}

type baselineUser struct {
	Name              string   `yaml:"name"`
	SSHAuthorizedKeys []string `yaml:"ssh_authorized_keys"`
	Sudo              string   `yaml:"sudo"`
}

type baselineMetadata struct {
	InstanceID    string `yaml:"instance-id"`
	LocalHostname string `yaml:"local-hostname"`
}

type baselineNetwork struct {
	Version   int                         `yaml:"version"`
	Ethernets map[string]baselineEthernet `yaml:"ethernets"`
}

type baselineEthernet struct {
	DHCP4     bool     `yaml:"dhcp4,omitempty"`
	Addresses []string `yaml:"addresses,omitempty"`
}

func baselineSeed(reference spec.VMSpec, buildPublicKey, instanceID string) (render.Seed, error) {
	if !spec.ValidSSHPublicKey(buildPublicKey) {
		return render.Seed{}, fmt.Errorf("invalid baseline build public key")
	}
	if instanceID == "" {
		return render.Seed{}, fmt.Errorf("baseline instance ID is required")
	}
	userData, err := yaml.Marshal(baselineUserData{
		Hostname:        "vmforge-baseline",
		DisableRoot:     true,
		SSHPasswordAuth: false,
		Users: []baselineUser{{
			Name:              "vmforge",
			SSHAuthorizedKeys: []string{buildPublicKey},
			Sudo:              "ALL=(ALL) NOPASSWD:ALL",
		}},
	})
	if err != nil {
		return render.Seed{}, fmt.Errorf("render baseline user-data: %w", err)
	}
	metadata, err := yaml.Marshal(baselineMetadata{InstanceID: instanceID, LocalHostname: "vmforge-baseline"})
	if err != nil {
		return render.Seed{}, fmt.Errorf("render baseline metadata: %w", err)
	}
	seed := render.Seed{UserData: append([]byte("#cloud-config\n"), userData...), MetaData: metadata}
	if len(reference.Network.Interfaces) == 0 {
		return seed, nil
	}
	ethernets := make(map[string]baselineEthernet, len(reference.Network.Interfaces))
	for _, iface := range reference.Network.Interfaces {
		config := baselineEthernet{}
		if iface.Mode == "dhcp" {
			config.DHCP4 = true
		} else {
			config.Addresses = []string{iface.Address}
		}
		ethernets[iface.Name] = config
	}
	seed.NetworkConfig, err = yaml.Marshal(baselineNetwork{Version: 2, Ethernets: ethernets})
	if err != nil {
		return render.Seed{}, fmt.Errorf("render baseline network config: %w", err)
	}
	return seed, nil
}

func verificationKeyScript(users []spec.User, publicKey string) string {
	var script strings.Builder
	script.WriteString("set -eu\n")
	for _, user := range users {
		quotedUser := shellQuote(user.Name)
		script.WriteString("if id -- " + quotedUser + " >/dev/null 2>&1; then\n")
		script.WriteString("  home=\"$(getent passwd " + quotedUser + " | cut -d: -f6)\"\n")
		script.WriteString("  if test -n \"$home\"; then\n")
		script.WriteString("    install -d -m 700 -o " + quotedUser + " -g " + quotedUser + " \"$home/.ssh\"\n")
		script.WriteString("    touch \"$home/.ssh/authorized_keys\"\n")
		script.WriteString("    grep -qxF " + shellQuote(publicKey) + " \"$home/.ssh/authorized_keys\" || printf '%s\\n' " + shellQuote(publicKey) + " >> \"$home/.ssh/authorized_keys\"\n")
		script.WriteString("    chown " + quotedUser + ":" + quotedUser + " \"$home/.ssh/authorized_keys\"\n")
		script.WriteString("    chmod 600 \"$home/.ssh/authorized_keys\"\n")
		script.WriteString("  fi\n")
		script.WriteString("fi\n")
	}
	return script.String()
}

type sudoObservationProber struct {
	*verify.VMProber
}

func (p sudoObservationProber) Run(ctx context.Context, command string) (string, error) {
	return p.VMProber.Run(ctx, "sudo bash -c "+shellQuote(command))
}

func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", `'"'"'`) + "'"
}

func checksPassed(checks []verify.Check) bool {
	for _, check := range checks {
		if !check.Passed {
			return false
		}
	}
	return true
}
