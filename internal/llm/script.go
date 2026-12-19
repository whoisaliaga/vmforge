package llm

import (
	"context"
	"fmt"
	"strings"

	"github.com/anthropics/anthropic-sdk-go"
)

// GenerateScript requests a directly executable bash script without tool use,
// specifications, tests, or correction feedback.
func (c *Claude) GenerateScript(ctx context.Context, prompt string) (string, error) {
	message, err := c.messages.New(ctx, newScriptMessageParams(string(c.model), prompt))
	if err != nil {
		return "", fmt.Errorf("create Claude script message: %w", err)
	}
	if message == nil {
		return "", fmt.Errorf("Claude returned an empty script response")
	}
	c.recordUsage(message.Usage)

	var text strings.Builder
	for _, block := range message.Content {
		if block.Type != "text" {
			continue
		}
		if text.Len() > 0 {
			text.WriteByte('\n')
		}
		text.WriteString(block.Text)
	}
	script := stripScriptCodeFences(text.String())
	if script == "" {
		return "", fmt.Errorf("Claude response did not contain script text")
	}
	return script, nil
}

// Usage returns the cumulative billable usage for spec and script requests.
func (c *Claude) Usage() TokenUsage {
	c.usageMu.Lock()
	defer c.usageMu.Unlock()
	return c.usage
}

func (c *Claude) recordUsage(usage anthropic.Usage) {
	c.usageMu.Lock()
	defer c.usageMu.Unlock()
	c.usage.TokensIn += usage.InputTokens + usage.CacheCreationInputTokens + usage.CacheReadInputTokens
	c.usage.TokensOut += usage.OutputTokens
}

func newScriptMessageParams(model, prompt string) anthropic.MessageNewParams {
	return anthropic.MessageNewParams{
		Model:     anthropic.Model(model),
		MaxTokens: maxResponseTokens,
		System: []anthropic.TextBlockParam{{
			Text: "Write one directly executable bash script for the user's Ubuntu 24.04 VM request. The script will run once as root in a real VM. Install and configure everything requested, including users, SSH key-only authentication, services, and a deny-by-default firewall. Return only the bash script without Markdown fences, explanations, tests, or retry instructions.",
		}},
		Messages: []anthropic.MessageParam{anthropic.NewUserMessage(anthropic.NewTextBlock(
			"Create a bash provisioning script for this request:\n\n" + prompt,
		))},
	}
}

func stripScriptCodeFences(response string) string {
	trimmed := strings.TrimSpace(response)
	if trimmed == "" {
		return ""
	}
	lines := strings.Split(trimmed, "\n")
	if len(lines) >= 2 {
		opening := strings.TrimSpace(lines[0])
		closing := strings.TrimSpace(lines[len(lines)-1])
		language := strings.TrimPrefix(opening, "```")
		if strings.HasPrefix(opening, "```") && closing == "```" {
			switch strings.ToLower(strings.TrimSpace(language)) {
			case "", "bash", "sh", "shell":
				lines = lines[1 : len(lines)-1]
				trimmed = strings.TrimSpace(strings.Join(lines, "\n"))
			}
		}
	}
	if trimmed == "" {
		return ""
	}
	return trimmed + "\n"
}
