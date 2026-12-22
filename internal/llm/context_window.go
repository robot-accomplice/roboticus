package llm

import "strings"

// ContextWindowForModel returns the input context window (in tokens) for a known
// model family from model_capabilities.toml, or 0 when the model is unknown (KOP-216).
// The model spec may be a bare name or "provider/model"; the provider prefix is ignored.
//
// Returning 0 for unknown models is deliberate: the budget caller falls back to
// its configured tier rather than guessing a window that might overflow the
// model.
func ContextWindowForModel(model string) int {
	norm := normalizeModelForCapabilityLookup(model)
	if norm == "" {
		return 0
	}
	for _, entry := range loadModelCapabilities() {
		if entry.Match != "" && entry.ContextWindow > 0 && strings.Contains(norm, entry.Match) {
			return entry.ContextWindow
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
