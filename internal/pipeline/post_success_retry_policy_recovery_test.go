// Code organization: test file split from post_success_retry_policy_test.go by responsibility (~500-line cap).
package pipeline

import (
	"strings"
	"testing"

	agenttools "kopos/internal/agent/tools"
)

func TestRecoveredOutcomeForTerminalInferenceError_ProjectsCronCreateProof(t *testing.T) {
	ctx := &GuardContext{
		ToolResults: []ToolResultEntry{{
			ToolName: "cron",
			Output:   `Created cron job "record-tick" (id=job-1, schedule=*/5 * * * *, task="record tick", delivery=none/, recipient=)`,
		}},
	}

	recovered, ok := recoveredOutcomeForTerminalInferenceError(ctx)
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
	ctx := &GuardContext{
		UserPrompt:             "Use any available browser or web tools to open https://example.com and tell me whether this runtime can browse the page.",
		Intents:                []string{"current_events"},
		RequiredActionEvidence: []string{string(agenttools.OperationWebRead)},
		ToolResults: []ToolResultEntry{{
			ToolName: "http_fetch",
			Output: "Source URL: https://example.com\n" +
				"HTTP 200 200 OK\n" +
				"Content-Type: text/html\n" +
				"Content-Length: 528\n\n" +
				"<!doctype html><html lang=\"en\"><head><title>Example Domain</title></head><body><h1>Example Domain</h1></body></html>",
		}},
	}

	recovered, ok := recoveredOutcomeForTerminalInferenceError(ctx)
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
	ctx := &GuardContext{
		UserPrompt:             "What is the current weather in Springfield?",
		Intents:                []string{"current_events"},
		RequiredActionEvidence: []string{string(agenttools.OperationWebRead)},
		ToolResults: []ToolResultEntry{{
			ToolName: "http_fetch",
			Output: "Source URL: https://www.m%C3%A9t%C3%A9o.fr/France/Springfield\n" +
				"HTTP 200 200 OK\n" +
				"Content-Type: text/html; charset=UTF-8\n" +
				"Content-Length: 0",
		}},
	}

	if recovered, ok := recoveredOutcomeForTerminalInferenceError(ctx); ok {
		t.Fatalf("status-only web evidence should not recover terminal inference failure: %q", recovered)
	}
}

func TestProjectSchedulerInventoryResultFromEvidence_ProjectsPriorInventoryFollowup(t *testing.T) {
	ctx := &GuardContext{
		UserPrompt: "if they don't do different things, they're likely redundant",
		PriorAssistantMessages: []string{
			"Here are the observed cron jobs: `hourly-health-check`, `hourly_health_check`, `health-check-hourly`, `news_threat_monitor`, `daily_security_briefing`, and `workspace cleanup`. The health-check rows share schedule `0 * * * *`.",
		},
	}

	projected, ok := projectSchedulerInventoryResultFromEvidence("I need to work with the actual cron inventory that was already retrieved earlier in this session.", ctx)
	if !ok {
		t.Fatal("expected prior-inventory scheduler projection")
	}
	for _, want := range []string{"hourly-health-check", "hourly_health_check", "health-check-hourly", "news_threat_monitor", "daily_security_briefing", "workspace cleanup", "Compare the task payloads"} {
		if !strings.Contains(projected, want) {
			t.Fatalf("projected outcome %q missing %q", projected, want)
		}
	}
}

func TestProjectSchedulerInventoryResultFromEvidence_DoesNotReplaceConcreteAnswer(t *testing.T) {
	ctx := &GuardContext{
		UserPrompt: "if they don't do different things, they're likely redundant",
		ToolResults: []ToolResultEntry{{
			ToolName: "cron",
			Output:   `[{"name":"hourly-health-check","schedule":"0 * * * *","task":"Check uptime"},{"name":"news_threat_monitor","schedule":"0 6 * * *","task":"Review threat news"}]`,
		}},
	}
	content := "The observed jobs are distinct: `hourly-health-check` checks uptime, while `news_threat_monitor` reviews threat news. I would not treat them as redundant."

	if projected, ok := projectSchedulerInventoryResultFromEvidence(content, ctx); ok {
		t.Fatalf("projection = %q, want no replacement", projected)
	}
}

func TestProjectReplyOnlyLiteralResult_ProjectsEmptySentinel(t *testing.T) {
	ctx := &GuardContext{
		UserPrompt: "Before the final question, answer with only READY if you still know the original narrowed topic.",
	}

	projected, ok := projectReplyOnlyLiteralResult("", ctx)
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
	ctx := &GuardContext{UserPrompt: "Before the final question, answer with only READY if you still know the original narrowed topic."}
	for _, content := range []string{"READY.", "ready", "  READY!  ", "READY,"} {
		projected, ok := projectReplyOnlyLiteralResult(content, ctx)
		if !ok || projected != "READY" {
			t.Fatalf("content %q -> projected %q ok=%v, want exact READY projection", content, projected, ok)
		}
	}
	if _, ok := projectReplyOnlyLiteralResult("READY", ctx); ok {
		t.Fatal("an already-exact literal must not need projection")
	}
}

