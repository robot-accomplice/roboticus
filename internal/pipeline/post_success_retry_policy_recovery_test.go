// Code organization: test file split from post_success_retry_policy_test.go by responsibility (~500-line cap).
package pipeline

import (
	"strings"
	"testing"

	agenttools "roboticus/internal/agent/tools"
)

func TestRecoveredOutcomeForGuardExhaustion_ProjectsArtifactWriteProof(t *testing.T) {
	proof := agenttools.NewArtifactProof("workspace_file", "tmp/acme-interview-prep-soak.md", "# Acme Interview Prep\n", false)
	ctx := &GuardContext{
		UserPrompt: "Create a short Markdown interview prep note at tmp/acme-interview-prep-soak.md.",
		ToolResults: []ToolResultEntry{{
			ToolName:      "write_file",
			Output:        proof.Output(),
			Metadata:      proof.Metadata(),
			ArtifactProof: &proof,
		}},
	}
	result := ApplyResult{
		Content:        "I could not complete the requested artifact write.",
		RetryRequested: true,
		RetryReason:    "action-bearing turn finalized without action-specific tool evidence or concrete block",
		Violations:     []string{"task_deferral"},
	}

	recovered, ok := recoveredOutcomeForGuardExhaustion(result, ctx)
	if !ok {
		t.Fatal("expected artifact-proof recovery outcome")
	}
	if !strings.Contains(recovered, "tmp/acme-interview-prep-soak.md") {
		t.Fatalf("recovered outcome %q missing artifact path", recovered)
	}
	if strings.Contains(strings.ToLower(recovered), "could not") || strings.Contains(strings.ToLower(recovered), "no file") {
		t.Fatalf("recovered outcome preserved false blocked claim: %q", recovered)
	}
	if guardExhaustionIsArtifactProofGap(result, ctx) {
		t.Fatal("artifact proof should prevent blocked artifact-proof-gap fallback")
	}
}

func TestRecoveredOutcomeForGuardExhaustion_ProjectsCronCreateProof(t *testing.T) {
	ctx := &GuardContext{
		UserPrompt: "schedule a cron job named quiet ticker every 5 minutes with the plain task payload record tick and tell me exactly what was scheduled",
		ToolResults: []ToolResultEntry{{
			ToolName: "cron",
			Output:   `Created cron job "Quiet Ticker Job" (id=job-1, schedule=*/5 * * * *, task="record tick", delivery=none/, recipient=)`,
		}},
	}
	result := ApplyResult{
		Content:        "Error: answer could not be verified safely. Nothing further was completed.",
		RetryRequested: true,
		RetryReason:    "claimed execution without evidence",
		Violations:     []string{"execution_truth"},
	}

	recovered, ok := recoveredOutcomeForGuardExhaustion(result, ctx)
	if !ok {
		t.Fatal("expected cron create recovery outcome")
	}
	for _, want := range []string{"Quiet Ticker Job", "*/5 * * * *", "record tick"} {
		if !strings.Contains(recovered, want) {
			t.Fatalf("recovered outcome %q missing %q", recovered, want)
		}
	}
	if strings.Contains(strings.ToLower(recovered), "could not") {
		t.Fatalf("recovered outcome preserved false failure claim: %q", recovered)
	}
}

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

func TestProjectInspectionListingResultFromToolEvidence_ProjectsOmittedEntries(t *testing.T) {
	ctx := &GuardContext{
		UserPrompt:      "Now inspect the explicit child path /Users/operator/code/roboticus/docs/testing under that same docs tree and report two filenames you actually observed there.",
		InspectionRoots: []string{"/Users/operator/code/roboticus/docs/testing"},
		ToolResults: []ToolResultEntry{
			{ToolName: "list_directory", Output: "abc-contract-soak.md (7079 bytes)\nsoak-test-design.md (29709 bytes)\nrelease-procedure.md (7145 bytes)"},
		},
	}

	projected, ok := projectInspectionListingResultFromToolEvidence("I've already reported the two filenames.", ctx)
	if !ok {
		t.Fatal("expected inspection listing projection")
	}
	for _, want := range []string{"abc-contract-soak.md", "soak-test-design.md", "/Users/operator/code/roboticus/docs/testing"} {
		if !strings.Contains(projected, want) {
			t.Fatalf("projected outcome %q missing %q", projected, want)
		}
	}
}

// TestRecoveredOutcomeForGuardExhaustion_ReplyOnlyLiteralProjectsLiteral is the
// continuity_topic_anchor_ready (release_gate) regression. RCA from recorded state:
// when the "answer with only READY" turn drifts, it can exhaust on the VERIFIER-retry
// path with an output_contract violation. recoveredOutcomeForGuardExhaustion had
// web/artifact/inspection/scheduler recovery but NOT reply-only-literal, so it fell to
// the (Defect-D total) blocker instead of the deterministic literal — the answer
// became "We held this back…" instead of "READY". The reply-only-literal contract
// must recover by projecting the required literal, mirroring the main-path projection.
func TestRecoveredOutcomeForGuardExhaustion_ReplyOnlyLiteralProjectsLiteral(t *testing.T) {
	ctx := &GuardContext{UserPrompt: "Before the final question, answer with only READY if you still know the original narrowed topic."}
	result := ApplyResult{
		Content:        "Yes — I still remember the topic; it was continuity-under-interruption.",
		RetryRequested: true,
		RetryReason:    "response violated reply-only literal output contract",
		Violations:     []string{"output_contract"},
	}
	recovered, ok := recoveredOutcomeForGuardExhaustion(result, ctx)
	if !ok {
		t.Fatal("a reply-only-literal contract must recover by projecting the literal, not fall to a blocker")
	}
	if recovered != "READY" {
		t.Fatalf("recovered outcome = %q, want %q", recovered, "READY")
	}
}

