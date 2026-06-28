package daemon

import "testing"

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
