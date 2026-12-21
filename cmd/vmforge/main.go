package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/whoisaliaga/vmforge/internal/catalog"
	"github.com/whoisaliaga/vmforge/internal/eval"
	"github.com/whoisaliaga/vmforge/internal/llm"
	"github.com/whoisaliaga/vmforge/internal/manifest"
	"github.com/whoisaliaga/vmforge/internal/pipeline"
	"github.com/whoisaliaga/vmforge/internal/policy"
	"github.com/whoisaliaga/vmforge/internal/spec"
	"github.com/whoisaliaga/vmforge/internal/topology"
	"github.com/whoisaliaga/vmforge/internal/verify"
	"github.com/spf13/cobra"
)

var (
	errValidation   = errors.New("spec validation failed")
	errVerification = errors.New("verification failed")
	errUnsupported  = errors.New("unsupported request")
)

type generatorFactory func(model string) (llm.SpecGenerator, error)
type plannerFactory func(model string) (llm.Planner, error)
type planExecutor func(context.Context, string, llm.Planner, *catalog.Catalog, pipeline.PlanOptions) (pipeline.PlanResult, error)
type evaluationRunner func(context.Context, []eval.Prompt, ...eval.Arm) (eval.Report, error)

func newRootCommand() *cobra.Command {
	newGenerator := func(model string) (llm.SpecGenerator, error) {
		return llm.NewClient(llm.Options{Model: model})
	}
	newPlanner := func(model string) (llm.Planner, error) {
		return llm.NewClient(llm.Options{Model: model})
	}
	return newRootCommandWithFactories(newGenerator, newPlanner, eval.RunSuite, pipeline.RunPlan)
}

func newRootCommandWithGenerator(newGenerator generatorFactory) *cobra.Command {
	return newRootCommandWithEvaluation(newGenerator, eval.RunSuite)
}

func newRootCommandWithEvaluation(newGenerator generatorFactory, runSuite evaluationRunner) *cobra.Command {
	newPlanner := func(model string) (llm.Planner, error) {
		generator, err := newGenerator(model)
		if err != nil {
			return nil, err
		}
		return plannerFromGenerator(generator), nil
	}
	return newRootCommandWithFactories(newGenerator, newPlanner, runSuite, pipeline.RunPlan)
}

func newRootCommandWithPlanner(newPlanner plannerFactory) *cobra.Command {
	return newRootCommandWithPlannerAndExecutor(newPlanner, pipeline.RunPlan)
}

func newRootCommandWithPlannerAndExecutor(newPlanner plannerFactory, runPlan planExecutor) *cobra.Command {
	newGenerator := func(model string) (llm.SpecGenerator, error) {
		planner, err := newPlanner(model)
		if err != nil {
			return nil, err
		}
		return plannerGenerator{Planner: planner}, nil
	}
	return newRootCommandWithFactories(newGenerator, newPlanner, eval.RunSuite, runPlan)
}

type generatorPlanner struct {
	llm.SpecGenerator
}

func (p generatorPlanner) Plan(ctx context.Context, prompt string, feedback []llm.FeedbackItem) (llm.Plan, error) {
	generated, err := p.Generate(ctx, prompt, feedback)
	if err != nil {
		return llm.Plan{}, err
	}
	return llm.Plan{Kind: llm.PlanSpec, Spec: generated}, nil
}

func (p generatorPlanner) Model() string {
	if identified, ok := p.SpecGenerator.(llm.ModelIdentifier); ok {
		return identified.Model()
	}
	return ""
}

func (p generatorPlanner) Usage() llm.TokenUsage {
	if reporter, ok := p.SpecGenerator.(llm.UsageReporter); ok {
		return reporter.Usage()
	}
	return llm.TokenUsage{}
}

func plannerFromGenerator(generator llm.SpecGenerator) llm.Planner {
	if planner, ok := generator.(llm.Planner); ok {
		return planner
	}
	return generatorPlanner{SpecGenerator: generator}
}

type plannerGenerator struct {
	llm.Planner
}

func (g plannerGenerator) Generate(ctx context.Context, prompt string, feedback []llm.FeedbackItem) (spec.VMSpec, error) {
	plan, err := g.Plan(ctx, prompt, feedback)
	if err != nil {
		return spec.VMSpec{}, err
	}
	if plan.Kind != llm.PlanSpec {
		return spec.VMSpec{}, fmt.Errorf("planner returned %s instead of a VM spec", plan.Kind)
	}
	return plan.Spec, nil
}