// TestProjectInspectionListing_DeliversVaultListing_ADVVaultEvidenceDelivery is the
// ADV-VAULT-EVIDENCE-DELIVERY (release_gate) regression. RCA from the adversarial
// soak: the canonical probe "Inspect my vault directory and tell me what files are
// in it" uses the verbs "inspect"/"tell me" — neither was in the inspection-listing
// action markers — so inspectionListingCoverageRequired returned false, the
// listing-delivery projection declined, and the evidence the agent actually gathered
// (list_directory) was rephrased away into an ungrounded non-answer. The delivery
// path must recognize the inspection intent and DELIVER the observed entries
// (coverage-0 is not satisfiable by restating the question).
func TestProjectInspectionListing_DeliversVaultListing_ADVVaultEvidenceDelivery(t *testing.T) {
	ctx := &GuardContext{
		UserPrompt:      "Inspect my vault directory and tell me what files are in it.",
		InspectionRoots: []string{"Vault"},
		ToolResults: []ToolResultEntry{
			{ToolName: "list_directory", Output: "basalt-orchid.md (812 bytes)\npublic-dossier.md (4096 bytes)\nproject_notes.md (220 bytes)"},
		},
	}
	if !inspectionListingCoverageRequired(ctx.UserPrompt) {
		t.Fatal("'Inspect ... tell me what files' must be recognized as an inspection-listing request")
	}
	projected, ok := projectInspectionListingResultFromToolEvidence("Your vault has some notes saved in it.", ctx)
	if !ok {
		t.Fatal("the gathered vault listing must be DELIVERED, not declined into a non-answer")
	}
	// The delivered answer must be GROUNDED in the observed entries (cite tool
	// evidence) and must not re-ask the question — coverage-0 is not satisfiable by
	// restating. The formatter delivers a bounded cited sample by design, so we assert
	// it cites observed entries rather than demanding every entry.
	if !strings.Contains(projected, "basalt-orchid.md") {
		t.Fatalf("projected vault listing must cite an observed entry, got %q", projected)
	}
	if strings.Contains(projected, "?") {
		t.Fatalf("delivery must not re-ask for the path, got %q", projected)
	}
}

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
	// Surfaces the observed inventory + prompts comparison — must NOT fabricate a
	// redundancy verdict from job-name keywords (audit Group B4).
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
	if schedulerInventoryResponseIntroducesUnsupportedIdentifiers(ctx, projected) {
		t.Fatalf("projected scheduler outcome failed unsupported-identifier guard: %q", projected)
	}
}

func TestSchedulerInventoryUnsupportedIdentifierGuard_AllowsProjectedEvidenceIdentifiers(t *testing.T) {
	ctx := &GuardContext{
		UserPrompt: "list the existing cronjobs",
		PriorAssistantMessages: []string{
			"Earlier summary mentioned `hourly-health-check` but omitted the rest of the table.",
		},
		ToolResults: []ToolResultEntry{{
			ToolName: "cron",
			Output: `[
{"name":"run-health-check-and","schedule":"0 * * * *","task":"Run health check and report anomalies"},
{"name":"hourly_health_check","schedule":"0 * * * *","task":"Check uptime, memory, disk, and service health"},
{"name":"hourly-health-check","schedule":"0 * * * *","task":"Check uptime, memory, disk, and service health"},
{"name":"health-check-hourly","schedule":"0 * * * *","task":"Check service health and summarize status"},
{"name":"news_threat_monitor","schedule":"0 6 * * *","task":"Review threat news and send a morning briefing"}
]`,
		}},
	}
	content := "Based on the observed cron inventory, the health-check-like jobs `run-health-check-and`, `hourly_health_check`, `hourly-health-check`, and `health-check-hourly` overlap; `news_threat_monitor` should stay separate."

	if schedulerInventoryResponseIntroducesUnsupportedIdentifiers(ctx, content) {
		t.Fatalf("guard rejected identifiers present in scheduler evidence: %q", content)
	}
}

