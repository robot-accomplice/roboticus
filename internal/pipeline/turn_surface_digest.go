// Code organization: part of package pipeline, split from turn_policy_filter.go (~500-line cap).
package pipeline

import (
	"context"
	"crypto/sha256"
	"encoding/hex"

	"roboticus/internal/llm"
)

// toolSurfaceDigest reduces an installed tool surface to a short digest of the bytes
// that reach the prompt (KOP-419).
//
// It covers the NAME, DESCRIPTION and PARAMETER SCHEMA of each def, in surface order,
// because the chat template renders all three into the system block and the order is
// part of the byte sequence. A digest of names alone would call a reworded description
// or a reordered set "unchanged" while the llama.cpp prefix cache was cleared.
func toolSurfaceDigest(defs []llm.ToolDef) string {
	if len(defs) == 0 {
		return ""
	}
	h := sha256.New()
	for _, d := range defs {
		h.Write([]byte(d.Function.Name))
		h.Write([]byte{0})
		h.Write([]byte(d.Function.Description))
		h.Write([]byte{0})
		h.Write(d.Function.Parameters)
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

// recordToolSurfaceInstalled records the surface this turn installed and whether it
// differs from the previous turn's (KOP-419).
//
// WHY. The freeze claims the rendered tool block holds its bytes from turn to turn, so
// llama.cpp keeps the KV cache and the turn does not pay a re-prefill (about 44s for
// 5.8k tokens on the test host). Until now nothing recorded whether that held. A soak
// could only infer it from latency, which is the number the freeze is meant to explain:
// the evidence and the claim were the same measurement.
//
// A change on a frozen turn is a defect, not information, so it is recorded as a
// warning. A change on a ranked turn is expected: ranking is per query by design.
func recordToolSurfaceInstalled(ctx context.Context, session *Session, stage string) {
	if session == nil {
		return
	}
	obs := llm.InferenceObserverFromContext(ctx)
	if obs == nil {
		return
	}
	defs := session.SelectedToolDefs()
	digest := toolSurfaceDigest(defs)
	previous := session.SwapToolSurfaceDigest(digest)
	frozen := len(session.FrozenToolNames()) > 0
	// The first surface of a session has nothing to differ from.
	changed := previous != "" && previous != digest
	status := "info"
	if changed && frozen {
		status = "warn"
	}
	obs.RecordEvent("tool_surface_installed", status,
		"the turn's tool surface was selected",
		"Recorded the tool surface the pipeline installed for this turn, and whether its rendered bytes differ from the previous turn's. On a frozen persona turn they must not differ: a change there clears the llama.cpp KV cache and costs a full re-prefill, which is exactly what the freeze exists to prevent. On a ranked turn a change is expected, because the ranking follows the user's wording.",
		map[string]any{
			"stage":                      stage,
			"surface_digest":             digest,
			"previous_digest":            previous,
			"tools":                      len(defs),
			"frozen":                     frozen,
			"changed_from_previous_turn": changed,
		})
}
