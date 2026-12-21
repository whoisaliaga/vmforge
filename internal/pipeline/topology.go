package pipeline

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/whoisaliaga/vmforge/internal/build"
	"github.com/whoisaliaga/vmforge/internal/catalog"
	"github.com/whoisaliaga/vmforge/internal/llm"
	"github.com/whoisaliaga/vmforge/internal/manifest"
	"github.com/whoisaliaga/vmforge/internal/network"
	"github.com/whoisaliaga/vmforge/internal/policy"
	"github.com/whoisaliaga/vmforge/internal/render"
	"github.com/whoisaliaga/vmforge/internal/runner"
	"github.com/whoisaliaga/vmforge/internal/spec"
	"github.com/whoisaliaga/vmforge/internal/topology"
	"github.com/whoisaliaga/vmforge/internal/verify"
)

const defaultTopologyMaxParallel = 3

// TopologyOptions configures the multi-VM topology pipeline.
type TopologyOptions struct {
	CacheDir    string
	WorkDir     string
	OutputDir   string
	Catalog     *catalog.Catalog
	Host        *policy.Host
	Limits      policy.TopologyLimits
	MaxParallel int
	Prompt      string
	Model       string
	Usage       llm.TokenUsage
	CostUSD     *float64
	Retries     int
	// CompressImages stores flattened node images as zstd-compressed qcow2. It is
	// off by default so topology images match the v1 format; enable it only when
	// the output directory is small (for example a RAM-backed tmpfs).
	CompressImages bool
	// WaitTimeout bounds VM readiness for live and as-built boots. Zero uses the
	// runner's measured default hard timeout.
	WaitTimeout time.Duration
	// Templates overrides the embedded role template filesystem. It is nil by
	// default so builds use render.TemplateFS().
	Templates fs.FS
}

// TopologyResult identifies the artifacts and verification verdict of a topology.
type TopologyResult struct {
	Dir             string
	ManifestPath    string
	Checks          []verify.Check
	AsBuiltChecks   []verify.Check
	Verified        bool
	AsBuiltVerified bool
	Manifest        manifest.TopologyManifest
}

// EffectiveVMSpec builds the v1-compatible VMSpec of an expanded topology node
// from its role recipe: role packages, systemd_enable services, and exposed
// ports (plus SSH) in the firewall. Topology NICs are never part of the spec;
// they are rendered as ExtraNICs and verified as topology NICs.
func EffectiveVMSpec(node topology.ExpandedNode, resolvedRoles ...catalog.ResolvedRole) (spec.VMSpec, error) {
	if len(resolvedRoles) == 0 {
		return spec.VMSpec{}, fmt.Errorf("node %q: resolved role is required", node.Name)
	}
	roleNames := node.RoleNames()
	if len(roleNames) == 0 {
		return spec.VMSpec{}, fmt.Errorf("node %q: node has no roles", node.Name)
	}
	if len(resolvedRoles) != len(roleNames) {
		return spec.VMSpec{}, fmt.Errorf("node %q: got %d resolved roles, want %d", node.Name, len(resolvedRoles), len(roleNames))
	}
	for i, resolved := range resolvedRoles {
		if resolved.Role.Role == "" {
			return spec.VMSpec{}, fmt.Errorf("node %q: resolved role is required", node.Name)
		}
		if resolved.Role.Role != roleNames[i] {
			return spec.VMSpec{}, fmt.Errorf("node %q: resolved role %q does not match node role %q", node.Name, resolved.Role.Role, roleNames[i])
		}
	}
	merged, err := catalog.MergeRoles(resolvedRoles)
	if err != nil {
		return spec.VMSpec{}, fmt.Errorf("node %q: %w", node.Name, err)
	}
	role := merged.Role

	var packages []string
	seenPackages := make(map[string]struct{}, len(role.Packages))
	for _, name := range role.Packages {
		if _, exists := seenPackages[name]; exists {
			continue
		}
		seenPackages[name] = struct{}{}
		packages = append(packages, name)
	}

	var services []string
	seenServices := make(map[string]struct{})
	for _, action := range role.Actions {
		if action.Do != "systemd_enable" {
			continue
		}
		service := strings.TrimSuffix(action.Unit, ".service")
		if _, exists := seenServices[service]; exists {
			continue
		}
		seenServices[service] = struct{}{}
		services = append(services, service)
	}

	allow := []spec.FirewallRule{{Port: 22, Proto: "tcp"}}
	seenRules := map[[2]any]struct{}{[2]any{22, "tcp"}: struct{}{}}
	for _, exposed := range role.Expose {
		key := [2]any{exposed.Port, exposed.Proto}
		if _, exists := seenRules[key]; exists {
			continue
		}
		seenRules[key] = struct{}{}
		allow = append(allow, spec.FirewallRule{Port: exposed.Port, Proto: exposed.Proto})
	}

	effective := spec.VMSpec{
		Name: node.Name,
		Base: spec.SupportedBase,
		Resources: spec.Resources{
			CPUs:     node.Resources.CPUs,
			MemoryMB: node.Resources.MemoryMB,
			DiskGB:   node.Resources.DiskGB,
		},
		Packages: packages,
		Users:    []spec.User{{Name: "deploy", Sudo: false}},
		Services: services,
		Firewall: spec.Firewall{Default: "deny", Allow: allow},
		Network:  spec.Network{Interfaces: []spec.Interface{{Name: "eth0", Mode: "dhcp"}}},
	}
	if validationErrors := spec.Validate(effective); len(validationErrors) != 0 {
		return spec.VMSpec{}, fmt.Errorf("node %q: effective VM spec is invalid: %v", node.Name, validationErrors)
	}
	return effective, nil
}