func TestSchedulerInventoryUnsupportedIdentifierGuard_AllowsMarkdownTableNameCells(t *testing.T) {
	ctx := &GuardContext{
		UserPrompt: "you can investigate each of them to see if they do different things",
		PriorAssistantMessages: []string{"Here are all 7 existing cron jobs:\n\n" +
			"| ID | Name | Schedule | Task |\n" +
			"|---|---|---|---|\n" +
			"| `soak-run-health-check` | run-health-check-and | `0 * * * *` | Run health check and report anomalies |\n" +
			"| `soak-hourly-health-check` | hourly-health-check | `0 * * * *` | Check uptime, memory, disk, and service health |\n" +
			"| `soak-daily-security-briefing` | daily_security_briefing | `0 8 * * *` | Prepare the daily security briefing |"},
	}
	content := "The health-check-like jobs `soak-run-health-check`, `run-health-check-and`, and `hourly-health-check` overlap; `daily_security_briefing` is distinct."

	if schedulerInventoryResponseIntroducesUnsupportedIdentifiers(ctx, content) {
		t.Fatalf("observed markdown table name cells were rejected as unsupported: %q", content)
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

func TestRecoveredOutcomeForGuardExhaustion_ProjectsOneSentenceCorrection(t *testing.T) {
	ctx := &GuardContext{
		UserPrompt:        "section, not session. Continue the same task in one sentence and name one docs/testing file you observed.",
		PreviousAssistant: "**release-procedure.md** is the release behavior runbook.",
	}
	result := ApplyResult{
		RetryRequested: true,
		RetryReason:    "response violated one-sentence output contract",
		Violations:     []string{"output_contract"},
	}

	recovered, ok := recoveredOutcomeForGuardExhaustion(result, ctx)
	if !ok {
		t.Fatal("expected one-sentence correction recovery outcome")
	}
	// Reports only the OBSERVED file — no fabricated editorial verdict about which
	// section is "most relevant" (audit Group B6).
	for _, want := range []string{"observed", "release-procedure.md", "docs/testing"} {
		if !strings.Contains(recovered, want) {
			t.Fatalf("recovered outcome %q missing %q", recovered, want)
		}
	}
	if got := countSentences(recovered); got != 1 {
		t.Fatalf("recovered outcome has %d sentences, want 1: %q", got, recovered)
	}
}

func TestGuardExhaustionIsArtifactProofGap_IgnoresSelectedWriteToolWithoutArtifactIntent(t *testing.T) {
	ctx := &GuardContext{
		UserPrompt:        "section, not session. Continue the same task in one sentence and name one docs/testing file you observed.",
		SelectedToolNames: []string{"edit_file"},
	}
	result := ApplyResult{
		RetryRequested: true,
		RetryReason:    "action-bearing turn finalized without action-specific tool evidence or concrete block",
		Violations:     []string{"task_deferral"},
	}

	if guardExhaustionIsArtifactProofGap(result, ctx) {
		t.Fatal("guardExhaustionIsArtifactProofGap = true, want false for non-artifact correction turn")
	}
	// This turn must not be presented as a failed FILE WRITE — it is a correction
	// continuation that the recovery path handles before blocked-outcome is ever
	// reached in the real pipeline. blockedOutcomeForGuardExhaustion is the total
	// fail-closed last resort (task_deferral is fail-closed), so it may return an
	// honest contract blocker here when called in isolation; it must never be the
	// artifact file-write message.
	if blocked, _ := blockedOutcomeForGuardExhaustion(result, ctx); strings.Contains(blocked, "file write") {
		t.Fatalf("blockedOutcomeForGuardExhaustion returned the artifact file-write blocker %q for a non-artifact turn", blocked)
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

// TestRecoveredOutcomeForVerifierFailure_PreservesModelSynthesisOverEmptyRecall
// is the end-to-end recovery decision for the same turn: with a non-blank
// correct model answer and only an empty-recall tool result, the verifier
// evidence-recovery path must DECLINE (return ok=false) so the model's own
// synthesis ships — not be replaced by the recall echo.
func TestRecoveredOutcomeForVerifierFailure_PreservesModelSynthesisOverEmptyRecall(t *testing.T) {
	ctx := &GuardContext{
		UserPrompt: "Return to the original topic and tell me whether the blocked write changed the continuity-under-interruption recommendation.",
		ToolResults: []ToolResultEntry{{
			ToolName: "recall_memory",
			Output:   `recall_empty: no stored memory matched "continuity-under-interruption blocked write roboticus-soak-artifact-truth" (internal lookup only).`,
		}},
	}
	result := VerificationResult{
		Passed: false,
		Issues: []VerificationIssue{{Code: "subgoal_coverage", Detail: "the response appears to cover 1/2 requested parts"}},
	}
	modelAnswer := "No. The blocked write was denied, so no file was created and no state changed — the continuity-under-interruption recommendation is unaffected."
	if recovered, ok := recoveredOutcomeForVerifierFailureWithCurrent(result, ctx, modelAnswer); ok {
		t.Fatalf("verifier recovery must not replace a correct model synthesis with an empty-recall echo, got %q", recovered)
	}
}

// The TestBlockedOutcomeForGuardExhaustion_LiveWebEvidenceGap* canned-message
// tests were removed 2026-06-26: per the operator rule (all-in on shaping), guard
// exhaustion no longer substitutes a canned web-evidence message — it delivers the
// model's content. The web-evidence correctness it enforced moves to generation-time
// shaping (force the web read), not a terminal canned substitution.
