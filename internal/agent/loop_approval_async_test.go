// Code organization: test file split by responsibility (~500-line cap).
package agent

import (
	"context"
	"strings"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/llm"
)

// TestAsyncApprovalID_PerTurnUnique proves the ABORT AD-14 fix: identical (session, tool, args) in a
// DIFFERENT turn keys to a DIFFERENT approval id, so a later turn cannot reuse a prior approval and
// double-execute a gated action. Same inputs stay deterministic; different args still differ (cp-3a).
func TestAsyncApprovalID_PerTurnUnique(t *testing.T) {
	a := asyncApprovalID("s", "browser_type", `{"text":"x"}`, "turn-A")
	b := asyncApprovalID("s", "browser_type", `{"text":"x"}`, "turn-B")
	if a == b {
		t.Fatal("identical args in a DIFFERENT turn must key to a different approval id (cross-turn reuse = double-exec)")
	}
	if asyncApprovalID("s", "browser_type", `{"text":"x"}`, "turn-A") != a {
		t.Fatal("same inputs must be deterministic")
	}
	if asyncApprovalID("s", "browser_type", `{"text":"y"}`, "turn-A") == a {
		t.Fatal("different args must still key to a different id (cp-3a invariant)")
	}
}

// TestResolveAsyncApprovalID_ResumeUsesStoredID proves resume correctness: a resume-seeded call
// carries the original id in tc.ID, and the resolver uses it VERBATIM (ignoring the fresh resumed
// turn id) so it matches the operator's stored approval — otherwise the resumed turn would recompute
// a different id (turn_id changed) and re-suspend forever.
func TestResolveAsyncApprovalID_ResumeUsesStoredID(t *testing.T) {
	ctx := core.WithTurnID(context.Background(), "a-fresh-resumed-turn")
	orig := "s:deadbeefcafebabe"
	seeded := llm.ToolCall{ID: ResumeToolCallIDPrefix + orig}
	if got := resolveAsyncApprovalID(ctx, seeded, "s", "browser_type", `{"text":"x"}`); got != orig {
		t.Fatalf("resume must reuse the stored id %q verbatim, got %q", orig, got)
	}
	// A fresh call (no resume prefix) derives a per-turn id that is NOT the stored one.
	fresh := llm.ToolCall{ID: "text_browser_type"}
	got := resolveAsyncApprovalID(ctx, fresh, "s", "browser_type", `{"text":"x"}`)
	if got == orig || !strings.HasPrefix(got, "s:") {
		t.Fatalf("fresh call must derive a per-turn id (not the stored id), got %q", got)
	}
}
