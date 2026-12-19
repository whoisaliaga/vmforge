package llm

import (
	"context"
	"fmt"
	"strings"
)

// GenerateScript requests a directly executable bash script without tools,
// specifications, tests, or correction feedback.
func (c *Client) GenerateScript(ctx context.Context, prompt string) (string, error) {
	response, err := c.chatCompletion(ctx, newScriptRequest(c.model, prompt))
	if err != nil {
		return "", fmt.Errorf("create script chat completion: %w", err)
	}
	if len(response.Choices) == 0 {
		return "", fmt.Errorf("script chat completion returned no choices")
	}
	script := stripScriptCodeFences(response.Choices[0].Message.Content)
	if script == "" {
		return "", fmt.Errorf("chat completion did not contain script text")
	}
	return script, nil
}

// Usage returns the cumulative billable usage for spec and script requests.
func (c *Client) Usage() TokenUsage {
	c.usageMu.Lock()
	defer c.usageMu.Unlock()
	return c.usage
}

func (c *Client) recordUsage(usage TokenUsage) {
	c.usageMu.Lock()
	defer c.usageMu.Unlock()
	c.usage.TokensIn += usage.TokensIn
	c.usage.TokensOut += usage.TokensOut
	c.usage.CacheTokens += usage.CacheTokens
}

func newScriptRequest(model, prompt string) chatRequest {
	return chatRequest{
		Model:     model,
		MaxTokens: maxResponseTokens,
		Messages: []chatMessage{
			{Role: "system", Content: "Write one directly executable bash script for the user's Ubuntu 24.04 VM request. The script will run once as root in a real VM. Install and configure everything requested, including users, SSH key-only authentication, services, and a deny-by-default firewall. Return only the bash script without Markdown fences, explanations, tests, or retry instructions."},
			{Role: "user", Content: "Create a bash provisioning script for this request:\n\n" + prompt},
		},
	}
}

func stripScriptCodeFences(response string) string {
	trimmed := stripCodeFences(response, "", "bash", "sh", "shell")
	if trimmed == "" {
		return ""
	}
	return trimmed + "\n"
}

func stripJSONCodeFences(response string) string {
	return stripCodeFences(response, "", "json")
}

func stripCodeFences(response string, languages ...string) string {
	trimmed := strings.TrimSpace(response)
	if trimmed == "" {
		return ""
	}
	lines := strings.Split(trimmed, "\n")
	if len(lines) >= 2 {
		opening := strings.TrimSpace(lines[0])
		closing := strings.TrimSpace(lines[len(lines)-1])
		language := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(opening, "```")))
		if strings.HasPrefix(opening, "```") && closing == "```" {
			for _, allowed := range languages {
				if language == allowed {
					return strings.TrimSpace(strings.Join(lines[1:len(lines)-1], "\n"))
				}
			}
		}
	}
	return trimmed
}