// TopologyNICs derives the Linux NIC declarations (net0, net1, ... in
// attachment order) with the MAC and static CIDR address assigned by Expand.
func TopologyNICs(node topology.ExpandedNode) ([]render.NIC, error) {
	nics := make([]render.NIC, 0, len(node.Networks))
	for i, attachment := range node.Networks {
		address, err := hostCIDR(attachment.IP, attachment.CIDR)
		if err != nil {
			return nil, fmt.Errorf("node %q network %q: %w", node.Name, attachment.Network, err)
		}
		nics = append(nics, render.NIC{
			MAC:     attachment.MAC,
			Name:    fmt.Sprintf("net%d", i),
			Address: address,
		})
	}
	return nics, nil
}

func hostCIDR(ip, networkCIDR string) (string, error) {
	parsedIP := net.ParseIP(ip)
	if parsedIP == nil || parsedIP.To4() == nil {
		return "", fmt.Errorf("invalid IPv4 address %q", ip)
	}
	_, ipnet, err := net.ParseCIDR(networkCIDR)
	if err != nil {
		return "", fmt.Errorf("invalid CIDR %q: %w", networkCIDR, err)
	}
	ones, bits := ipnet.Mask.Size()
	if bits != 32 {
		return "", fmt.Errorf("CIDR %q is not IPv4", networkCIDR)
	}
	return fmt.Sprintf("%s/%d", parsedIP.To4().String(), ones), nil
}

func topologyLimitsAreZero(limits policy.TopologyLimits) bool {
	perNode := limits.PerNode
	return limits.MemoryReserveMB == 0 &&
		limits.CPUOvercommit == 0 &&
		limits.MaxNodes == 0 &&
		perNode.MaxCPUs == 0 &&
		perNode.MaxMemoryMB == 0 &&
		perNode.MaxDiskGB == 0 &&
		len(perNode.AllowedPackages) == 0
}

type topologyNodePlan struct {
	node         topology.ExpandedNode
	roles        []catalog.ResolvedRole
	spec         spec.VMSpec
	nics         []render.NIC
	seedISOPath  string
	overlayPath  string
	serialLog    string
	sshPort      int
	forwards     []string
	hostForwards map[int]int
}

