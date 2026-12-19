package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/judainho/vmforge/internal/eval"
	"github.com/judainho/vmforge/internal/llm"
	"github.com/judainho/vmforge/internal/manifest"
	"github.com/judainho/vmforge/internal/pipeline"
	"github.com/judainho/vmforge/internal/policy"
	"github.com/judainho/vmforge/internal/spec"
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
		Use:   "validate <spec.yaml>",
		Short: "Validate a VM spec against its schema and security policies",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if _, err := loadValidSpec(args[0], cmd.ErrOrStderr()); err != nil {
				return err
			}
			fmt.Fprintln(cmd.OutOrStdout(), "OK")
			return nil
		},
	}

	build := &cobra.Command{
		Use:   "build [description]",
		Short: "Generate, build, and verify a VM image",
		Args: func(cmd *cobra.Command, args []string) error {
			from, _ := cmd.Flags().GetString("from")
			if from != "" {
				return cobra.NoArgs(cmd, args)
			}
			return cobra.ExactArgs(1)(cmd, args)
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			from, _ := cmd.Flags().GetString("from")
			var result pipeline.Result
			var err error
			if from != "" {
				input, loadErr := loadValidSpec(from, cmd.ErrOrStderr())
				if loadErr != nil {
					return loadErr
				}
				result, err = pipeline.RunBuild(cmd.Context(), input, pipeline.Options{})
			} else {
				model, _ := cmd.Flags().GetString("model")
				generator, generatorErr := newGenerator(model)
				if generatorErr != nil {
					return generatorErr
				}
				result, err = pipeline.RunPrompt(cmd.Context(), args[0], generator, pipeline.Options{})
			}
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
		Use:   "verify <image>",
		Short: "Re-run verification against a VM image",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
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
		Use:   "manifest <image>",
		Short: "Print the audit report for a VM image",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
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
