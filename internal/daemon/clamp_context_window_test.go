package daemon

import (
	"testing"

	"roboticus/internal/llm"
)

// effectiveContextWindow derives the isBundled flag from the primary route spec, and
// THAT derivation is where the bundled ctx-size clamp was silently disabled. Once a
// model is pinned via the Models page, models.primary is "bundled-llama.cpp/<real-gguf
// -file>" (syncBundledChatPrimary), NOT the literal "bundled-local". The old
// Contains(primary,"bundled-local") check returned false for that, so heavy turns were
// sized to the tier and 400'd the sidecar. Keying on the provider (IsBundledChatRoute)
// recognizes the real route. These are the exact residual cases.
func TestEffectiveContextWindow_RecognizesBundledRouteByProvider(t *testing.T) {
	const ctxSize = 16384
	cases := []struct {
		name    string
		primary string
		want    int
	}{
		// The exact residual: a real pinned GGUF filename under the bundled provider.
		// Before the fix this fell through to 0 (clamp disabled) and the sidecar 400'd.
		{"real gguf-name primary clamps to sidecar ctx-size", llm.SidecarChatProviderName + "/qwen2.5-7b-instruct-q4_k_m.gguf", ctxSize},
		// The placeholder token must still be recognized (no regression).
		{"bundled-local placeholder still clamps", llm.SidecarChatRoutingSpec(), ctxSize},
		// A cloud route is not the bundled host and must not borrow its ctx-size.
		{"unlisted cloud route is not clamped", "some-cloud-provider/some-unlisted-model", 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := effectiveContextWindow(tc.primary, ctxSize); got != tc.want {
				t.Fatalf("effectiveContextWindow(%q,%d) = %d, want %d", tc.primary, ctxSize, got, tc.want)
			}
		})
	}
}

// clampContextWindow is the F14 fix: the bundled-local sidecar reports no static
// context window, so without a clamp the budgeter sizes a heavy turn to the L3
// tier (32000) and the request exceeds the sidecar's real --ctx-size (e.g. 16384),
// which the sidecar 400s on. WHY each case matters:
func TestClampContextWindow(t *testing.T) {
	cases := []struct {
		name           string
		staticWindow   int
		bundledCtxSize int
		isBundled      bool
		want           int
	}{
		// A real cloud model with a known window must keep it — the clamp never
		// shrinks a model whose capacity is actually known.
		{"static window wins for cloud", 128000, 16384, false, 128000},
		// The bug: bundled route, no static window. Must clamp to the sidecar's real
		// ctx-size so the budgeter cannot oversize past what the sidecar accepts.
		{"bundled route clamps to sidecar ctx-size", 0, 16384, true, 16384},
		// Second bug: a RECOGNIZED bundled model has a large theoretical window (e.g.
		// Qwen2.5-7B 32768) but the sidecar serves it at a smaller RAM-derived --ctx-size.
		// The real sidecar cap must win over the model's theoretical max (take the min),
		// else the budgeter sizes to 32768 and the sidecar 400s at 12288.
		{"bundled recognized model capped to smaller sidecar ctx-size", 32768, 12288, true, 12288},
		// If the model's own window is SMALLER than the sidecar ctx-size, keep the model's
		// (it cannot use more than it has); the min holds in both directions.
		{"bundled model window smaller than sidecar ctx-size wins", 8192, 16384, true, 8192},
		// Bundled detected but the ctx-size is unknown -> 0, so the budgeter falls
		// back to its tier rather than asserting a wrong window.
		{"bundled but unknown ctx-size", 0, 0, true, 0},
		// A non-bundled model with no static window (e.g. an unlisted route) must NOT
		// borrow the bundled sidecar's ctx-size — that window is the sidecar's alone.
		{"non-bundled does not borrow bundled ctx-size", 0, 16384, false, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := clampContextWindow(tc.staticWindow, tc.bundledCtxSize, tc.isBundled); got != tc.want {
				t.Fatalf("clampContextWindow(%d,%d,%v) = %d, want %d", tc.staticWindow, tc.bundledCtxSize, tc.isBundled, got, tc.want)
			}
		})
	}
}