func topologyRunnerOptions(plan *topologyNodePlan, keyPath string, extraNICs []runner.NIC, waitTimeout time.Duration) runner.Options {
	return runner.Options{
		OverlayPath:          plan.overlayPath,
		SeedISOPath:          plan.seedISOPath,
		CPUs:                 plan.node.Resources.CPUs,
		MemoryMB:             plan.node.Resources.MemoryMB,
		SSHUser:              plan.spec.Users[0].Name,
		SSHKeyPath:           keyPath,
		SSHPort:              plan.sshPort,
		ExtraHostForwards:    plan.forwards,
		ExtraNICs:            extraNICs,
		SerialLogPath:        plan.serialLog,
		WaitTimeout:          waitTimeout,
		RequireActionsMarker: true,
	}
}

type topologyNetworkRuntime struct {
	sw        *network.Switch
	endpoints map[string]string
}

// RunTopology builds, boots, verifies, flattens, and records every node of a
// multi-VM topology. Failed checks produce a non-verified result; validation,
// budget, readiness, and operational failures return an error.
func RunTopology(ctx context.Context, top topology.Topology, opts TopologyOptions) (result TopologyResult, returnErr error) {
	totalStart := time.Now()

	cat := opts.Catalog
	if cat == nil {
		defaultCatalog, err := catalog.Default()
		if err != nil {
			return TopologyResult{}, fmt.Errorf("load default catalog: %w", err)
		}
		cat = defaultCatalog
	}
	if validationErrors := topology.Validate(top, cat); len(validationErrors) != 0 {
		return TopologyResult{}, fmt.Errorf("invalid topology %q: %v", top.Name, validationErrors)
	}
	expanded, err := topology.Expand(top, cat)
	if err != nil {
		return TopologyResult{}, fmt.Errorf("expand topology %q: %w", top.Name, err)
	}

	resolvedBase, workCleanup, err := resolveOptions(Options{
		CacheDir:  opts.CacheDir,
		WorkDir:   opts.WorkDir,
		OutputDir: opts.OutputDir,
	})
	if err != nil {
		return TopologyResult{}, err
	}
	defer workCleanup()
	defer func() { _ = os.Remove(resolvedBase.WorkDir) }()

	limits := opts.Limits
	if topologyLimitsAreZero(limits) {
		limits = policy.DefaultTopologyLimits()
	}
	host := policy.Host{}
	if opts.Host != nil {
		host = *opts.Host
	} else {
		if _, statErr := os.Stat(resolvedBase.WorkDir); os.IsNotExist(statErr) {
			if err := os.MkdirAll(resolvedBase.WorkDir, 0o700); err != nil {
				return TopologyResult{}, fmt.Errorf("create topology work directory: %w", err)
			}
		}
		measured, err := policy.ReadHost(resolvedBase.WorkDir)
		if err != nil {
			return TopologyResult{}, fmt.Errorf("read host resources: %w", err)
		}
		host = measured
	}
	nodeResources := make([]policy.NodeResources, 0, len(expanded))
	for _, node := range expanded {
		nodeResources = append(nodeResources, policy.NodeResources{
			Name:     node.Name,
			CPUs:     node.Resources.CPUs,
			MemoryMB: node.Resources.MemoryMB,
			DiskGB:   node.Resources.DiskGB,
		})
	}
	if violations := policy.Default().CheckTopology(nodeResources, host, limits); len(violations) != 0 {
		parts := make([]string, 0, len(violations))
		for _, violation := range violations {
			parts = append(parts, fmt.Sprintf("%s: %s", violation.Field, violation.Message))
		}
		return TopologyResult{}, fmt.Errorf("topology %q violates host budget: %s", top.Name, strings.Join(parts, "; "))
	}

	links, err := topology.Links(expanded, cat)
	if err != nil {
		return TopologyResult{}, fmt.Errorf("derive topology links %q: %w", top.Name, err)
	}
	bootWaves := topology.BootOrder(expanded)

	resolvedRoles := make([][]catalog.ResolvedRole, len(expanded))
	var allResolvedRoles []catalog.ResolvedRole
	for i, node := range expanded {
		resolved, err := topology.ResolveNodeRoles(node, cat)
		if err != nil {
			return TopologyResult{}, err
		}
		resolvedRoles[i] = resolved
		allResolvedRoles = append(allResolvedRoles, resolved...)
	}

	if err := os.MkdirAll(resolvedBase.WorkDir, 0o700); err != nil {
		return TopologyResult{}, fmt.Errorf("create topology work directory: %w", err)
	}
	topoWorkDir, err := os.MkdirTemp(resolvedBase.WorkDir, "topology-")
	if err != nil {
		return TopologyResult{}, fmt.Errorf("create topology work directory: %w", err)
	}
	defer func() { _ = os.RemoveAll(topoWorkDir) }()
	key, err := generateBuildKey(topoWorkDir)
	if err != nil {
		return TopologyResult{}, err
	}
	defer func() { _ = os.Remove(key.PrivateKeyPath) }()
	secrets, err := GenerateSecrets(allResolvedRoles)
	if err != nil {
		return TopologyResult{}, fmt.Errorf("generate topology secrets: %w", err)
	}
	templates := opts.Templates
	if templates == nil {
		templates = render.TemplateFS()
	}

	var (
		fleet      *runner.Fleet
		switchList []*network.Switch
	)
	stopFleet := func() error {
		if fleet == nil {
			return nil
		}
		err := fleet.Stop()
		fleet = nil
		return err
	}
	closeSwitches := func() error {
		var errs []error
		for _, sw := range switchList {
			if err := sw.Close(); err != nil {
				errs = append(errs, err)
			}
		}
		switchList = nil
		return errors.Join(errs...)
	}
	defer func() {
		if err := stopFleet(); err != nil {
			returnErr = errors.Join(returnErr, fmt.Errorf("stop topology fleet: %w", err))
		}
		if err := closeSwitches(); err != nil {
			returnErr = errors.Join(returnErr, fmt.Errorf("close topology switches: %w", err))
		}
	}()

	buildStart := time.Now()
	base, ok := build.Catalog[spec.SupportedBase]
	if !ok {
		return TopologyResult{}, fmt.Errorf("unknown base image %q", spec.SupportedBase)
	}
	basePath, err := build.EnsureBase(ctx, resolvedBase.CacheDir, base)
	if err != nil {
		return TopologyResult{}, fmt.Errorf("ensure base image %q: %w", base.Name, err)
	}

	plans := make(map[string]*topologyNodePlan, len(expanded))
	allocator := newHostPortAllocator()
	defer func() { _ = allocator.release() }()
	for i, node := range expanded {
		roles := resolvedRoles[i]
		roleArtifacts, err := buildNodeRoleArtifacts(node, roles, expanded, links, secrets, templates)
		if err != nil {
			return TopologyResult{}, err
		}
		effectiveSpec, err := EffectiveVMSpec(node, roles...)
		if err != nil {
			return TopologyResult{}, err
		}
		if validationErrors := spec.Validate(effectiveSpec); len(validationErrors) != 0 {
			return TopologyResult{}, fmt.Errorf("node %q: invalid effective VM spec: %v", node.Name, validationErrors)
		}
		if violations := policy.Default().Check(effectiveSpec); len(violations) != 0 {
			return TopologyResult{}, fmt.Errorf("node %q: effective VM spec violates security policy: %v", node.Name, violations)
		}
		nics, err := TopologyNICs(node)
		if err != nil {
			return TopologyResult{}, err
		}
		instanceID, err := newInstanceID()
		if err != nil {
			return TopologyResult{}, err
		}
		seed, err := render.Render(effectiveSpec, render.Options{
			BuildPublicKey: key.PublicKey,
			InstanceID:     instanceID,
			ExtraNICs:      nics,
			Role:           &roleArtifacts,
		})
		if err != nil {
			return TopologyResult{}, fmt.Errorf("node %q: render NoCloud seed: %w", node.Name, err)
		}
		nodeWorkDir := filepath.Join(topoWorkDir, "nodes", node.Name)
		if err := os.MkdirAll(nodeWorkDir, 0o755); err != nil {
			return TopologyResult{}, fmt.Errorf("node %q: create work directory: %w", node.Name, err)
		}
		seedISOPath := filepath.Join(nodeWorkDir, "seed.iso")
		if err := build.WriteSeedISO(seedISOPath, seed); err != nil {
			return TopologyResult{}, fmt.Errorf("node %q: %w", node.Name, err)
		}
		overlayPath := filepath.Join(nodeWorkDir, "overlay.qcow2")
		if err := build.CreateOverlay(basePath, overlayPath); err != nil {
			return TopologyResult{}, fmt.Errorf("node %q: %w", node.Name, err)
		}
		if err := ensureOverlayDiskSize(ctx, overlayPath, node.Resources.DiskGB); err != nil {
			return TopologyResult{}, fmt.Errorf("node %q: resize overlay: %w", node.Name, err)
		}
		sshPort, forwards, hostForwards, err := allocateForwardSet(effectiveSpec, allocator)
		if err != nil {
			return TopologyResult{}, fmt.Errorf("node %q: allocate host forwards: %w", node.Name, err)
		}
		plans[node.Name] = &topologyNodePlan{
			node:         node,
			roles:        roles,
			spec:         effectiveSpec,
			nics:         nics,
			seedISOPath:  seedISOPath,
			overlayPath:  overlayPath,
			serialLog:    filepath.Join(nodeWorkDir, "serial.log"),
			sshPort:      sshPort,
			forwards:     forwards,
			hostForwards: hostForwards,
		}
	}

	networkRuntimes := make(map[string]*topologyNetworkRuntime, len(top.Networks))
	for _, networkDef := range top.Networks {
		var attached []string
		for _, node := range expanded {
			for _, attachment := range node.Networks {
				if attachment.Network == networkDef.Name {
					attached = append(attached, node.Name)
					break
				}
			}
		}
		if len(attached) == 0 {
			continue
		}
		sw, err := network.NewSwitch(len(attached))
		if err != nil {
			return TopologyResult{}, fmt.Errorf("network %q: %w", networkDef.Name, err)
		}
		switchList = append(switchList, sw)
		runtime := &topologyNetworkRuntime{sw: sw, endpoints: make(map[string]string, len(attached))}
		for index, nodeName := range attached {
			endpoint, err := sw.Endpoint(index)
			if err != nil {
				return TopologyResult{}, fmt.Errorf("network %q node %q: %w", networkDef.Name, nodeName, err)
			}
			runtime.endpoints[nodeName] = endpoint
		}
		networkRuntimes[networkDef.Name] = runtime
	}
	buildDuration := time.Since(buildStart)

	fleetWaves := make([][]runner.FleetNode, 0, len(bootWaves))
	for _, wave := range bootWaves {
		fleetWave := make([]runner.FleetNode, 0, len(wave))
		for _, node := range wave {
			plan, exists := plans[node.Name]
			if !exists {
				return TopologyResult{}, fmt.Errorf("node %q: missing topology plan", node.Name)
			}
			extraNICs := make([]runner.NIC, 0, len(plan.node.Networks))
			for _, attachment := range plan.node.Networks {
				runtime, exists := networkRuntimes[attachment.Network]
				if !exists {
					return TopologyResult{}, fmt.Errorf("node %q: network %q has no switch", node.Name, attachment.Network)
				}
				endpoint, exists := runtime.endpoints[node.Name]
				if !exists {
					return TopologyResult{}, fmt.Errorf("node %q: network %q has no endpoint", node.Name, attachment.Network)
				}
				extraNICs = append(extraNICs, runner.NIC{MAC: attachment.MAC, Netdev: endpoint})
			}
			fleetWave = append(fleetWave, runner.FleetNode{
				Name:    node.Name,
				Options: topologyRunnerOptions(plan, key.PrivateKeyPath, extraNICs, opts.WaitTimeout),
			})
		}
		fleetWaves = append(fleetWaves, fleetWave)
	}

	maxParallel := opts.MaxParallel
	if maxParallel <= 0 {
		maxParallel = defaultTopologyMaxParallel
	}
	if err := allocator.release(); err != nil {
		return TopologyResult{}, fmt.Errorf("release host port reservations: %w", err)
	}
	bootStart := time.Now()
	fleet, err = runner.StartFleet(ctx, fleetWaves, maxParallel)
	bootDuration := time.Since(bootStart)
	if err != nil {
		return TopologyResult{}, fmt.Errorf("start topology %q: %w", top.Name, err)
	}

	verifyStart := time.Now()
	probers := make(map[string]verify.Prober, len(expanded))
	nodeInputs := make([]verify.NodeInput, 0, len(expanded))
	for _, node := range expanded {
		plan := plans[node.Name]
		vm := fleet.VM(node.Name)
		if vm == nil {
			return TopologyResult{}, fmt.Errorf("node %q: missing VM after fleet startup", node.Name)
		}
		prober, err := verify.NewVMProber(vm, key.PrivateKeyPath, "", plan.hostForwards)
		if err != nil {
			return TopologyResult{}, fmt.Errorf("node %q: create VM prober: %w", node.Name, err)
		}
		probers[node.Name] = prober
		nicExpects := make([]verify.NICExpect, 0, len(plan.nics))
		for _, nic := range plan.nics {
			nicExpects = append(nicExpects, verify.NICExpect{Name: nic.Name, Address: nic.Address})
		}
		nodeInput := verify.NodeInput{
			Name:  node.Name,
			Spec:  plan.spec,
			Roles: plan.roles,
			NICs:  nicExpects,
		}
		if len(plan.roles) > 0 {
			nodeInput.Role = plan.roles[0]
		}
		nodeInputs = append(nodeInputs, nodeInput)
	}
	checks, err := verify.VerifyTopology(ctx, nodeInputs, probers, links, append([]verify.Listener(nil), verify.DefaultBaseline...))
	if err != nil {
		return TopologyResult{}, fmt.Errorf("verify topology %q: %w", top.Name, err)
	}
	verifyDuration := time.Since(verifyStart)

	packagesByNode := make(map[string][]manifest.PackageVersion, len(expanded))
	for _, node := range expanded {
		plan := plans[node.Name]
		versions, err := collectPackageVersions(ctx, fleet.VM(node.Name), plan.spec.Packages)
		if err != nil {
			return TopologyResult{}, fmt.Errorf("node %q: %w", node.Name, err)
		}
		packagesByNode[node.Name] = versions
	}

	// Flush guest filesystems before stopping QEMU: the overlay is flattened
	// right after the fleet stops, and unsynced guest writes (for example an
	// extracted role archive) would otherwise be missing from the saved image.
	for _, node := range expanded {
		vm := fleet.VM(node.Name)
		if vm == nil {
			return TopologyResult{}, fmt.Errorf("node %q: missing VM before sync", node.Name)
		}
		if _, syncErr := vm.Run(ctx, "sync"); syncErr != nil {
			return TopologyResult{}, fmt.Errorf("node %q: sync filesystem before flatten: %w", node.Name, syncErr)
		}
	}

	// VMs must be stopped before flattening their overlays.
	if err := stopFleet(); err != nil {
		return TopologyResult{}, fmt.Errorf("stop topology %q fleet: %w", top.Name, err)
	}
	if err := closeSwitches(); err != nil {
		return TopologyResult{}, fmt.Errorf("close topology %q switches: %w", top.Name, err)
	}

	topologyDir := filepath.Join(resolvedBase.OutputDir, top.Name)
	if err := os.MkdirAll(topologyDir, 0o755); err != nil {
		return TopologyResult{}, fmt.Errorf("create topology output directory: %w", err)
	}

	nodeChecksByNode := make(map[string][]verify.Check, len(expanded))
	crossNodeChecks := make([]verify.Check, 0)
	for _, check := range checks {
		if check.Kind == "reach" || strings.HasPrefix(check.ID, "reach.") {
			crossNodeChecks = append(crossNodeChecks, check)
			continue
		}
		matched := ""
		for _, node := range expanded {
			if strings.HasPrefix(check.ID, node.Name+"/") {
				matched = node.Name
				break
			}
		}
		if matched == "" {
			return TopologyResult{}, fmt.Errorf("check %q is not associated with any topology node", check.ID)
		}
		nodeChecksByNode[matched] = append(nodeChecksByNode[matched], check)
	}

	nodeManifests := make([]manifest.TopologyNodeManifest, 0, len(expanded))
	for _, node := range expanded {
		plan := plans[node.Name]
		imagePath := filepath.Join(topologyDir, node.Name+".qcow2")
		if err := flattenTopologyImage(ctx, plan.overlayPath, imagePath, opts.CompressImages); err != nil {
			return TopologyResult{}, fmt.Errorf("node %q: %w", node.Name, err)
		}
		// The overlay is scratch; release it before flattening the next node so
		// several standalone images can coexist on a small tmpfs.
		_ = os.Remove(plan.overlayPath)
		imageSHA256, err := manifest.SHA256File(imagePath)
		if err != nil {
			return TopologyResult{}, fmt.Errorf("node %q: %w", node.Name, err)
		}
		nodeManifests = append(nodeManifests, manifest.TopologyNodeManifest{
			Name:          node.Name,
			Image:         node.Name + ".qcow2",
			ImageSHA256:   imageSHA256,
			Base:          manifest.TopologyBase{Name: base.Name, SHA256: base.SHA256},
			Packages:      packagesByNode[node.Name],
			ActionsMarker: "ok",
			Checks:        nodeChecksByNode[node.Name],
		})
	}

	catalogEntries, err := manifestCatalogEntries(expanded, cat)
	if err != nil {
		return TopologyResult{}, err
	}
	topologyNodeNames := make([]string, 0, len(expanded))
	for _, node := range expanded {
		topologyNodeNames = append(topologyNodeNames, node.Name)
	}
	topologyNetworkNames := make([]string, 0, len(top.Networks))
	for _, networkDef := range top.Networks {
		topologyNetworkNames = append(topologyNetworkNames, networkDef.Name)
	}
	var costUSD *float64
	if opts.CostUSD != nil {
		value := *opts.CostUSD
		costUSD = &value
	} else if cost, ok := llm.CostUSD(opts.Usage, opts.Model); ok {
		costUSD = &cost
	}
	record := manifest.TopologyManifest{
		Version: manifest.TopologyVersion,
		Prompt:  opts.Prompt,
		Model:   opts.Model,
		Usage:   opts.Usage,
		CostUSD: costUSD,
		Topology: manifest.TopologySummary{
			Name:     top.Name,
			Nodes:    topologyNodeNames,
			Networks: topologyNetworkNames,
			Spec:     top,
			Expanded: expanded,
			Links:    links,
		},
		Catalog:             catalogEntries,
		Network:             manifest.NetworkSummary{Backend: manifest.NetworkBackendL2Repeater},
		Nodes:               nodeManifests,
		CrossNodeChecks:     crossNodeChecks,
		Retries:             opts.Retries,
		BuildKeyFingerprint: key.Fingerprint,
		Baseline:            append([]verify.Listener(nil), verify.DefaultBaseline...),
		CreatedAt:           time.Now().UTC(),
	}

	// Verify the flattened images as delivered before writing manifest.json. The
	// image hashes were just computed, so the integrity gate in the shared core
	// is trivially satisfied but stays on the same code path as offline verify.
	asBuiltOpts := opts
	asBuiltOpts.Catalog = cat
	asBuiltOpts.WorkDir = filepath.Join(topoWorkDir, "as-built-verify")
	asBuiltStart := time.Now()
	asBuiltChecks, err := verifyTopologyImages(ctx, record, topologyDir, asBuiltOpts)
	asBuiltDuration := time.Since(asBuiltStart)
	if err != nil {
		return TopologyResult{}, fmt.Errorf("as-built verification of topology %q: %w", top.Name, err)
	}
	verified, asBuiltVerified := verdictFromChecks(checks, asBuiltChecks)
	record.AsBuiltChecks = asBuiltChecks
	record.Verified = verified
	record.AsBuiltVerified = asBuiltVerified
	record.Timings = manifest.Timings{
		Total:   time.Since(totalStart),
		Build:   buildDuration,
		Boot:    bootDuration,
		Verify:  verifyDuration,
		AsBuilt: asBuiltDuration,
	}

	manifestPath := manifest.PathForTopology(topologyDir)
	if err := manifest.SaveTopology(manifestPath, record); err != nil {
		return TopologyResult{}, err
	}
	return TopologyResult{
		Dir:             topologyDir,
		ManifestPath:    manifestPath,
		Checks:          checks,
		AsBuiltChecks:   asBuiltChecks,
		Verified:        verified,
		AsBuiltVerified: asBuiltVerified,
		Manifest:        record,
	}, nil
}

