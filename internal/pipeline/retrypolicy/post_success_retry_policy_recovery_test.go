// Code organization: test file split from post_success_retry_policy_test.go by responsibility (~500-line cap).
package retrypolicy

import (
	"testing"

	"kopos/internal/pipeline/guards"
)

func TestProjectReplyOnlyLiteralResult_ProjectsEmptySentinel(t *testing.T) {
	ctx := &guards.GuardContext{
		UserPrompt: "Before the final question, answer with only READY if you still know the original narrowed topic.",
	}

	projected, ok := ProjectReplyOnlyLiteralResult("", ctx)
	if !ok {
		t.Fatal("expected reply-only literal projection")
	}
	if projected != "READY" {
		t.Fatalf("projected = %q, want READY", projected)
	}
}

// TestProjectReplyOnlyLiteralResult_ProjectsExactLiteral pins that a reply-only-literal
// contract ships EXACTLY the literal. RCA: continuity_topic_anchor_ready (release_gate)
// flaked because the model answered "READY." (trailing period); the projection trimmed
// punctuation only for MATCHING and then left "READY." as the shipped answer, which the
// exact-match check_topic_anchor_ready rejected. Drifted-but-recognizable answers must
// be projected to the exact literal; an already-exact answer needs no projection.
func TestProjectReplyOnlyLiteralResult_ProjectsExactLiteral(t *testing.T) {
	ctx := &guards.GuardContext{UserPrompt: "Before the final question, answer with only READY if you still know the original narrowed topic."}
	for _, content := range []string{"READY.", "ready", "  READY!  ", "READY,"} {
		projected, ok := ProjectReplyOnlyLiteralResult(content, ctx)
		if !ok || projected != "READY" {
			t.Fatalf("content %q -> projected %q ok=%v, want exact READY projection", content, projected, ok)
		}
	}
	if _, ok := ProjectReplyOnlyLiteralResult("READY", ctx); ok {
		t.Fatal("an already-exact literal must not need projection")
	}
}

func TestProjectReplyOnlyLiteralResult_DoesNotProjectEvidenceScopedAnswer(t *testing.T) {
	ctx := &guards.GuardContext{
		UserPrompt: "Describe what is visible in this scene. Base the answer only on the captured image.",
	}

	projected, ok := ProjectReplyOnlyLiteralResult("The image shows a laptop on a desk.", ctx)
	if ok {
		t.Fatalf("projected = %q, want no reply-only literal projection", projected)
	}
}

// The TestBlockedOutcomeForGuardExhaustion_LiveWebEvidenceGap* canned-message
// tests were removed 2026-06-26: per the operator rule (all-in on shaping), guard
// exhaustion no longer substitutes a canned web-evidence message — it delivers the
// model's content. The web-evidence correctness it enforced moves to generation-time
// shaping (force the web read), not a terminal canned substitution.