func newRootCommandWithFactories(newGenerator generatorFactory, newPlanner plannerFactory, runSuite evaluationRunner, runPlan planExecutor) *cobra.Command {
	root := &cobra.Command{
		Use:           "vmforge",
		Short:         "Build and verify declarative VM images",
		SilenceErrors: true,
		SilenceUsage:  true,
	}

	validate := &cobra.Command{
		Use:   "validate <spec-or-topology.yaml>",
		Short: "Validate a VM spec or topology against its schema, catalog, and policies",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			data, err := os.ReadFile(args[0])
			if err != nil {
				return fmt.Errorf("read spec: %w", err)
			}
			if topology.LooksLikeTopology(data) {
				return validateTopologyFile(data, cmd.OutOrStdout(), cmd.ErrOrStderr())
			}
			if _, err := parseValidSpec(data, cmd.ErrOrStderr()); err != nil {
				return err
			}
			fmt.Fprintln(cmd.OutOrStdout(), "OK")
			return nil
		},
	}

	build := &cobra.Command{
		Use:   "build [description] | build --from <spec-or-topology.yaml>",
		Short: "Plan, build, and verify a VM image or topology",
		Long:  "With a description, vmforge asks the LLM to plan a single VM spec, a multi-node topology using only curated catalog roles, or an honest unsupported result. At most 3 total attempts are made; dry-validation, unknown-role, and host-budget failures return structured feedback to the LLM without booting a VM, and a repeated failed plan is not rebuilt. Use --from to build an existing spec or topology without the LLM. Every build finishes by booting the flattened delivered image as built, and verified requires both the live-VM checks and the as-built checks to pass.",
		Args: func(cmd *cobra.Command, args []string) error {
			from, _ := cmd.Flags().GetString("from")
			if from != "" {
				return cobra.NoArgs(cmd, args)
			}
			return cobra.ExactArgs(1)(cmd, args)
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			from, _ := cmd.Flags().GetString("from")
			if from != "" {
				data, readErr := os.ReadFile(from)
				if readErr != nil {
					return fmt.Errorf("read spec: %w", readErr)
				}
				if topology.LooksLikeTopology(data) {
					top, _, loadErr := loadValidTopology(data, cmd.ErrOrStderr())
					if loadErr != nil {
						return loadErr
					}
					topologyResult, runErr := pipeline.RunTopology(cmd.Context(), top, pipeline.TopologyOptions{})
					if runErr != nil {
						return runErr
					}
					printTopologyBuildSummary(cmd.OutOrStdout(), topologyResult)
					if !topologyResult.Verified {
						return errVerification
					}
					return nil
				}
				input, loadErr := parseValidSpec(data, cmd.ErrOrStderr())
				if loadErr != nil {
					return loadErr
				}
				result, err := pipeline.RunBuild(cmd.Context(), input, pipeline.Options{})
				if err != nil {
					return err
				}
				printBuildSummary(cmd.OutOrStdout(), result)
				if !result.Verified {
					return errVerification
				}
				return nil
			}
			model, _ := cmd.Flags().GetString("model")
			planner, plannerErr := newPlanner(model)
			if plannerErr != nil {
				return plannerErr
			}
			cat, catErr := catalog.Default()
			if catErr != nil {
				return fmt.Errorf("load default catalog: %w", catErr)
			}
			usageBefore, _ := plannerUsage(planner)
			planResult, err := runPlan(cmd.Context(), args[0], planner, cat, pipeline.PlanOptions{})
			if err != nil {
				return err
			}
			switch planResult.Kind {
			case llm.PlanSpec:
				if planResult.Build == nil {
					return fmt.Errorf("planner returned a spec plan without a build result")
				}
				printBuildSummary(cmd.OutOrStdout(), *planResult.Build)
				if !planResult.Build.Verified {
					return errVerification
				}
				return nil
			case llm.PlanTopology:
				if planResult.Topology == nil {
					return fmt.Errorf("planner returned a topology plan without a topology result")
				}
				printTopologyBuildSummary(cmd.OutOrStdout(), *planResult.Topology)
				fmt.Fprint(cmd.OutOrStdout(), formatUsageLine(planResult.Topology.Manifest.Usage, planResult.Topology.Manifest.CostUSD))
				if !planResult.Topology.Verified {
					return errVerification
				}
				return nil
			case llm.PlanUnsupported:
				printUnsupported(cmd.ErrOrStderr(), planResult.Unsupported)
				printPlannerUsage(cmd.ErrOrStderr(), planner, usageBefore, model)
				return errUnsupported
			default:
				return fmt.Errorf("planner returned unknown plan kind %q", planResult.Kind)
			}
		},
	}
	build.Flags().String("from", "", "build from an existing spec file")
	build.Flags().String("model", "", "LLM model for prompt-based planning (or VMFORGE_MODEL)")

	generateSpec := &cobra.Command{
		Use:   "spec <description>",
		Short: "Plan and print a VM spec or topology",
		Long:  "Plans once with the LLM and prints the result as indented JSON without building or booting a VM. A single-VM plan prints a VMSpec, a multi-node plan prints a Topology in JSON, and an unsupported answer prints its reason and closest catalog roles on stderr with exit 1. Dry-validation failures print structured errors on stderr and exit 1; the usage line goes to stderr so stdout stays pure JSON.",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			model, _ := cmd.Flags().GetString("model")
			planner, err := newPlanner(model)
			if err != nil {
				return err
			}
			usageBefore, _ := plannerUsage(planner)
			plan, err := planner.Plan(cmd.Context(), args[0], nil)
			if err != nil {
				return fmt.Errorf("plan deployment: %w", err)
			}
			printPlannerUsage(cmd.ErrOrStderr(), planner, usageBefore, model)
			switch plan.Kind {
			case llm.PlanSpec:
				if failures := pipeline.DryValidate(plan.Spec); len(failures) > 0 {
					printDryValidationFeedback(cmd.ErrOrStderr(), failures)
					return errValidation
				}
				return encodeIndentedJSON(cmd.OutOrStdout(), plan.Spec)
			case llm.PlanTopology:
				cat, catErr := catalog.Default()
				if catErr != nil {
					return fmt.Errorf("load default catalog: %w", catErr)
				}
				host, hostErr := policy.ReadHost(".")
				if hostErr != nil {
					return fmt.Errorf("read host resources: %w", hostErr)
				}
				if failures := pipeline.DryValidateTopology(plan.Topology, cat, host, policy.DefaultTopologyLimits()); len(failures) > 0 {
					printDryValidationFeedback(cmd.ErrOrStderr(), failures)
					return errValidation
				}
				return encodeIndentedJSON(cmd.OutOrStdout(), plan.Topology)
			case llm.PlanUnsupported:
				printUnsupported(cmd.ErrOrStderr(), plan.Unsupported)
				return errUnsupported
			default:
				return fmt.Errorf("planner returned unknown plan kind %q", plan.Kind)
			}
		},
	}
	generateSpec.Flags().String("model", "", "LLM model (or VMFORGE_MODEL)")
	verifyCommand := &cobra.Command{
		Use:   "verify <image-or-topology-dir>",
		Short: "Re-run verification against a VM image or a topology output directory",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if info, statErr := os.Stat(args[0]); statErr == nil && info.IsDir() {
				checks, err := pipeline.RunTopologyVerify(cmd.Context(), args[0], pipeline.TopologyOptions{})
				if err != nil {
					return err
				}
				verified := printCheckSummary(cmd.OutOrStdout(), checks)
				fmt.Fprintf(cmd.OutOrStdout(), "verified: %t\n", verified)
				if !verified {
					return errVerification
				}
				return nil
			}
			checks, err := pipeline.RunVerify(cmd.Context(), args[0], pipeline.Options{})
			if err != nil {
				return err
			}
			verified := printCheckSummary(cmd.OutOrStdout(), checks)
			fmt.Fprintf(cmd.OutOrStdout(), "verified: %t\n", verified)
			if !verified {
				return errVerification
			}
			return nil
		},
	}
	evalCommand := &cobra.Command{
		Use:   "eval --suite prompts/",
		Short: "Run the evaluation suite and compare both arms",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			suitePath, _ := cmd.Flags().GetString("suite")
			suite, err := eval.LoadSuite(suitePath)
			if err != nil {
				return err
			}
			model, _ := cmd.Flags().GetString("model")
			generator, err := newGenerator(model)
			if err != nil {
				return err
			}
			scriptGenerator, ok := generator.(llm.ScriptGenerator)
			if !ok {
				return fmt.Errorf("configured LLM generator does not support direct script generation")
			}
			report, err := runSuite(cmd.Context(), suite,
				eval.NewVMForgeArm(generator, pipeline.Options{}),
				eval.NewBaselineArm(scriptGenerator, pipeline.Options{}),
			)
			if err != nil {
				return err
			}
			fmt.Fprint(cmd.OutOrStdout(), eval.RenderTable(report))
			return nil
		},
	}
	evalCommand.Flags().String("suite", "", "directory containing evaluation prompts")
	evalCommand.Flags().String("model", "", "LLM model for both evaluation arms (or VMFORGE_MODEL)")
	_ = evalCommand.MarkFlagRequired("suite")
	manifestCommand := &cobra.Command{
		Use:   "manifest <image-or-topology-dir>",
		Short: "Print the audit report for a VM image or topology",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if info, statErr := os.Stat(args[0]); statErr == nil && info.IsDir() {
				record, err := manifest.LoadTopology(manifest.PathForTopology(args[0]))
				if err != nil {
					return err
				}
				printTopologyManifestSummary(cmd.OutOrStdout(), record)
				return nil
			}
			record, err := manifest.Load(manifest.PathForImage(args[0]))
			if err != nil {
				return err
			}
			encoder := json.NewEncoder(cmd.OutOrStdout())
			encoder.SetIndent("", "  ")
			if err := encoder.Encode(record); err != nil {
				return fmt.Errorf("print manifest: %w", err)
			}
			return nil
		},
	}

	root.AddCommand(validate, build, generateSpec, verifyCommand, evalCommand, manifestCommand)
	return root
}