// topologyConvertArgs builds the qemu-img arguments that flatten a node overlay
// into a standalone qcow2 image. Without compression the format is the same as
// the v1 flatten; with compression it uses zstd (QEMU 5.1+ to read it).
func topologyConvertArgs(overlayPath, outputPath string, compress bool) []string {
	args := []string{"convert"}
	if compress {
		args = append(args, "-c")
	}
	args = append(args, "-O", "qcow2")
	if compress {
		args = append(args, "-o", "compression_type=zstd")
	}
	return append(args, overlayPath, outputPath)
}

// flattenTopologyImage converts a node overlay into a standalone qcow2 image.
func flattenTopologyImage(ctx context.Context, overlayPath, outputPath string, compress bool) error {
	qemuImg, err := exec.LookPath("qemu-img")
	if err != nil {
		return fmt.Errorf("qemu-img not found in PATH: %w", err)
	}
	command := exec.CommandContext(ctx, qemuImg, topologyConvertArgs(overlayPath, outputPath, compress)...)
	output, err := command.CombinedOutput()
	if err != nil {
		message := strings.TrimSpace(string(output))
		if message == "" {
			return fmt.Errorf("flatten qcow2 image: %w", err)
		}
		return fmt.Errorf("flatten qcow2 image: %w: %s", err, message)
	}
	return nil
}