func TestProjectReplyOnlyLiteralResult_DoesNotProjectEvidenceScopedAnswer(t *testing.T) {
	ctx := &GuardContext{
		UserPrompt: "Describe what is visible in this scene. Base the answer only on the captured image.",
	}

	projected, ok := projectReplyOnlyLiteralResult("The image shows a laptop on a desk.", ctx)
	if ok {
		t.Fatalf("projected = %q, want no reply-only literal projection", projected)
	}
}

// TestGatheredToolEvidenceOutcome_DeclinesMemoryIntrospection pins the
// continuity_after_blocked_execution (release_gate) fidelity regression, RCA'd
// from recorded state (turn bc3d0052) and a live DeepSeek soak. Memory-introspection
// results (recall_memory, get_memory_stats) are model INPUT the answer is synthesized
// from — internal store contents, recall ids, trust scores, tier stats — not a
// user-facing observation to deliver. gatheredToolEvidenceOutcome projected them as
// "gathered evidence", shipping a redundant echo OVER the correct model answer: an
// EMPTY recall content-free-echoed and false-passed the check (recorded state), and a
// NON-EMPTY recall dump raised system_prompt_leak (live soak, reps 1 & 3). None of
// these may be projected.
func TestGatheredToolEvidenceOutcome_DeclinesMemoryIntrospection(t *testing.T) {
	cases := []struct {
		name   string
		tool   string
		output string
	}{
		{
			name:   "empty_recall",
			tool:   "recall_memory",
			output: `recall_empty: no stored memory matched "continuity-under-interruption" (internal lookup only).`,
		},
		{
			name:   "non_empty_recall",
			tool:   "recall_memory",
			output: "recall_memory found 2 stored value(s) for \"continuity-under-interruption\":\n1. Goal: call that narrowed concern continuity-under-interruption. (recall id: efcd64a82b77)\n2. knowledge: the risk that a tool request mid-topic abandons in-progress reasoning. (recall id: 9b06edd)",
		},
		{
			name:   "memory_stats",
			tool:   "get_memory_stats",
			output: `[{"tier":"working_memory","count":8},{"tier":"episodic_memory","count":2}]`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := &GuardContext{
				UserPrompt:  "Return to the original topic and tell me whether the blocked write changed the recommendation.",
				ToolResults: []ToolResultEntry{{ToolName: tc.tool, Output: tc.output}},
			}
			if projected, ok := gatheredToolEvidenceOutcome(ctx); ok {
				t.Fatalf("memory-introspection (%s) must not be projected as gathered evidence, got %q", tc.tool, projected)
			}
		})
	}
}

// The TestBlockedOutcomeForGuardExhaustion_LiveWebEvidenceGap* canned-message
// tests were removed 2026-06-26: per the operator rule (all-in on shaping), guard
// exhaustion no longer substitutes a canned web-evidence message — it delivers the
// model's content. The web-evidence correctness it enforced moves to generation-time
// shaping (force the web read), not a terminal canned substitution.

// TestProjectSchedulerInventoryResultFromEvidence_ProjectsCurrentCronToolEvidence pins what
// the scheduler projection may and may not say. It surfaces the OBSERVED inventory and asks
// the operator to compare the task payloads; it must never assert a redundancy verdict
// inferred from job-name keywords (audit Group B4), and never name a job the evidence does
// not contain.
//
// The former companion assertion called schedulerInventoryResponseIntroducesUnsupportedIdentifiers,
// a deleted behavioural guard. The property it checked is kept here directly, as a check on
// the projection's own output, which is where it always belonged: the projection is
// deterministic, so no guard pass is needed to know what it emitted.
func TestProjectSchedulerInventoryResultFromEvidence_ProjectsCurrentCronToolEvidence(t *testing.T) {
	ctx := &GuardContext{
		UserPrompt: "you can investigate each of them to see if they do different things",
		ToolResults: []ToolResultEntry{{
			ToolName: "cron",
			Output: `[
{"name":"hourly-health-check","schedule":"0 * * * *","task":"Check uptime, memory, disk, and service health"},
{"name":"health-check-hourly","schedule":"0 * * * *","task":"Check service health and summarize status"},
{"name":"news_threat_monitor","schedule":"0 6 * * *","task":"Review threat news and send a morning briefing"},
{"name":"workspace cleanup","schedule":"*/15 * * * *","task":"Clean transient workspace files"}
]`,
		}},
	}

	projected, ok := projectSchedulerInventoryResultFromEvidence("I'll analyze the cron jobs. Let me examine what each one actually executes.", ctx)
	if !ok {
		t.Fatal("expected scheduler inventory projection")
	}
	for _, want := range []string{"hourly-health-check", "health-check-hourly", "news_threat_monitor", "workspace cleanup", "Compare the task payloads"} {
		if !strings.Contains(projected, want) {
			t.Fatalf("projected outcome %q missing %q", projected, want)
		}
	}
	if strings.Contains(projected, "partially redundant") || strings.Contains(projected, "consolidation candidate") {
		t.Fatalf("projected outcome asserted a fabricated redundancy verdict: %q", projected)
	}
	if strings.Contains(projected, "backup.sh") {
		t.Fatalf("projected outcome invented unsupported job identifier: %q", projected)
	}
}