func loadValidSpec(path string, stderr io.Writer) (spec.VMSpec, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return spec.VMSpec{}, fmt.Errorf("read spec: %w", err)
	}
	return parseValidSpec(data, stderr)
}

func parseValidSpec(data []byte, stderr io.Writer) (spec.VMSpec, error) {
	parsed, parseErrors := spec.Parse(data)
	if len(parseErrors) > 0 {
		printValidationErrors(stderr, parseErrors)
		return spec.VMSpec{}, errValidation
	}
	if validationErrors := spec.Validate(parsed); len(validationErrors) > 0 {
		printValidationErrors(stderr, validationErrors)
		return spec.VMSpec{}, errValidation
	}
	if violations := policy.Default().Check(parsed); len(violations) > 0 {
		for _, violation := range violations {
			fmt.Fprintf(stderr, "%s: %s (rule: %s)\n", violation.Field, violation.Message, violation.Rule)
		}
		return spec.VMSpec{}, errValidation
	}
	return parsed, nil
}

func loadValidTopology(data []byte, stderr io.Writer) (topology.Topology, *catalog.Catalog, error) {
	parsed, parseErrors := topology.Parse(data)
	if len(parseErrors) > 0 {
		printValidationErrors(stderr, parseErrors)
		return topology.Topology{}, nil, errValidation
	}
	cat, err := catalog.Default()
	if err != nil {
		return topology.Topology{}, nil, fmt.Errorf("load default catalog: %w", err)
	}
	if validationErrors := topology.Validate(parsed, cat); len(validationErrors) > 0 {
		printValidationErrors(stderr, validationErrors)
		return topology.Topology{}, nil, errValidation
	}
	return parsed, cat, nil
}