func manifestCatalogEntries(nodes []topology.ExpandedNode, cat *catalog.Catalog) ([]manifest.CatalogEntry, error) {
	seen := make(map[string]struct{}, len(nodes))
	roleNames := make([]string, 0, len(nodes))
	for _, node := range nodes {
		for _, roleName := range node.RoleNames() {
			if _, exists := seen[roleName]; exists {
				continue
			}
			seen[roleName] = struct{}{}
			roleNames = append(roleNames, roleName)
		}
	}
	sort.Strings(roleNames)

	entries := make([]manifest.CatalogEntry, 0, len(roleNames))
	for _, roleName := range roleNames {
		role, ok := cat.Get(roleName)
		if !ok {
			return nil, fmt.Errorf("catalog role %q is missing", roleName)
		}
		deployedSources := make(map[string]struct{}, len(role.Sources))
		for _, action := range role.Actions {
			if action.Source != "" {
				deployedSources[action.Source] = struct{}{}
			}
		}
		sources := make([]manifest.CatalogSource, 0, len(role.Sources))
		for _, source := range role.Sources {
			if _, deployed := deployedSources[source.ID]; !deployed {
				continue
			}
			sources = append(sources, manifest.CatalogSource{
				ID:          source.ID,
				Kind:        source.Kind,
				URL:         source.URL,
				SHA256:      source.SHA256,
				Commit:      source.Commit,
				Fingerprint: source.Fingerprint,
			})
		}
		entries = append(entries, manifest.CatalogEntry{
			Role:    role.Role,
			Version: role.Version,
			Tier:    role.Tier,
			Sources: sources,
			Secrets: role.SecretNames(),
		})
	}
	return entries, nil
}
