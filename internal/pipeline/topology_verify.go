package pipeline

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/judainho/vmforge/internal/build"
	"github.com/judainho/vmforge/internal/catalog"
	"github.com/judainho/vmforge/internal/manifest"
	"github.com/judainho/vmforge/internal/network"
	"github.com/judainho/vmforge/internal/render"
	"github.com/judainho/vmforge/internal/runner"
	"github.com/judainho/vmforge/internal/topology"
	"github.com/judainho/vmforge/internal/verify"
)

// RunTopologyVerify re-runs every topology check offline from the saved node
// images inside dir. Images are verified against the manifest hashes before any
// VM starts, then booted through fresh overlays with access-only seeds so the
// images are observed as built. It never writes into dir.
func RunTopologyVerify(ctx context.Context, dir string, opts TopologyOptions) (checks []verify.Check, returnErr error) {
	topologyDir, err := filepath.Abs(dir)
	if err != nil {
		return nil, fmt.Errorf("resolve topology directory %q: %w", dir, err)
	}
	record, err := manifest.LoadTopology(manifest.PathForTopology(topologyDir))
	if err != nil {
		return nil, err
	}
	return verifyTopologyImages(ctx, record, topologyDir, opts)
}

// verifyTopologyImages boots every node from its saved flattened image through
// fresh overlays and access-only seeds and runs the full topology checks. It
// takes the manifest data in memory so RunTopology can verify the delivered
// images before manifest.json is written, and RunTopologyVerify loads the
// manifest and calls the same core. It never writes into topologyDir.
func verifyTopologyImages(ctx context.Context, record manifest.TopologyManifest, topologyDir string, opts TopologyOptions) (checks []verify.Check, returnErr error) {
	// Integrity gate: verify every saved image before booting anything.
	for _, node := range record.Nodes {
		if node.Image == "" || filepath.Base(node.Image) != node.Image {
			return nil, fmt.Errorf("node %q: image %q must be a file name inside the topology directory", node.Name, node.Image)
		}
		imagePath := filepath.Join(topologyDir, node.Image)
		actual, hashErr := manifest.SHA256File(imagePath)
		if hashErr != nil {
			return nil, fmt.Errorf("node %q: read image %q: %w", node.Name, imagePath, hashErr)
		}
		if actual != node.ImageSHA256 {
			return nil, fmt.Errorf("node %q: image sha256 mismatch: manifest %s, actual %s", node.Name, node.ImageSHA256, actual)
		}
	}

	cat := opts.Catalog
	if cat == nil {
		defaultCatalog, catalogErr := catalog.Default()
		if catalogErr != nil {
			return nil, fmt.Errorf("load default catalog: %w", catalogErr)
		}
		cat = defaultCatalog
	}
	top := record.Topology.Spec
	expanded, err := topology.Expand(top, cat)
	if err != nil {
		return nil, fmt.Errorf("verify topology %q: catalog changed or topology invalid: %w", top.Name, err)
	}
	currentCatalog, err := manifestCatalogEntries(expanded, cat)
	if err != nil {
		return nil, fmt.Errorf("verify topology %q: catalog changed: %w", top.Name, err)
	}
	if err := verifyCatalogUnchanged(record.Catalog, currentCatalog); err != nil {
		return nil, fmt.Errorf("verify topology %q: catalog changed: %w", top.Name, err)
	}

	manifestNodes := make(map[string]manifest.TopologyNodeManifest, len(record.Nodes))
	for _, node := range record.Nodes {
		if _, exists := manifestNodes[node.Name]; exists {
			return nil, fmt.Errorf("node %q appears more than once in the topology manifest", node.Name)
		}
		manifestNodes[node.Name] = node
	}
	for _, node := range expanded {
		if _, exists := manifestNodes[node.Name]; !exists {
			return nil, fmt.Errorf("node %q: image entry is missing from the topology manifest", node.Name)
		}
	}
	expandedNames := make(map[string]struct{}, len(expanded))
	for _, node := range expanded {
		expandedNames[node.Name] = struct{}{}
	}
	for _, node := range record.Nodes {
		if _, exists := expandedNames[node.Name]; !exists {
			return nil, fmt.Errorf("node %q: manifest node is not part of the stored topology", node.Name)
		}
	}

	links := record.Topology.Links
	if links == nil {
		links, err = topology.Links(expanded, cat)
		if err != nil {
			return nil, fmt.Errorf("derive topology links %q: %w", top.Name, err)
		}
	}
	baseline := record.Baseline
	if len(baseline) == 0 {
		baseline = verify.DefaultBaseline
	}

	resolvedRoles := make([][]catalog.ResolvedRole, len(expanded))
	for i, node := range expanded {
		resolved, resolveErr := topology.ResolveNodeRoles(node, cat)
		if resolveErr != nil {
			return nil, resolveErr
		}
		resolvedRoles[i] = resolved
	}

	workDir := opts.WorkDir
	if workDir == "" {
		workDir, err = os.MkdirTemp("", "vmforge-topology-verify-")
		if err != nil {
			return nil, fmt.Errorf("create topology verification work directory: %w", err)
		}
		defer func() { _ = os.RemoveAll(workDir) }()
	} else {
		if err := os.MkdirAll(workDir, 0o700); err != nil {
			return nil, fmt.Errorf("create topology verification work directory: %w", err)
		}
		defer func() { _ = os.Remove(workDir) }()
	}
	topoWorkDir, err := os.MkdirTemp(workDir, "verify-")
	if err != nil {
		return nil, fmt.Errorf("create topology verification work directory: %w", err)
	}
	defer func() { _ = os.RemoveAll(topoWorkDir) }()
	key, err := generateBuildKey(topoWorkDir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.Remove(key.PrivateKeyPath) }()

	var (
		fleet      *runner.Fleet
		switchList []*network.Switch
	)
	stopFleet := func() error {
		if fleet == nil {
			return nil
		}
		stopErr := fleet.Stop()
		fleet = nil
		return stopErr
	}
	closeSwitches := func() error {
		var errs []error
		for _, sw := range switchList {
			if closeErr := sw.Close(); closeErr != nil {
				errs = append(errs, closeErr)
			}
		}
		switchList = nil
		return errors.Join(errs...)
	}
	defer func() {
		if stopErr := stopFleet(); stopErr != nil {
			returnErr = errors.Join(returnErr, fmt.Errorf("stop topology verification fleet: %w", stopErr))
		}
		if closeErr := closeSwitches(); closeErr != nil {
			returnErr = errors.Join(returnErr, fmt.Errorf("close topology verification switches: %w", closeErr))
		}
	}()

	plans := make(map[string]*topologyNodePlan, len(expanded))
	usedHostPorts := make(map[string]struct{})
	for i, node := range expanded {
		roles := resolvedRoles[i]
		effectiveSpec, specErr := EffectiveVMSpec(node, roles...)
		if specErr != nil {
			return nil, specErr
		}
		nics, nicErr := TopologyNICs(node)
		if nicErr != nil {
			return nil, nicErr
		}
		instanceID, idErr := newInstanceID()
		if idErr != nil {
			return nil, idErr
		}
		seed, renderErr := render.Render(effectiveSpec, verifySeedOptions(key, instanceID, nics))
		if renderErr != nil {
			return nil, fmt.Errorf("node %q: render verification seed: %w", node.Name, renderErr)
		}
		nodeWorkDir := filepath.Join(topoWorkDir, "nodes", node.Name)
		if mkErr := os.MkdirAll(nodeWorkDir, 0o755); mkErr != nil {
			return nil, fmt.Errorf("node %q: create work directory: %w", node.Name, mkErr)
		}
		seedISOPath := filepath.Join(nodeWorkDir, "seed.iso")
		if isoErr := build.WriteSeedISO(seedISOPath, seed); isoErr != nil {
			return nil, fmt.Errorf("node %q: %w", node.Name, isoErr)
		}
		overlayPath := filepath.Join(nodeWorkDir, "overlay.qcow2")
		imagePath := filepath.Join(topologyDir, manifestNodes[node.Name].Image)
		if overlayErr := build.CreateOverlay(imagePath, overlayPath); overlayErr != nil {
			return nil, fmt.Errorf("node %q: %w", node.Name, overlayErr)
		}
		forwards, hostForwards, forwardErr := computeHostForwardsWithUsed(effectiveSpec, usedHostPorts)
		if forwardErr != nil {
			return nil, fmt.Errorf("node %q: allocate host forwards: %w", node.Name, forwardErr)
		}
		reserveForwardPorts(usedHostPorts, hostForwards)
		plans[node.Name] = &topologyNodePlan{
			node:         node,
			roles:        roles,
			spec:         effectiveSpec,
			nics:         nics,
			seedISOPath:  seedISOPath,
			overlayPath:  overlayPath,
			serialLog:    filepath.Join(nodeWorkDir, "serial.log"),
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
		sw, switchErr := network.NewSwitch(len(attached))
		if switchErr != nil {
			return nil, fmt.Errorf("network %q: %w", networkDef.Name, switchErr)
		}
		switchList = append(switchList, sw)
		runtime := &topologyNetworkRuntime{sw: sw, endpoints: make(map[string]string, len(attached))}
		for index, nodeName := range attached {
			endpoint, endpointErr := sw.Endpoint(index)
			if endpointErr != nil {
				return nil, fmt.Errorf("network %q node %q: %w", networkDef.Name, nodeName, endpointErr)
			}
			runtime.endpoints[nodeName] = endpoint
		}
		networkRuntimes[networkDef.Name] = runtime
	}

	bootWaves := topology.BootOrder(expanded)
	fleetWaves := make([][]runner.FleetNode, 0, len(bootWaves))
	for _, wave := range bootWaves {
		fleetWave := make([]runner.FleetNode, 0, len(wave))
		for _, node := range wave {
			plan, exists := plans[node.Name]
			if !exists {
				return nil, fmt.Errorf("node %q: missing topology plan", node.Name)
			}
			extraNICs := make([]runner.NIC, 0, len(plan.node.Networks))
			for _, attachment := range plan.node.Networks {
				runtime, exists := networkRuntimes[attachment.Network]
				if !exists {
					return nil, fmt.Errorf("node %q: network %q has no switch", node.Name, attachment.Network)
				}
				endpoint, exists := runtime.endpoints[node.Name]
				if !exists {
					return nil, fmt.Errorf("node %q: network %q has no endpoint", node.Name, attachment.Network)
				}
				extraNICs = append(extraNICs, runner.NIC{MAC: attachment.MAC, Netdev: endpoint})
			}
			fleetWave = append(fleetWave, runner.FleetNode{
				Name: node.Name,
				Options: runner.Options{
					OverlayPath:          plan.overlayPath,
					SeedISOPath:          plan.seedISOPath,
					CPUs:                 node.Resources.CPUs,
					MemoryMB:             node.Resources.MemoryMB,
					SSHUser:              plan.spec.Users[0].Name,
					SSHKeyPath:           key.PrivateKeyPath,
					SSHPort:              0,
					ExtraHostForwards:    plan.forwards,
					ExtraNICs:            extraNICs,
					SerialLogPath:        plan.serialLog,
					RequireActionsMarker: true,
				},
			})
		}
		fleetWaves = append(fleetWaves, fleetWave)
	}

	maxParallel := opts.MaxParallel
	if maxParallel <= 0 {
		maxParallel = defaultTopologyMaxParallel
	}
	fleet, err = runner.StartFleet(ctx, fleetWaves, maxParallel)
	if err != nil {
		return nil, fmt.Errorf("start topology verification %q: %w", top.Name, err)
	}

	probers := make(map[string]verify.Prober, len(expanded))
	nodeInputs := make([]verify.NodeInput, 0, len(expanded))
	for _, node := range expanded {
		plan := plans[node.Name]
		vm := fleet.VM(node.Name)
		if vm == nil {
			return nil, fmt.Errorf("node %q: missing VM after fleet startup", node.Name)
		}
		prober, proberErr := verify.NewVMProber(vm, key.PrivateKeyPath, "", plan.hostForwards)
		if proberErr != nil {
			return nil, fmt.Errorf("node %q: create VM prober: %w", node.Name, proberErr)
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
	checks, err = verify.VerifyTopology(ctx, nodeInputs, probers, links, append([]verify.Listener(nil), baseline...))
	if err != nil {
		return nil, fmt.Errorf("verify topology %q: %w", top.Name, err)
	}
	if err := stopFleet(); err != nil {
		return nil, fmt.Errorf("stop topology verification %q fleet: %w", top.Name, err)
	}
	if err := closeSwitches(); err != nil {
		return nil, fmt.Errorf("close topology verification %q switches: %w", top.Name, err)
	}
	return checks, nil
}

// verifySeedOptions returns the access-only render options used by offline
// verification. It never compiles role templates and needs no secret values.
func verifySeedOptions(key BuildKey, instanceID string, nics []render.NIC) render.Options {
	return render.Options{
		BuildPublicKey: key.PublicKey,
		InstanceID:     instanceID,
		ExtraNICs:      nics,
		AccessOnly:     true,
	}
}

func verifyCatalogUnchanged(stored, current []manifest.CatalogEntry) error {
	storedByRole := make(map[string]manifest.CatalogEntry, len(stored))
	for _, entry := range stored {
		if _, exists := storedByRole[entry.Role]; exists {
			return fmt.Errorf("role %q appears more than once in the manifest", entry.Role)
		}
		storedByRole[entry.Role] = entry
	}
	currentRoles := make(map[string]struct{}, len(current))
	for _, entry := range current {
		currentRoles[entry.Role] = struct{}{}
		previous, exists := storedByRole[entry.Role]
		if !exists {
			return fmt.Errorf("role %q is deployed by the topology but missing from the manifest", entry.Role)
		}
		if previous.Version != entry.Version {
			return fmt.Errorf("role %q version %d in manifest, catalog has version %d", entry.Role, previous.Version, entry.Version)
		}
		if previous.Tier != entry.Tier {
			return fmt.Errorf("role %q tier %q in manifest, catalog has tier %q", entry.Role, previous.Tier, entry.Tier)
		}
		if err := verifySourcesUnchanged(entry.Role, previous.Sources, entry.Sources); err != nil {
			return err
		}
		if err := verifyDeclaredSecretsUnchanged(entry.Role, previous.Secrets, entry.Secrets); err != nil {
			return err
		}
	}
	for role := range storedByRole {
		if _, exists := currentRoles[role]; !exists {
			return fmt.Errorf("role %q in manifest is no longer deployed by the stored topology", role)
		}
	}
	return nil
}

func verifyDeclaredSecretsUnchanged(role string, stored, current []string) error {
	if len(stored) != len(current) {
		return fmt.Errorf("role %q declared secret count changed: manifest has %d, catalog has %d", role, len(stored), len(current))
	}
	for i := range stored {
		if stored[i] != current[i] {
			return fmt.Errorf("role %q declared secret %d changed: manifest has %q, catalog has %q", role, i, stored[i], current[i])
		}
	}
	return nil
}

func verifySourcesUnchanged(role string, stored, current []manifest.CatalogSource) error {
	if len(stored) != len(current) {
		return fmt.Errorf("role %q source count changed: manifest has %d, catalog has %d", role, len(stored), len(current))
	}
	storedByID := make(map[string]manifest.CatalogSource, len(stored))
	for _, source := range stored {
		if _, exists := storedByID[source.ID]; exists {
			return fmt.Errorf("role %q source %q appears more than once in the manifest", role, source.ID)
		}
		storedByID[source.ID] = source
	}
	for _, source := range current {
		previous, exists := storedByID[source.ID]
		if !exists {
			return fmt.Errorf("role %q pinned source %q is missing from the manifest", role, source.ID)
		}
		if previous != source {
			return fmt.Errorf("role %q pinned source %q differs from the catalog", role, source.ID)
		}
	}
	return nil
}
