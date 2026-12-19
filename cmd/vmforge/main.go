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

	"github.com/judainho/vmforge/internal/catalog"
	"github.com/judainho/vmforge/internal/eval"
	"github.com/judainho/vmforge/internal/llm"
	"github.com/judainho/vmforge/internal/manifest"
	"github.com/judainho/vmforge/internal/pipeline"
	"github.com/judainho/vmforge/internal/policy"
	"github.com/judainho/vmforge/internal/spec"
	"github.com/judainho/vmforge/internal/topology"
	"github.com/judainho/vmforge/internal/verify"
	"github.com/spf13/cobra"
)

var (
	errValidation   = errors.New("spec validation failed")
	errVerification = errors.New("verification failed")
)

type generatorFactory func(model string) (llm.SpecGenerator, error)
type evaluationRunner func(context.Context, []eval.Prompt, ...eval.Arm) (eval.Report, error)

func newRootCommand() *cobra.Command {
	return newRootCommandWithGenerator(func(model string) (llm.SpecGenerator, error) {
		return llm.NewClient(llm.Options{Model: model})
	})
}

func newRootCommandWithGenerator(newGenerator generatorFactory) *cobra.Command {
	return newRootCommandWithEvaluation(newGenerator, eval.RunSuite)
}

func newRootCommandWithEvaluation(newGenerator generatorFactory, runSuite evaluationRunner) *cobra.Command {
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
		Short: "Generate, build, and verify a VM image or topology",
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
			generator, generatorErr := newGenerator(model)
			if generatorErr != nil {
				return generatorErr
			}
			result, err := pipeline.RunPrompt(cmd.Context(), args[0], generator, pipeline.Options{})
			if err != nil {
				return err
			}
			printBuildSummary(cmd.OutOrStdout(), result)
			if !result.Verified {
				return errVerification
			}
			return nil
		},
	}
	build.Flags().String("from", "", "build from an existing spec file")
	build.Flags().String("model", "", "LLM model for prompt-based generation (or VMFORGE_MODEL)")

	generateSpec := &cobra.Command{
		Use:   "spec <description>",
		Short: "Generate and print a VM spec",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			model, _ := cmd.Flags().GetString("model")
			generator, err := newGenerator(model)
			if err != nil {
				return err
			}
			usageReporter, reportsUsage := generator.(llm.UsageReporter)
			var usageBefore llm.TokenUsage
			if reportsUsage {
				usageBefore = usageReporter.Usage()
			}
			input, err := generator.Generate(cmd.Context(), args[0], nil)
			if err != nil {
				return fmt.Errorf("generate spec: %w", err)
			}
			if reportsUsage {
				usageAfter := usageReporter.Usage()
				usage := llm.TokenUsage{
					TokensIn:    usageAfter.TokensIn - usageBefore.TokensIn,
					TokensOut:   usageAfter.TokensOut - usageBefore.TokensOut,
					CacheTokens: usageAfter.CacheTokens - usageBefore.CacheTokens,
				}
				resolvedModel := model
				if identified, ok := generator.(llm.ModelIdentifier); ok {
					resolvedModel = identified.Model()
				}
				var cost *float64
				if value, ok := llm.CostUSD(usage, resolvedModel); ok {
					cost = &value
				}
				fmt.Fprint(cmd.ErrOrStderr(), formatUsageLine(usage, cost))
			}
			if failures := pipeline.DryValidate(input); len(failures) > 0 {
				printDryValidationFeedback(cmd.ErrOrStderr(), failures)
				return errValidation
			}
			encoder := json.NewEncoder(cmd.OutOrStdout())
			encoder.SetIndent("", "  ")
			if err := encoder.Encode(input); err != nil {
				return fmt.Errorf("print spec: %w", err)
			}
			return nil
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
	fmt.Fprintf(output, "timings: total %s, build %s, boot %s, verify %s\n",
		record.Timings.Total, record.Timings.Build, record.Timings.Boot, record.Timings.Verify)
	passed, failed := countTopologyChecks(record)
	fmt.Fprintf(output, "checks: %d passed, %d failed\n", passed, failed)
}

func joinOrNone(values []string) string {
	if len(values) == 0 {
		return "none"
	}
	return strings.Join(values, ", ")
}

func countTopologyChecks(record manifest.TopologyManifest) (int, int) {
	passed := 0
	failed := 0
	count := func(checks []verify.Check) {
		for _, check := range checks {
			if check.Passed {
				passed++
			} else {
				failed++
			}
		}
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
		if !errors.Is(err, errValidation) && !errors.Is(err, errVerification) {
			fmt.Fprintln(stderr, err)
		}
		return 1
	}
	return 0
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}