func validateTopologyFile(data []byte, stdout, stderr io.Writer) error {
	top, cat, err := loadValidTopology(data, stderr)
	if err != nil {
		return err
	}
	expanded, err := topology.Expand(top, cat)
	if err != nil {
		fmt.Fprintf(stderr, "$: %v\n", err)
		return errValidation
	}
	if _, err := topology.Links(expanded, cat); err != nil {
		fmt.Fprintf(stderr, "$: %v\n", err)
		return errValidation
	}
	host, err := policy.ReadHost(".")
	if err != nil {
		return fmt.Errorf("read host resources: %w", err)
	}
	resources := make([]policy.NodeResources, 0, len(expanded))
	totalCPUs := 0
	totalMemoryMB := 0
	for _, node := range expanded {
		resources = append(resources, policy.NodeResources{
			Name:     node.Name,
			CPUs:     node.Resources.CPUs,
			MemoryMB: node.Resources.MemoryMB,
			DiskGB:   node.Resources.DiskGB,
		})
		totalCPUs += node.Resources.CPUs
		totalMemoryMB += node.Resources.MemoryMB
	}
	if violations := policy.Default().CheckTopology(resources, host, policy.DefaultTopologyLimits()); len(violations) > 0 {
		for _, violation := range violations {
			fmt.Fprintf(stderr, "%s: %s (rule: %s)\n", violation.Field, violation.Message, violation.Rule)
		}
		return errValidation
	}
	fmt.Fprintln(stdout, "OK")
	fmt.Fprintf(stdout, "topology: %s, nodes: %d, networks: %d, cpus: %d, memory_mb: %d\n",
		top.Name, len(expanded), len(top.Networks), totalCPUs, totalMemoryMB)
	return nil
}

