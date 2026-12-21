package pipeline

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"

	"github.com/whoisaliaga/vmforge/internal/catalog"
	"github.com/whoisaliaga/vmforge/internal/llm"
	"github.com/whoisaliaga/vmforge/internal/manifest"
	"github.com/whoisaliaga/vmforge/internal/policy"
	"github.com/whoisaliaga/vmforge/internal/spec"
	"github.com/whoisaliaga/vmforge/internal/topology"
	"github.com/whoisaliaga/vmforge/internal/verify"
)

// PlanOptions configures the prompt-to-deployment planner loop. BuildFunc and
// TopologyFunc are optional test seams; when nil they fall back to Options.Build
// and RunTopology respectively.
type PlanOptions struct {
	Build        Options
	Topology     TopologyOptions
	BuildFunc    func(context.Context, spec.VMSpec, Options) (Result, error)
	TopologyFunc func(context.Context, topology.Topology, TopologyOptions) (TopologyResult, error)
}

// PlanResult identifies which deployment outcome a planner produced and, for
// buildable outcomes, carries the build or topology result.
type PlanResult struct {
	Kind                    llm.PlanKind
	Build                   *Result
	Topology                *TopologyResult
	Unsupported             *llm.Unsupported
	Attempts                int
	PolicyViolationsBlocked int
}

// DryValidateTopology validates and expands a topology and applies the host
// resource budget without building or booting anything, returning structured
// feedback in deterministic order.
func DryValidateTopology(top topology.Topology, cat *catalog.Catalog, host policy.Host, limits policy.TopologyLimits) []llm.FeedbackItem {
	var feedback []llm.FeedbackItem
	if cat == nil {
		defaultCatalog, err := catalog.Default()
		if err != nil {
			return []llm.FeedbackItem{{Class: llm.FailureValidation, Field: "catalog", Message: err.Error()}}
		}
		cat = defaultCatalog
	}
	if validationErrors := topology.Validate(top, cat); len(validationErrors) > 0 {
		for _, validationError := range validationErrors {
			feedback = append(feedback, llm.FeedbackItem{
				Class: llm.FailureValidation, Field: validationError.Field, Message: validationError.Message,
			})
		}
		return feedback
	}
	expanded, err := topology.Expand(top, cat)
	if err != nil {
		return append(feedback, llm.FeedbackItem{
			Class: llm.FailureValidation, Field: "topology", Message: err.Error(),
		})
	}
	if topologyLimitsAreZero(limits) {
		limits = policy.DefaultTopologyLimits()
	}
	resources := make([]policy.NodeResources, 0, len(expanded))
	for _, node := range expanded {
		resources = append(resources, policy.NodeResources{
			Name:     node.Name,
			CPUs:     node.Resources.CPUs,
			MemoryMB: node.Resources.MemoryMB,
			DiskGB:   node.Resources.DiskGB,
		})
	}
	for _, violation := range policy.Default().CheckTopology(resources, host, limits) {
		feedback = append(feedback, llm.FeedbackItem{
			Class: llm.FailurePolicy, Field: violation.Field, Rule: violation.Rule, Message: violation.Message,
		})
	}
	return feedback
}

