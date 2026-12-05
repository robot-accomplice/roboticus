package llm

import "testing"

// ClampContextWindow is the window-selection rule. It no longer decides FOR ITSELF whether the
// route is served locally: that answer now comes from the route's endpoint
// (llm.Service.RouteServedByLocalChatHost), because every attempt to decide it from the route's
// NAME has failed in production. The deleted test here asserted the name derivation and would now
// assert nothing.
//
// WHY each case matters:
func TestClampContextWindowWithoutAServedWindow(t *testing.T) {
	cases := []struct {
		name           string
		staticWindow   int
		bundledCtxSize int
		servedLocally  bool
		want           int
		wantSource     string
	}{
		// A real cloud model with a known window must keep it — the clamp never
		// shrinks a model whose capacity is actually known.
		{"static window wins for cloud", 128000, 16384, false, 128000, WindowSourceTable},
		// The bug: local chat host, no static window. Must take the sidecar's real
		// ctx-size so the budgeter cannot oversize past what the server accepts.
		{"local chat host takes sidecar ctx-size", 0, 16384, true, 16384, WindowSourceSidecar},
		// The production defect (KOP-408): a RECOGNIZED model name carries a large
		// theoretical window (qwen 32768) while the sidecar serves it at 16384. The real
		// server cap must win, and the source must say "sidecar" so the next reader can
		// see the number was measured.
		{"recognized model capped to smaller sidecar ctx-size", 32768, 16384, true, 16384, WindowSourceSidecar},
		// The other half of the same defect: the table said 8192 for gemma on a 16384
		// server, throwing away half the window. The sidecar now wins here too.
		{"table window smaller than sidecar is overridden", 8192, 16384, true, 16384, WindowSourceSidecar},
		// No min in either direction: the server's window is the server's window, and a
		// table entry below it is the same guess that caused the defect above.
		{"table entry below sidecar ctx-size is still overridden", 8192, 12288, true, 12288, WindowSourceSidecar},
		// Local route but the ctx-size is unknown -> fall through. With no static
		// window either, report 0 and "unknown" rather than asserting a wrong window.
		{"local but unknown ctx-size and no table entry", 0, 0, true, 0, WindowSourceUnknown},
		// A remote route with no static window must NOT borrow the local sidecar's
		// ctx-size — that window belongs to the sidecar alone.
		{"remote route does not borrow sidecar ctx-size", 0, 16384, false, 0, WindowSourceUnknown},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, source := ClampContextWindow(tc.staticWindow, tc.bundledCtxSize, tc.servedLocally, 0)
			if got != tc.want || source != tc.wantSource {
				t.Fatalf("ClampContextWindow(%d,%d,%v,0) = (%d,%q), want (%d,%q)",
					tc.staticWindow, tc.bundledCtxSize, tc.servedLocally, got, source, tc.want, tc.wantSource)
			}
		})
	}
}
