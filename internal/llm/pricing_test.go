package llm

import (
	"math"
	"testing"
)

func TestCostUSD(t *testing.T) {
	usage := TokenUsage{TokensIn: 1_000_000, TokensOut: 500_000, CacheTokens: 200_000}
	got, ok := CostUSD(usage, DefaultModel)
	if !ok {
		t.Fatal("CostUSD() ok = false for default model")
	}
	// Cached tokens are a subset of prompt_tokens and are charged only at the
	// cache rate: 800k input, 500k output, and 200k cached tokens.
	want := 0.8*0.12 + 0.5*0.48 + 0.2*0.002
	if math.Abs(got-want) > 1e-12 {
		t.Errorf("CostUSD() = %.12f, want %.12f", got, want)
	}
}

func TestCostUSDUnknownModel(t *testing.T) {
	if got, ok := CostUSD(TokenUsage{TokensIn: 100, TokensOut: 50}, "unknown-model"); ok || got != 0 {
		t.Errorf("CostUSD(unknown) = %f, %t; want 0, false", got, ok)
	}
}

func TestCostUSDZeroUsage(t *testing.T) {
	if got, ok := CostUSD(TokenUsage{}, DefaultModel); !ok || got != 0 {
		t.Errorf("CostUSD(zero) = %f, %t; want known zero cost", got, ok)
	}
}
