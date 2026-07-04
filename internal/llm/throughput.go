package llm

import "strings"

// EstimateOutputTokens approximates the token count of generated text (~4 chars per token,
// rune-safe) for throughput estimation where an exact provider token count is unavailable on
// the benchmark path.
func EstimateOutputTokens(text string) int {
	runes := len([]rune(strings.TrimSpace(text)))
	if runes == 0 {
		return 0
	}
	toks := runes / 4
	if toks < 1 {
		toks = 1
	}
	return toks
}

// EffectiveTokensPerSecond is the measured END-TO-END generation throughput: estimated
// output tokens divided by the model-attributable wall-time in seconds. It reflects what a
// user actually experiences on this host (prompt-eval + generation together), which is the
// throughput signal model selection needs beyond a static RAM-footprint fit — a model can
// fit RAM yet generate too slowly to be usable. Returns 0 when there is no output or no
// measurable latency; never divides by zero and never returns a negative rate.
func EffectiveTokensPerSecond(responseText string, modelLatencyMs int64) float64 {
	if modelLatencyMs <= 0 {
		return 0
	}
	toks := EstimateOutputTokens(responseText)
	if toks == 0 {
		return 0
	}
	return float64(toks) / (float64(modelLatencyMs) / 1000.0)
}