// RunPlan plans, dry-validates, builds, and verifies either a single VM spec, a
// multi-node topology, or an honest unsupported result, with at most three total
// attempts. Dry-validation, unknown-role, and host-budget failures return
// structured feedback without booting; a repeated failed plan stops without
// rebuilding. Unsupported is a normal outcome, not an error.
func RunPlan(ctx context.Context, prompt string, planner llm.Planner, cat *catalog.Catalog, opts PlanOptions) (result PlanResult, returnErr error) {
	if planner == nil {
		return PlanResult{}, fmt.Errorf("planner is required")
	}
	if cat == nil {
		defaultCatalog, err := catalog.Default()
		if err != nil {
			return PlanResult{}, fmt.Errorf("load default catalog: %w", err)
		}
		cat = defaultCatalog
	}
	build := opts.BuildFunc
	if build == nil {
		build = opts.Build.Build
	}
	if build == nil {
		build = RunBuild
	}
	runTopology := opts.TopologyFunc
	if runTopology == nil {
		runTopology = RunTopology
	}

	model := ""
	if identified, ok := planner.(llm.ModelIdentifier); ok {
		model = identified.Model()
	}
	var usageBefore llm.TokenUsage
	usageReporter, reportsUsage := planner.(llm.UsageReporter)
	if reportsUsage {
		usageBefore = usageReporter.Usage()
	}
	attempts := 0
	policyViolationsBlocked := 0
	defer func() {
		result.Attempts = attempts
		result.PolicyViolationsBlocked = policyViolationsBlocked
		var usageDelta llm.TokenUsage
		if reportsUsage {
			usageAfter := usageReporter.Usage()
			usageDelta = llm.TokenUsage{
				TokensIn:    usageAfter.TokensIn - usageBefore.TokensIn,
				TokensOut:   usageAfter.TokensOut - usageBefore.TokensOut,
				CacheTokens: usageAfter.CacheTokens - usageBefore.CacheTokens,
			}
		}
		if result.Build != nil {
			result.Build.Attempts = attempts
			result.Build.PolicyViolationsBlocked = policyViolationsBlocked
			if reportsUsage {
				result.Build.TokensIn = usageDelta.TokensIn
				result.Build.TokensOut = usageDelta.TokensOut
				result.Build.CacheTokens = usageDelta.CacheTokens
				result.Build.Manifest.Usage = usageDelta
				if cost, ok := llm.CostUSD(usageDelta, model); ok {
					result.Build.Manifest.CostUSD = &cost
				} else {
					result.Build.Manifest.CostUSD = nil
				}
			}
			annotatePromptManifest(result.Build, prompt, model, attempts-1)
			if result.Build.ManifestPath != "" {
				if err := manifest.Save(result.Build.ManifestPath, result.Build.Manifest); err != nil {
					saveErr := fmt.Errorf("record prompt manifest: %w", err)
					if returnErr != nil {
						returnErr = errors.Join(returnErr, saveErr)
					} else {
						returnErr = saveErr
					}
				}
			}
		}
		if result.Topology != nil {
			if reportsUsage {
				result.Topology.Manifest.Usage = usageDelta
				if cost, ok := llm.CostUSD(usageDelta, model); ok {
					result.Topology.Manifest.CostUSD = &cost
				} else {
					result.Topology.Manifest.CostUSD = nil
				}
			}
			result.Topology.Manifest.Prompt = prompt
			result.Topology.Manifest.Model = model
			result.Topology.Manifest.Retries = attempts - 1
			result.Topology.Manifest.Verified = result.Topology.Verified
			if result.Topology.ManifestPath != "" {
				if err := manifest.SaveTopology(result.Topology.ManifestPath, result.Topology.Manifest); err != nil {
					saveErr := fmt.Errorf("record prompt topology manifest: %w", err)
					if returnErr != nil {
						returnErr = errors.Join(returnErr, saveErr)
					} else {
						returnErr = saveErr
					}
				}
			}
		}
	}()

	var feedback []llm.FeedbackItem
	var lastSpec spec.VMSpec
	var hasSpecBuild bool
	var lastSpecResult Result
	var lastTopology topology.Topology
	var hasTopologyBuild bool
	var lastTopologyResult TopologyResult

	for attempt := 1; attempt <= maxPromptAttempts; attempt++ {
		attempts = attempt
		plan, err := planner.Plan(ctx, prompt, feedback)
		if err != nil {
			return result, fmt.Errorf("plan deployment on attempt %d: %w", attempt, err)
		}
		switch plan.Kind {
		case llm.PlanUnsupported:
			if plan.Unsupported == nil {
				return result, fmt.Errorf("planner returned unsupported without details on attempt %d", attempt)
			}
			result.Kind = llm.PlanUnsupported
			result.Build = nil
			result.Topology = nil
			result.Unsupported = plan.Unsupported
			return result, nil
		case llm.PlanSpec:
			result.Kind = llm.PlanSpec
			result.Topology = nil
			result.Unsupported = nil
			if failures := DryValidate(plan.Spec); len(failures) > 0 {
				policyViolationsBlocked += countPolicyFailures(failures)
				feedback = failures
				if attempt == maxPromptAttempts {
					return result, fmt.Errorf("prompt did not produce a valid VM spec after %d attempts", maxPromptAttempts)
				}
				continue
			}
			if hasSpecBuild && reflect.DeepEqual(plan.Spec, lastSpec) {
				result.Build = &lastSpecResult
				annotatePromptManifest(&lastSpecResult, prompt, model, attempt-1)
				return result, nil
			}
			built, buildErr := build(ctx, plan.Spec, opts.Build)
			if buildErr != nil {
				return result, fmt.Errorf("build VM spec on attempt %d: %w", attempt, buildErr)
			}
			hasSpecBuild = true
			lastSpec = plan.Spec
			lastSpecResult = built
			result.Build = &lastSpecResult
			annotatePromptManifest(&lastSpecResult, prompt, model, attempt-1)
			if lastSpecResult.Verified {
				return result, nil
			}
			feedback = failedCheckFeedback(lastSpecResult.Checks)
		case llm.PlanTopology:
			result.Kind = llm.PlanTopology
			result.Build = nil
			result.Unsupported = nil
			host := policy.Host{}
			workDir := opts.Topology.WorkDir
			if workDir == "" {
				workDir = "."
			}
			if opts.Topology.Host != nil {
				host = *opts.Topology.Host
			} else {
				measured, readErr := policy.ReadHost(workDir)
				if readErr != nil {
					return result, fmt.Errorf("read host resources: %w", readErr)
				}
				host = measured
			}
			limits := opts.Topology.Limits
			if topologyLimitsAreZero(limits) {
				limits = policy.DefaultTopologyLimits()
			}
			if failures := DryValidateTopology(plan.Topology, cat, host, limits); len(failures) > 0 {
				policyViolationsBlocked += countPolicyFailures(failures)
				feedback = failures
				if attempt == maxPromptAttempts {
					return result, fmt.Errorf("prompt did not produce a valid topology after %d attempts", maxPromptAttempts)
				}
				continue
			}
			if hasTopologyBuild && reflect.DeepEqual(plan.Topology, lastTopology) {
				result.Topology = &lastTopologyResult
				return result, nil
			}
			topologyOpts := opts.Topology
			topologyOpts.Prompt = prompt
			topologyOpts.Model = model
			topologyOpts.Retries = attempt - 1
			if reportsUsage {
				usageAfter := usageReporter.Usage()
				delta := llm.TokenUsage{
					TokensIn:    usageAfter.TokensIn - usageBefore.TokensIn,
					TokensOut:   usageAfter.TokensOut - usageBefore.TokensOut,
					CacheTokens: usageAfter.CacheTokens - usageBefore.CacheTokens,
				}
				topologyOpts.Usage = delta
				if cost, ok := llm.CostUSD(delta, model); ok {
					topologyOpts.CostUSD = &cost
				} else {
					topologyOpts.CostUSD = nil
				}
			}
			ran, topologyErr := runTopology(ctx, plan.Topology, topologyOpts)
			if topologyErr != nil {
				return result, fmt.Errorf("build topology on attempt %d: %w", attempt, topologyErr)
			}
			hasTopologyBuild = true
			lastTopology = plan.Topology
			lastTopologyResult = ran
			result.Topology = &lastTopologyResult
			if lastTopologyResult.Verified {
				return result, nil
			}
			feedback = failedTopologyCheckFeedback(lastTopologyResult.Checks)
		default:
			return result, fmt.Errorf("planner returned unknown plan kind %q on attempt %d", plan.Kind, attempt)
		}
	}
	return result, nil
}

func countPolicyFailures(failures []llm.FeedbackItem) int {
	count := 0
	for _, failure := range failures {
		if failure.Class == llm.FailurePolicy {
			count++
		}
	}
	return count
}

func failedCheckFeedback(checks []verify.Check) []llm.FeedbackItem {
	var feedback []llm.FeedbackItem
	for _, check := range checks {
		if check.Passed {
			continue
		}
		feedback = append(feedback, llm.FeedbackItem{
			Class: llm.FailureCheck, ID: check.ID, Expected: check.Expected, Observed: check.Observed,
		})
	}
	return feedback
}

func failedTopologyCheckFeedback(checks []verify.Check) []llm.FeedbackItem {
	var feedback []llm.FeedbackItem
	for _, check := range checks {
		if check.Passed {
			continue
		}
		feedback = append(feedback, llm.FeedbackItem{
			Class: llm.FailureCheck, Node: topologyCheckNode(check.ID),
			ID: check.ID, Expected: check.Expected, Observed: check.Observed,
		})
	}
	return feedback
}

func topologyCheckNode(id string) string {
	if strings.HasPrefix(id, "reach.") {
		return ""
	}
	if index := strings.IndexByte(id, '/'); index > 0 {
		return id[:index]
	}
	return ""
}