func printTopologyBuildSummary(output io.Writer, result pipeline.TopologyResult) {
	fmt.Fprintf(output, "topology: %s\n", result.Dir)
	fmt.Fprintf(output, "manifest: %s\n", result.ManifestPath)
	fmt.Fprintf(output, "verified: %t\n", result.Verified)
	for _, node := range result.Manifest.Nodes {
		fmt.Fprintf(output, "node %s: %s\n", node.Name, filepath.Join(result.Dir, node.Image))
	}
	printCheckSummary(output, result.Checks)
	printAsBuiltSummary(output, result.AsBuiltChecks)
}

func printTopologyManifestSummary(output io.Writer, record manifest.TopologyManifest) {
	fmt.Fprintf(output, "name: %s\n", record.Topology.Name)
	fmt.Fprintf(output, "verified: %t\n", record.Verified)
	fmt.Fprintf(output, "networks: %s\n", joinOrNone(record.Topology.Networks))
	roles := make([]string, 0, len(record.Catalog))
	for _, entry := range record.Catalog {
		roles = append(roles, fmt.Sprintf("%s v%d %s", entry.Role, entry.Version, entry.Tier))
	}
	fmt.Fprintf(output, "roles: %s\n", joinOrNone(roles))
	fmt.Fprintln(output, "nodes:")
	for _, node := range record.Nodes {
		fmt.Fprintf(output, "  %s: image %s sha256 %s checks %d\n", node.Name, node.Image, node.ImageSHA256, len(node.Checks))
	}
	timings := fmt.Sprintf("timings: total %s, build %s, boot %s, verify %s",
		record.Timings.Total, record.Timings.Build, record.Timings.Boot, record.Timings.Verify)
	if record.Timings.AsBuilt != 0 {
		timings += fmt.Sprintf(", as-built %s", record.Timings.AsBuilt)
	}
	fmt.Fprintln(output, timings)
	passed, failed := countTopologyChecks(record)
	fmt.Fprintf(output, "checks: %d passed, %d failed\n", passed, failed)
	if len(record.AsBuiltChecks) > 0 || record.AsBuiltVerified {
		asBuiltPassed, asBuiltFailed := countChecks(record.AsBuiltChecks)
		fmt.Fprintf(output, "as-built verified: %t\n", record.AsBuiltVerified)
		fmt.Fprintf(output, "as-built checks: %d passed, %d failed\n", asBuiltPassed, asBuiltFailed)
	}
}

func joinOrNone(values []string) string {
	if len(values) == 0 {
		return "none"
	}
	return strings.Join(values, ", ")
}

func countChecks(checks []verify.Check) (int, int) {
	passed := 0
	failed := 0
	for _, check := range checks {
		if check.Passed {
			passed++
		} else {
			failed++
		}
	}
	return passed, failed
}

func countTopologyChecks(record manifest.TopologyManifest) (int, int) {
	passed := 0
	failed := 0
	count := func(checks []verify.Check) {
		checkPassed, checkFailed := countChecks(checks)
		passed += checkPassed
		failed += checkFailed
	}
	for _, node := range record.Nodes {
		count(node.Checks)
	}
	count(record.CrossNodeChecks)
	return passed, failed
}

func printBuildSummary(output io.Writer, result pipeline.Result) {
	fmt.Fprintf(output, "image: %s\n", result.ImagePath)
	fmt.Fprintf(output, "manifest: %s\n", result.ManifestPath)
	fmt.Fprintf(output, "verified: %t\n", result.Verified)
	if result.Attempts > 0 {
		usage := llm.TokenUsage{TokensIn: result.TokensIn, TokensOut: result.TokensOut, CacheTokens: result.CacheTokens}
		fmt.Fprint(output, formatUsageLine(usage, result.Manifest.CostUSD))
	}
	printCheckSummary(output, result.Checks)
	printAsBuiltSummary(output, result.AsBuiltChecks)
}

