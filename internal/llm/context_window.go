package llm

import "strings"

// modelWindowRule maps a lowercase model-name substring to that family's input
// context window in tokens. Rules are checked in order, so more specific
// substrings must precede broader ones (e.g. "gpt-4o" before "gpt-4").
type modelWindowRule struct {
	substr string
	window int
}

// modelWindowRules is a conservative, maintainable registry of known model
// families. Values err toward under-estimating a family's advertised window so
// the derived budget cannot overflow the model. Unlisted models return 0 (see
// ContextWindowForModel) so callers fall back to their configured tier.
var modelWindowRules = []modelWindowRule{
	{"gpt-5", 272000}, // input share of the 400k total window
	{"gpt-4o", 128000},
	{"gpt-4.1", 128000},
	{"gpt-4-turbo", 128000},
	{"gpt-4", 128000},
	{"gpt-3.5", 16385},
	{"o1", 128000},
	{"o3", 128000},
	{"claude", 200000},
	{"deepseek", 65536},
	{"llama", 131072},
	{"mixtral", 32768},
	{"mistral", 32768},
	{"ministral", 131072}, // Ministral 8B; "ministral" does not contain "mistral"
	// Falcon3 carries 32k. Falcon-H1 and H1R advertise more, so 32k is their floor per the
	// under-estimate rule; a locally served route takes the sidecar's real --ctx-size anyway.
	{"falcon", 32768},
	// Qwen3 carries 256k and Qwen2.5 32k, so one "qwen" rule cannot hold both (KOP-408). The
	// separator is required: "qwen32b" is a 32B Qwen2.5 build, not Qwen3.
	{"qwen3:", 262144},
	{"qwen3-", 262144},
	{"qwen3.", 262144},
	{"qwen", 32768},
	// Kimi K2 and K3 carry 256k. There is no bare "k2" rule: that substring also names
	// unrelated small local models (local-chat/k2-horizon-1b).
	{"kimi", 262144},
	{"moonshot-v1-128k", 131072},
	{"moonshot-v1-32k", 32768},
	{"moonshot", 8192}, // moonshot-v1-8k; the smallest variant, per the under-estimate rule
	{"glm", 131072},
	{"minimax", 196608},
	// Gemini 1.5, 2.x, and 3.x carry 1M+ windows; Gemini 1.0 Pro carries 32k, so
	// bare "gemini" must fall back to the smallest family window (KOP-460).
	{"gemini-3", 1048576},
	{"gemini-2", 1048576},
	{"gemini-1.5", 1048576},
	{"gemini", 32768},
	{"grok", 131072},
	{"command-r", 128000},
	{"yi-", 4096}, // base Yi; the 16k/32k/200k variants exceed this, never the reverse
	{"gemma", 8192},
	{"phi", 16384},
}

// ContextWindowForModel returns the input context window (in tokens) for a known
// model family, or 0 when the model is unknown. The model spec may be a bare
// name or "provider/model"; the provider prefix is ignored. Matching is
// case-insensitive and substring-based against modelWindowRules.
//
// Returning 0 for unknown models is deliberate: the budget caller falls back to
// its configured tier rather than guessing a window that might overflow the
// model.
func ContextWindowForModel(model string) int {
	model = strings.ToLower(strings.TrimSpace(model))
	if model == "" {
		return 0
	}
	if idx := strings.Index(model, "/"); idx >= 0 {
		model = model[idx+1:]
	}
	for _, rule := range modelWindowRules {
		if strings.Contains(model, rule.substr) {
			return rule.window
		}
	}
	return 0
}

// Window-source labels, recorded beside the window itself so an RCA reader can tell a MEASURED
// window from a guessed one without reading the host config. The distinction is not cosmetic: the
// sidecar number is the server's real --ctx-size, while the table number is a substring guess off
// the model name that was wrong on both production hosts for three days (see
// Service.RouteServedByLocalChatHost).
const (
	WindowSourceSidecar  = "sidecar"  // the local chat host's resolved --ctx-size
	WindowSourceTable    = "table"    // ContextWindowForModel, a static name->window guess
	WindowSourceProvider = "provider" // a local server's own /v1/models report of the window it accepts
	WindowSourceUnknown  = "unknown"  // neither applies; the caller falls back to its tier
)

// ClampContextWindow picks the window to trust for one route, and names its source.
//
// The sidecar number WINS over the table whenever the route is served by the bundled chat host.
// It is the window the server was started with and the only window it will accept. An earlier
// min() rule threw away half the serving window on every turn for three days on vince, where the
// table guessed 8192 for gemma on a 16384-token server.
//
// This rule lives in package llm because two callers need the same answer: the daemon budgets the
// turn with it (applyContextWindow) and the dispatch guard refuses an oversized request with it
// (guardContextCapacity). A window rule that is written twice is a window rule that will be
// corrected once.
func ClampContextWindow(staticWindow, bundledCtxSize int, servedLocally bool, servedWindow int) (int, string) {
	if servedLocally && bundledCtxSize > 0 {
		return bundledCtxSize, WindowSourceSidecar
	}
	// A local server that reports its own window outranks the name table for the same reason the
	// sidecar does: it is the window the server will accept (Strata: 32768, table: 262144).
	if servedWindow > 0 {
		return servedWindow, WindowSourceProvider
	}
	if staticWindow > 0 {
		return staticWindow, WindowSourceTable
	}
	return 0, WindowSourceUnknown
}
