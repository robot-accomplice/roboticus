package mechanic

import "fmt"

// Tool-bloat thresholds. Central named constants, conservative: only a SUSTAINED,
// clearly-above-base tool surface is flagged, because a high tool count can be legitimate
// on a genuinely tool-heavy workload — so the repair is propose-only (the operator decides).
const (
	// toolBloatMinTurns is how many recent turns must exceed the bloat count before the
	// mechanic concludes the exposed tool surface is inflating prompts.
	toolBloatMinTurns = 5
	// toolBloatToolCount is the per-turn exposed-tool count at/above which a turn is "bloated".
	// It sits well above the lean base (core.LeanToolSearchTopK) plus normal on-demand pull,
	// so ordinary shaped turns never trip it.
	toolBloatToolCount = 10
)

// toolBloatReason is the stable reason code for the tool-surface-bloat conclusion.
const toolBloatReason = "tool_surface_bloat"

// ToolSearchReductionRecommendation is the mechanic's CONCLUDE + RECOMMEND output for the
// tool-bloat case: a proposed tool_search.top_k reduction toward the lean base, with the
// evidence. nil means no actionable conclusion (the healthy default).
type ToolSearchReductionRecommendation struct {
	Conclusion   string
	ReasonCode   string
	Evidence     string
	CurrentTopK  int
	ProposedTopK int
}

// concludeToolBloat is the deterministic CONCLUDE + RECOMMEND rule for tool-surface bloat.
// It fires only when top_k is above the lean base (otherwise there is nothing to trim) AND
// at least toolBloatMinTurns recent turns exposed toolBloatToolCount+ tools — the tool
// schema then dominates every prompt (the measured cross-box latency driver). It recommends
// reducing tool_search.top_k back to the lean base; the model still pulls more on demand via
// request_tools, so this trims the always-present head, not the model's reach. Returns nil
// when the surface is already lean or the bloat is not sustained.
func concludeToolBloat(toolCounts []int, currentTopK, baseTopK int) *ToolSearchReductionRecommendation {
	if currentTopK <= baseTopK {
		return nil
	}
	var bloated, peak int
	for _, c := range toolCounts {
		if c >= toolBloatToolCount {
			bloated++
		}
		if c > peak {
			peak = c
		}
	}
	if bloated < toolBloatMinTurns {
		return nil
	}
	return &ToolSearchReductionRecommendation{
		Conclusion:   "the exposed tool surface is inflating every prompt (the dominant prompt-latency driver)",
		ReasonCode:   toolBloatReason,
		Evidence:     fmt.Sprintf("%d recent turns exposed >= %d tools (peak %d); tool_search.top_k=%d, lean base=%d", bloated, toolBloatToolCount, peak, currentTopK, baseTopK),
		CurrentTopK:  currentTopK,
		ProposedTopK: baseTopK,
	}
}