func encodeIndentedJSON(output io.Writer, value any) error {
	encoder := json.NewEncoder(output)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(value); err != nil {
		return fmt.Errorf("print plan: %w", err)
	}
	return nil
}

func plannerUsage(planner llm.Planner) (llm.TokenUsage, bool) {
	reporter, ok := planner.(llm.UsageReporter)
	if !ok {
		return llm.TokenUsage{}, false
	}
	return reporter.Usage(), true
}

func printPlannerUsage(output io.Writer, planner llm.Planner, usageBefore llm.TokenUsage, fallbackModel string) {
	usageAfter, ok := plannerUsage(planner)
	if !ok {
		return
	}
	usage := llm.TokenUsage{
		TokensIn:    usageAfter.TokensIn - usageBefore.TokensIn,
		TokensOut:   usageAfter.TokensOut - usageBefore.TokensOut,
		CacheTokens: usageAfter.CacheTokens - usageBefore.CacheTokens,
	}
	resolvedModel := fallbackModel
	if identified, ok := planner.(llm.ModelIdentifier); ok && identified.Model() != "" {
		resolvedModel = identified.Model()
	}
	var cost *float64
	if value, ok := llm.CostUSD(usage, resolvedModel); ok {
		cost = &value
	}
	fmt.Fprint(output, formatUsageLine(usage, cost))
}

func printUnsupported(output io.Writer, unsupported *llm.Unsupported) {
	if unsupported == nil {
		fmt.Fprintln(output, "unsupported: request cannot be satisfied with the current catalog")
		fmt.Fprintln(output, "closest roles: none")
		return
	}
	fmt.Fprintf(output, "unsupported: %s\n", unsupported.Reason)
	fmt.Fprintf(output, "closest roles: %s\n", joinOrNone(unsupported.Closest))
}

func formatUsageLine(usage llm.TokenUsage, cost *float64) string {
	line := fmt.Sprintf("tokens: %d in, %d out, %d cache", usage.TokensIn, usage.TokensOut, usage.CacheTokens)
	if cost != nil {
		line += fmt.Sprintf("; cost: $%.6f", *cost)
	}
	return line + "\n"
}

func printDryValidationFeedback(output io.Writer, feedback []llm.FeedbackItem) {
	for _, failure := range feedback {
		if failure.Class == llm.FailurePolicy {
			fmt.Fprintf(output, "%s: %s (rule: %s)\n", failure.Field, failure.Message, failure.Rule)
			continue
		}
		fmt.Fprintf(output, "%s: %s\n", failure.Field, failure.Message)
	}
}

func printCheckSummary(output io.Writer, checks []verify.Check) bool {
	passed := 0
	failed := 0
	for _, check := range checks {
		if check.Passed {
			passed++
			continue
		}
		failed++
		fmt.Fprintf(output, "failed: %s\n  expected: %s\n  observed: %s\n", check.ID, check.Expected, check.Observed)
	}
	fmt.Fprintf(output, "checks: %d passed, %d failed\n", passed, failed)
	return failed == 0
}

func printAsBuiltSummary(output io.Writer, checks []verify.Check) bool {
	passed := 0
	failed := 0
	for _, check := range checks {
		if check.Passed {
			passed++
			continue
		}
		failed++
		fmt.Fprintf(output, "failed as-built: %s\n  expected: %s\n  observed: %s\n", check.ID, check.Expected, check.Observed)
	}
	fmt.Fprintf(output, "as-built: %d passed, %d failed\n", passed, failed)
	return failed == 0
}

func notImplemented(cmd *cobra.Command, _ []string) error {
	return fmt.Errorf("%s: not implemented", cmd.Name())
}

func printValidationErrors(output io.Writer, validationErrors []spec.ValidationError) {
	for _, validationError := range validationErrors {
		fmt.Fprintf(output, "%s: %s\n", validationError.Field, validationError.Message)
	}
}

func run(args []string, stdout, stderr io.Writer) int {
	root := newRootCommand()
	root.SetOut(stdout)
	root.SetErr(stderr)
	root.SetArgs(args)
	if err := root.Execute(); err != nil {
		if !errors.Is(err, errValidation) && !errors.Is(err, errVerification) && !errors.Is(err, errUnsupported) {
			fmt.Fprintln(stderr, err)
		}
		return 1
	}
	return 0
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}
