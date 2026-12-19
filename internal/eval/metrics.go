package eval

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// PromptResult records all observable outcomes for one prompt and one arm.
type PromptResult struct {
	ID                      string        `json:"id"`
	Arm                     string        `json:"arm"`
	Verified                bool          `json:"verified"`
	FirstAttemptSuccess     bool          `json:"first_attempt_success"`
	Attempts                int           `json:"attempts"`
	Retries                 int           `json:"retries"`
	Duration                time.Duration `json:"duration"`
	TokensIn                int64         `json:"tokens_in"`
	TokensOut               int64         `json:"tokens_out"`
	CacheTokens             int64         `json:"cache_tokens"`
	CostUSD                 *float64      `json:"cost_usd,omitempty"`
	PolicyViolationsBlocked int           `json:"policy_violations_blocked"`
	Error                   string        `json:"error,omitempty"`
}

// ArmReport aggregates metrics while retaining every per-prompt result.
type ArmReport struct {
	Arm                     string         `json:"arm"`
	FirstAttemptSuccessRate float64        `json:"first_attempt_success_rate"`
	SuccessRate             float64        `json:"success_rate"`
	MeanRetries             float64        `json:"mean_retries"`
	TotalDuration           time.Duration  `json:"total_duration"`
	TokensIn                int64          `json:"tokens_in"`
	TokensOut               int64          `json:"tokens_out"`
	CacheTokens             int64          `json:"cache_tokens"`
	CostUSD                 *float64       `json:"cost_usd,omitempty"`
	PolicyViolationsBlocked int            `json:"policy_violations_blocked"`
	Results                 []PromptResult `json:"results"`
}

// Report contains one comparative report for each executed arm.
type Report struct {
	Arms []ArmReport `json:"arms"`
}

// Arm executes prompts using one generation strategy.
type Arm interface {
	Name() string
	Run(ctx context.Context, prompt Prompt) (PromptResult, error)
}

// Aggregate computes arm-level metrics from per-prompt results without side effects.
func Aggregate(arm string, results []PromptResult) ArmReport {
	report := ArmReport{Arm: arm, Results: append([]PromptResult(nil), results...)}
	var totalCost float64
	hasCost := false
	for _, result := range results {
		if result.FirstAttemptSuccess {
			report.FirstAttemptSuccessRate++
		}
		if result.Verified {
			report.SuccessRate++
		}
		report.MeanRetries += float64(result.Retries)
		report.TotalDuration += result.Duration
		report.TokensIn += result.TokensIn
		report.TokensOut += result.TokensOut
		report.CacheTokens += result.CacheTokens
		if result.CostUSD != nil {
			totalCost += *result.CostUSD
			hasCost = true
		}
		report.PolicyViolationsBlocked += result.PolicyViolationsBlocked
	}
	if len(results) > 0 {
		count := float64(len(results))
		report.FirstAttemptSuccessRate /= count
		report.SuccessRate /= count
		report.MeanRetries /= count
	}
	if hasCost {
		report.CostUSD = &totalCost
	}
	return report
}

// RunSuite executes every prompt on every arm in deterministic order. Arm
// failures are isolated to their PromptResult so the comparison can complete.
func RunSuite(ctx context.Context, suite []Prompt, arms ...Arm) (Report, error) {
	if len(arms) == 0 {
		return Report{}, fmt.Errorf("at least one evaluation arm is required")
	}
	names := make(map[string]struct{}, len(arms))
	for _, arm := range arms {
		if arm == nil {
			return Report{}, fmt.Errorf("evaluation arm is required")
		}
		name := strings.TrimSpace(arm.Name())
		if name == "" {
			return Report{}, fmt.Errorf("evaluation arm name is required")
		}
		if _, exists := names[name]; exists {
			return Report{}, fmt.Errorf("duplicate arm name %q", name)
		}
		names[name] = struct{}{}
	}

	report := Report{Arms: make([]ArmReport, 0, len(arms))}
	for _, arm := range arms {
		results := make([]PromptResult, 0, len(suite))
		for _, prompt := range suite {
			if err := ctx.Err(); err != nil {
				return Report{}, err
			}
			result, err := arm.Run(ctx, prompt)
			result.ID = prompt.ID
			result.Arm = arm.Name()
			if err != nil {
				result.Verified = false
				result.FirstAttemptSuccess = false
				if result.Error == "" {
					result.Error = err.Error()
				} else {
					result.Error += "; " + err.Error()
				}
			}
			results = append(results, result)
		}
		report.Arms = append(report.Arms, Aggregate(arm.Name(), results))
	}
	return report, nil
}

// RenderTable renders a deterministic Markdown comparison of all arms.
func RenderTable(report Report) string {
	var output strings.Builder
	output.WriteString("| Arm | First-attempt success | Success | Mean retries | Total duration | Tokens in | Tokens out | Cache tokens | Cost (USD) | Policy violations blocked |\n")
	output.WriteString("| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |\n")
	for _, arm := range report.Arms {
		renderArmRow(&output, arm)
	}
	if len(report.Arms) > 0 {
		var results []PromptResult
		for _, arm := range report.Arms {
			results = append(results, arm.Results...)
		}
		renderArmRow(&output, Aggregate("total", results))
	}
	return output.String()
}

func renderArmRow(output *strings.Builder, arm ArmReport) {
	cost := "n/a"
	if arm.CostUSD != nil {
		cost = fmt.Sprintf("$%.6f", *arm.CostUSD)
	}
	fmt.Fprintf(output, "| %s | %.1f%% | %.1f%% | %.2f | %s | %d | %d | %d | %s | %d |\n",
		arm.Arm,
		100*arm.FirstAttemptSuccessRate,
		100*arm.SuccessRate,
		arm.MeanRetries,
		arm.TotalDuration,
		arm.TokensIn,
		arm.TokensOut,
		arm.CacheTokens,
		cost,
		arm.PolicyViolationsBlocked,
	)
}

// RenderJSON returns the complete report as indented JSON with a trailing newline.
func RenderJSON(report Report) ([]byte, error) {
	encoded, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("encode evaluation report: %w", err)
	}
	return append(encoded, '\n'), nil
}
