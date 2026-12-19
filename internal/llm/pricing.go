package llm

// modelPricing contains USD prices per one million tokens.
type modelPricing struct {
	input  float64
	output float64
	cache  float64
}

var pricingByModel = map[string]modelPricing{
	DefaultModel: {input: 0.12, output: 0.48, cache: 0.002},
}

// CostUSD estimates the request cost from the configured per-model prices.
// prompt_tokens includes cached tokens, so cached tokens are excluded from the
// regular input quantity and charged only at their lower cache rate. The
// boolean is false when the model has no known pricing.
func CostUSD(usage TokenUsage, model string) (float64, bool) {
	pricing, ok := pricingByModel[model]
	if !ok {
		return 0, false
	}
	uncachedInput := usage.TokensIn - usage.CacheTokens
	if uncachedInput < 0 {
		uncachedInput = 0
	}
	cost := float64(uncachedInput)*pricing.input +
		float64(usage.TokensOut)*pricing.output +
		float64(usage.CacheTokens)*pricing.cache
	return cost / 1_000_000, true
}
