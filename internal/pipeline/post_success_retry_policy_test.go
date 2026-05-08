package pipeline

import (
	"strings"
	"testing"
)

func TestDecideGuardRetryAfterProgress_SuppressesNarrativeOnlyGuard(t *testing.T) {
	ctx := &GuardContext{
		ToolResults: []ToolResultEntry{{ToolName: "obsidian_write", Output: "wrote 32 bytes"}},
	}
	result := ApplyResult{
		Content:        "Created the note.",
		RetryRequested: true,
		RetryReason:    "response repeats previous assistant message",
		Violations:     []string{"non_repetition_v2"},
	}

	disposition := decideGuardRetryAfterProgress(result, ctx)
	if disposition.Allow {
		t.Fatal("Allow = true, want false")
	}
	if disposition.Reason == "" {
		t.Fatal("Reason should explain the suppression")
	}
}

func TestDecideGuardRetryAfterProgress_AllowsExecutionCriticalGuard(t *testing.T) {
	ctx := &GuardContext{
		ToolResults: []ToolResultEntry{{ToolName: "obsidian_write", Output: "wrote 32 bytes"}},
	}
	result := ApplyResult{
		Content:        "Created the note.",
		RetryRequested: true,
		RetryReason:    "claimed execution without evidence",
		Violations:     []string{"execution_truth"},
	}

	disposition := decideGuardRetryAfterProgress(result, ctx)
	if !disposition.Allow {
		t.Fatal("Allow = false, want true")
	}
}

func TestDecideGuardRetryAfterProgress_AllowsInternalProtocolGuard(t *testing.T) {
	ctx := &GuardContext{
		ToolResults: []ToolResultEntry{{ToolName: "write_file", Output: "wrote 32 bytes"}},
	}
	result := ApplyResult{
		Content:        "Done at `<workspace>/tmp/out.md`.",
		RetryRequested: true,
		RetryReason:    "raw XML/HTML-like markup leaked outside a fenced code block",
		Violations:     []string{"internal_protocol"},
	}

	disposition := decideGuardRetryAfterProgress(result, ctx)
	if !disposition.Allow {
		t.Fatal("Allow = false, want true for internal protocol hygiene")
	}
	if !guardExhaustionMustFailClosed(result.Violations) {
		t.Fatal("internal_protocol exhaustion must fail closed")
	}
}

func TestRecoveredOutcomeForGuardExhaustion_ProjectsInspectionListing(t *testing.T) {
	ctx := &GuardContext{
		UserPrompt:      "Now inspect the explicit child path /Users/jmachen/code/roboticus/docs/testing under that same docs tree and report two filenames you actually observed there.",
		InspectionRoots: []string{"/Users/jmachen/code/roboticus/docs/testing"},
		ToolResults: []ToolResultEntry{
			{ToolName: "list_directory", Output: "soak-test-design.md\nsoak-suite-audit.md\nrelease-procedure.md"},
		},
	}
	result := ApplyResult{
		RetryRequested: true,
		RetryReason:    "omitted concrete inspection results from final answer",
		Violations:     []string{"execution_truth"},
	}

	recovered, ok := recoveredOutcomeForGuardExhaustion(result, ctx)
	if !ok {
		t.Fatal("expected grounded inspection recovery outcome")
	}
	for _, want := range []string{
		"soak-test-design.md",
		"soak-suite-audit.md",
		"/Users/jmachen/code/roboticus/docs/testing",
	} {
		if !strings.Contains(recovered, want) {
			t.Fatalf("recovered outcome %q missing %q", recovered, want)
		}
	}
}

