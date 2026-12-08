// Code organization: test file split from post_success_retry_policy_test.go by responsibility (~500-line cap).
package retrypolicy

import (
	"strings"
	"testing"

	agenttools "kopos/internal/agent/tools"
	"kopos/internal/pipeline/guards"
)

func TestRecoveredOutcomeForTerminalInferenceError_ProjectsCronCreateProof(t *testing.T) {
	ctx := &guards.GuardContext{
		ToolResults: []guards.ToolResultEntry{{
			ToolName: "cron",
			Output:   `Created cron job "record-tick" (id=job-1, schedule=*/5 * * * *, task="record tick", delivery=none/, recipient=)`,
		}},
	}

	recovered, ok := RecoveredOutcomeForTerminalInferenceError(ctx)
	if !ok {
		t.Fatal("expected terminal inference recovery from cron create evidence")
	}
	for _, want := range []string{"record-tick", "*/5 * * * *", "record tick"} {
		if !strings.Contains(recovered, want) {
			t.Fatalf("recovered outcome %q missing %q", recovered, want)
		}
	}
}

func TestRecoveredOutcomeForTerminalInferenceError_ProjectsValueBearingWebEvidence(t *testing.T) {
	ctx := &guards.GuardContext{
		UserPrompt:             "Use any available browser or web tools to open https://example.com and tell me whether this runtime can browse the page.",
		Intents:                []string{"current_events"},
		RequiredActionEvidence: []string{string(agenttools.OperationWebRead)},
		ToolResults: []guards.ToolResultEntry{{
			ToolName: "http_fetch",
			Output: "Source URL: https://example.com\n" +
				"HTTP 200 200 OK\n" +
				"Content-Type: text/html\n" +
				"Content-Length: 528\n\n" +
				"<!doctype html><html lang=\"en\"><head><title>Example Domain</title></head><body><h1>Example Domain</h1></body></html>",
		}},
	}

	recovered, ok := RecoveredOutcomeForTerminalInferenceError(ctx)
	if !ok {
		t.Fatal("expected terminal inference recovery from value-bearing web evidence")
	}
	for _, want := range []string{"https://example.com", "Example Domain"} {
		if !strings.Contains(recovered, want) {
			t.Fatalf("recovered outcome %q missing %q", recovered, want)
		}
	}
	if strings.Contains(strings.ToLower(recovered), "model failed") {
		t.Fatalf("recovered outcome preserved generic model failure: %q", recovered)
	}
}

func TestRecoveredOutcomeForTerminalInferenceError_DoesNotProjectStatusOnlyWebEvidence(t *testing.T) {
	ctx := &guards.GuardContext{
		UserPrompt:             "What is the current weather in Springfield?",
		Intents:                []string{"current_events"},
		RequiredActionEvidence: []string{string(agenttools.OperationWebRead)},
		ToolResults: []guards.ToolResultEntry{{
			ToolName: "http_fetch",
			Output: "Source URL: https://www.m%C3%A9t%C3%A9o.fr/France/Springfield\n" +
				"HTTP 200 200 OK\n" +
				"Content-Type: text/html; charset=UTF-8\n" +
				"Content-Length: 0",
		}},
	}

	if recovered, ok := RecoveredOutcomeForTerminalInferenceError(ctx); ok {
		t.Fatalf("status-only web evidence should not recover terminal inference failure: %q", recovered)
	}
}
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