func TestProjectInspectionListingResultFromToolEvidence_ProjectsOmittedEntries(t *testing.T) {
	ctx := &GuardContext{
		UserPrompt:      "Now inspect the explicit child path /Users/jmachen/code/roboticus/docs/testing under that same docs tree and report two filenames you actually observed there.",
		InspectionRoots: []string{"/Users/jmachen/code/roboticus/docs/testing"},
		ToolResults: []ToolResultEntry{
			{ToolName: "list_directory", Output: "abc-contract-soak.md (7079 bytes)\nsoak-test-design.md (29709 bytes)\nrelease-procedure.md (7145 bytes)"},
		},
	}

	projected, ok := projectInspectionListingResultFromToolEvidence("I've already reported the two filenames.", ctx)
	if !ok {
		t.Fatal("expected inspection listing projection")
	}
	for _, want := range []string{"abc-contract-soak.md", "soak-test-design.md", "/Users/jmachen/code/roboticus/docs/testing"} {
		if !strings.Contains(projected, want) {
			t.Fatalf("projected outcome %q missing %q", projected, want)
		}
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
	for _, want := range []string{"hourly-health-check", "health-check-hourly", "news_threat_monitor", "workspace cleanup", "partially redundant"} {
		if !strings.Contains(projected, want) {
			t.Fatalf("projected outcome %q missing %q", projected, want)
		}
	}
	if strings.Contains(projected, "backup.sh") {
		t.Fatalf("projected outcome invented unsupported job identifier: %q", projected)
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
	for _, want := range []string{"hourly-health-check", "hourly_health_check", "health-check-hourly", "news_threat_monitor", "daily_security_briefing", "workspace cleanup", "consolidation"} {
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
	for _, want := range []string{"section", "release-procedure.md", "docs/testing"} {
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
	if blocked, ok := blockedOutcomeForGuardExhaustion(result, ctx); ok {
		t.Fatalf("blockedOutcomeForGuardExhaustion returned %q, want no artifact blocked outcome", blocked)
	}
}

func TestGuardExhaustionIsArtifactProofGap_AllowsDestinationScopedArtifactIntent(t *testing.T) {
	ctx := &GuardContext{
		UserPrompt:        "Write the requested note.",
		DestinationRoot:   "/tmp/roboticus-soak",
		SelectedToolNames: []string{"edit_file"},
	}
	result := ApplyResult{
		RetryRequested: true,
		RetryReason:    "action-bearing turn finalized without action-specific tool evidence or concrete block",
		Violations:     []string{"task_deferral"},
	}

	if !guardExhaustionIsArtifactProofGap(result, ctx) {
		t.Fatal("guardExhaustionIsArtifactProofGap = false, want true for destination-scoped artifact turn")
	}
	blocked, ok := blockedOutcomeForGuardExhaustion(result, ctx)
	if !ok {
		t.Fatal("expected blocked artifact-write outcome")
	}
	for _, want := range []string{
		"could not complete the requested artifact write",
		"Requested destination: /tmp/roboticus-soak",
		"only report success after the write is verified",
	} {
		if !strings.Contains(blocked, want) {
			t.Fatalf("blocked outcome missing %q: %q", want, blocked)
		}
	}
	for _, forbidden := range []string{
		"typed artifact-write proof",
		"Selected write surface",
		"Last guard reason",
	} {
		if strings.Contains(blocked, forbidden) {
			t.Fatalf("blocked outcome leaked %q: %q", forbidden, blocked)
		}
	}
}

func TestTaskDeferralNeedsArtifactWriteRetry_RequiresArtifactIntent(t *testing.T) {
	const reason = "action-bearing turn finalized without action-specific tool evidence or concrete block"
	ctx := &GuardContext{
		UserPrompt:        "section, not session. Continue the same task in one sentence and name one docs/testing file you observed.",
		SelectedToolNames: []string{"edit_file"},
	}

	if taskDeferralNeedsArtifactWriteRetry(reason, ctx) {
		t.Fatal("taskDeferralNeedsArtifactWriteRetry = true, want false for non-artifact correction turn")
	}
	ctx.DestinationRoot = "/tmp/roboticus-soak"
	if !taskDeferralNeedsArtifactWriteRetry(reason, ctx) {
		t.Fatal("taskDeferralNeedsArtifactWriteRetry = false, want true for destination-scoped artifact turn")
	}
}

func TestGuardExhaustionMustFailClosedForActionAndShapeContracts(t *testing.T) {
	for _, violation := range []string{"task_deferral", "output_contract"} {
		if !guardExhaustionMustFailClosed([]string{violation}) {
			t.Fatalf("guardExhaustionMustFailClosed(%q) = false, want true", violation)
		}
	}
}

func TestDecideVerifierRetryAfterProgress_SuppressesNarrativeOnlyIssues(t *testing.T) {
	progress := ExecutionProgress{SuccessfulToolResults: 1, SuccessfulArtifactWrites: 1}
	ctx := VerificationContext{PlannedAction: "execute_directly"}
	result := VerificationResult{
		Passed: false,
		Issues: []VerificationIssue{{Code: "unsupported_certainty"}},
	}

	disposition := decideVerifierRetryAfterProgress(result, ctx, progress)
	if disposition.Allow {
		t.Fatal("Allow = true, want false")
	}
	if disposition.Reason == "" {
		t.Fatal("Reason should explain the suppression")
	}
}

func TestDecideVerifierRetryAfterProgress_SuppressesNarrativeOnlyIssuesAfterProgressEvenWhenPlannedActionIsNotExecuteDirectly(t *testing.T) {
	progress := ExecutionProgress{SuccessfulToolResults: 1}
	ctx := VerificationContext{PlannedAction: "consult_memory"}
	result := VerificationResult{
		Passed: false,
		Issues: []VerificationIssue{{Code: "unsupported_certainty"}},
	}

	disposition := decideVerifierRetryAfterProgress(result, ctx, progress)
	if disposition.Allow {
		t.Fatal("Allow = true, want false")
	}
	if disposition.Reason == "" {
		t.Fatal("Reason should explain the suppression")
	}
}

func TestDecideVerifierRetryAfterProgress_AllowsExecutionCriticalIssues(t *testing.T) {
	progress := ExecutionProgress{SuccessfulToolResults: 1, SuccessfulArtifactWrites: 1}
	ctx := VerificationContext{PlannedAction: "execute_directly"}
	result := VerificationResult{
		Passed: false,
		Issues: []VerificationIssue{{Code: "unsupported_subgoal"}},
	}

	disposition := decideVerifierRetryAfterProgress(result, ctx, progress)
	if !disposition.Allow {
		t.Fatal("Allow = false, want true")
	}
}

func TestDecideVerifierRetryAfterProgress_AllowsSubgoalCoverageAfterPartialToolProgress(t *testing.T) {
	progress := ExecutionProgress{SuccessfulToolResults: 1}
	ctx := VerificationContext{PlannedAction: "execute_directly"}
	result := VerificationResult{
		Passed: false,
		Issues: []VerificationIssue{{Code: "subgoal_coverage"}},
	}

	disposition := decideVerifierRetryAfterProgress(result, ctx, progress)
	if !disposition.Allow {
		t.Fatal("Allow = false, want true")
	}
}

func TestDecideVerifierRetryAfterProgress_AllowsArtifactContentMismatchAfterProgress(t *testing.T) {
	progress := ExecutionProgress{SuccessfulToolResults: 1, SuccessfulArtifactWrites: 1}
	ctx := VerificationContext{PlannedAction: "execute_directly"}
	result := VerificationResult{
		Passed: false,
		Issues: []VerificationIssue{{Code: "artifact_content_mismatch"}},
	}

	disposition := decideVerifierRetryAfterProgress(result, ctx, progress)
	if !disposition.Allow {
		t.Fatal("Allow = false, want true")
	}
}

func TestDecideVerifierRetryAfterProgress_AllowsSourceArtifactUnreadAfterProgress(t *testing.T) {
	progress := ExecutionProgress{SuccessfulToolResults: 1, SuccessfulArtifactWrites: 1}
	ctx := VerificationContext{PlannedAction: "execute_directly", SourceArtifacts: []string{"tmp/input.txt"}}
	result := VerificationResult{
		Passed: false,
		Issues: []VerificationIssue{{Code: "source_artifact_unread"}},
	}

	disposition := decideVerifierRetryAfterProgress(result, ctx, progress)
	if !disposition.Allow {
		t.Fatal("Allow = false, want true")
	}
}

func TestDecideVerifierRetryAfterProgress_AllowsArtifactSetOverclaimAfterProgress(t *testing.T) {
	progress := ExecutionProgress{SuccessfulToolResults: 1, SuccessfulArtifactWrites: 1}
	ctx := VerificationContext{PlannedAction: "execute_directly"}
	result := VerificationResult{
		Passed: false,
		Issues: []VerificationIssue{{Code: "artifact_set_overclaim"}},
	}

	disposition := decideVerifierRetryAfterProgress(result, ctx, progress)
	if !disposition.Allow {
		t.Fatal("Allow = false, want true")
	}
}

func TestDecideVerifierRetryAfterProgress_AllowsUnexpectedArtifactWriteAfterProgress(t *testing.T) {
	progress := ExecutionProgress{SuccessfulToolResults: 1, SuccessfulArtifactWrites: 1}
	ctx := VerificationContext{PlannedAction: "execute_directly"}
	result := VerificationResult{
		Passed: false,
		Issues: []VerificationIssue{{Code: "artifact_unexpected_write"}},
	}

	disposition := decideVerifierRetryAfterProgress(result, ctx, progress)
	if !disposition.Allow {
		t.Fatal("Allow = false, want true")
	}
}
