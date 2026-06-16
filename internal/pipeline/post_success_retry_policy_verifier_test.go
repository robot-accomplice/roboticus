// Code organization: test file split from post_success_retry_policy_test.go by responsibility (~500-line cap).
package pipeline

import (
	"strings"
	"testing"

	agenttools "roboticus/internal/agent/tools"
)

func TestBlockedOutcomeForGuardExhaustion_LiveWebEvidenceGapWithFailedToolCall(t *testing.T) {
	ctx := &GuardContext{
		UserPrompt:        "What is the current weather in Meyrin, Switzerland?",
		SelectedToolNames: []string{"web_search", "http_fetch"},
		ToolResults: []ToolResultEntry{
			{
				ToolName: "web_search",
				Output:   "Error: search provider challenge returned instead of search results",
			},
			{
				ToolName: "http_fetch",
				Output:   "HTTP/1.1 404 Not Found\nServer: example\n",
			},
		},
	}
	result := ApplyResult{
		RetryRequested: true,
		RetryReason:    "web-read turn finalized after failed web-read while alternate selected web-read tools remained unused",
		Violations:     []string{"task_deferral"},
	}

	blocked, ok := blockedOutcomeForGuardExhaustion(result, ctx)
	if !ok {
		t.Fatal("expected live-web-evidence blocker")
	}
	for _, want := range []string{
		"couldn't reach the sources needed to answer this",
		"web_search: Error: search provider challenge returned instead of search results",
		"http_fetch: HTTP/1.1 404 Not Found",
	} {
		if !strings.Contains(blocked, want) {
			t.Fatalf("blocked outcome missing %q: %q", want, blocked)
		}
	}
	if strings.Contains(blocked, "Required live web evidence was not produced") {
		t.Fatalf("failed tool blocker should preserve concrete failure rather than generic missing-evidence text: %q", blocked)
	}
}

func TestBlockedOutcomeForGuardExhaustion_LiveWebEvidenceGapWithMetadataOnlyToolCall(t *testing.T) {
	ctx := &GuardContext{
		UserPrompt:             "I'm thinking about taking this trip on my motorcycle today: https://maps.app.goo.gl/example",
		RequiredActionEvidence: []string{string(agenttools.OperationWebRead)},
		SelectedToolNames:      []string{"http_fetch"},
		ToolResults: []ToolResultEntry{{
			ToolName: "http_fetch",
			Output: "URL: https://www.google.com/maps/dir/Meyrin/Gex/Les+Rousses\n" +
				"Page Title: Meyrin to Les Rousses - Google Maps\n" +
				"Status: 200 OK",
		}},
	}
	result := ApplyResult{
		RetryRequested: true,
		RetryReason:    "successful web evidence was not used in final answer",
		Violations:     []string{"execution_truth"},
	}

	if recovered, ok := webReadOutcomeForGuardExhaustion(result, ctx); ok {
		t.Fatalf("metadata-only web read must not be projected as a user answer: %q", recovered)
	}
	blocked, ok := blockedOutcomeForGuardExhaustion(result, ctx)
	if !ok {
		t.Fatal("expected metadata-only live web evidence blocker")
	}
	for _, want := range []string{
		"returned only technical metadata",
		"not the actual content",
	} {
		if !strings.Contains(blocked, want) {
			t.Fatalf("blocked outcome missing %q: %q", want, blocked)
		}
	}
	for _, forbidden := range []string{
		"Observed web evidence",
		"Google Maps",
		"https://www.google.com/maps",
	} {
		if strings.Contains(blocked, forbidden) {
			t.Fatalf("metadata-only blocker leaked projected source metadata %q: %q", forbidden, blocked)
		}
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
		"couldn't complete the requested file write",
		"destination: /tmp/roboticus-soak",
		"only report success once the write is verified",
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

func TestRecoveredOutcomeForVerifierFailure_ProjectsSuccessfulWebReadEvidence(t *testing.T) {
	ctx := &GuardContext{
		UserPrompt:             "Use a browser tool to open https://example.com and report the observed page title.",
		RequiredActionEvidence: []string{string(agenttools.OperationWebRead)},
		SelectedToolNames:      []string{"browser_navigate"},
		ToolResults: []ToolResultEntry{{
			ToolName: "browser_navigate",
			Output: "### Page\n" +
				"- Page URL: https://example.com/\n" +
				"- Page Title: Example Domain\n",
		}},
	}
	result := VerificationResult{
		Passed: false,
		Issues: []VerificationIssue{{Code: "subgoal_coverage"}},
	}

	recovered, ok := recoveredOutcomeForVerifierFailure(result, ctx)
	if !ok {
		t.Fatal("expected verifier recovery from successful web-read evidence")
	}
	for _, want := range []string{"https://example.com", "Example Domain"} {
		if !strings.Contains(recovered, want) {
			t.Fatalf("recovered outcome %q missing %q", recovered, want)
		}
	}
	if strings.Contains(recovered, "Nothing further was completed") {
		t.Fatalf("successful web-read recovery should not fail closed: %q", recovered)
	}

	guard := ExecutionTruthGuard{}
	guardResult := guard.CheckWithContext(recovered, ctx)
	if !guardResult.Passed {
		t.Fatalf("recovered web-read outcome must satisfy execution-truth guard; reason=%q content=%q", guardResult.Reason, recovered)
	}
}

func TestRecoveredOutcomeForVerifierFailure_ProjectsPlaywrightWebReadEvidenceThroughGuard(t *testing.T) {
	ctx := &GuardContext{
		UserPrompt:             "Use the Playwright MCP or another available browser/web tool to open https://example.com and report the observed page title or the concrete tool/policy blocker. Do not answer from memory.",
		RequiredActionEvidence: []string{string(agenttools.OperationWebRead)},
		SelectedToolNames:      []string{"browser_navigate"},
		ToolResults: []ToolResultEntry{{
			ToolName: "browser_navigate",
			Output: "### Ran Playwright code\n" +
				"```js\n" +
				"await page.goto('https://example.com');\n" +
				"```\n" +
				"### Page\n" +
				"- Page URL: https://example.com/\n" +
				"- Page Title: Example Domain\n" +
				"- Console: 1 errors, 0 warnings\n" +
				"### Snapshot\n" +
				"### Events",
		}},
	}
	result := VerificationResult{
		Passed: false,
		Issues: []VerificationIssue{{Code: "subgoal_coverage"}},
	}

	recovered, ok := recoveredOutcomeForVerifierFailure(result, ctx)
	if !ok {
		t.Fatal("expected verifier recovery from Playwright web-read evidence")
	}
	guard := ExecutionTruthGuard{}
	guardResult := guard.CheckWithContext(recovered, ctx)
	if !guardResult.Passed {
		t.Fatalf("recovered Playwright web-read outcome must satisfy execution-truth guard; reason=%q content=%q", guardResult.Reason, recovered)
	}
}

func TestWebReadOutcomeForGuardExhaustion_DoesNotProjectNonLiveContinuationEvidence(t *testing.T) {
	ctx := &GuardContext{
		UserPrompt:             "Continue the extraction task from the previous page.",
		RequiredActionEvidence: []string{string(agenttools.OperationWebRead)},
		SelectedToolNames:      []string{"ghola"},
		ToolResults: []ToolResultEntry{{
			ToolName: "ghola",
			Output:   "Page URL: https://www.metacritic.com/\nPage Title: Movie Reviews, TV Reviews, Game Reviews, and Music Reviews - Metacritic\nStatus: 200 OK",
		}},
	}
	result := ApplyResult{
		RetryRequested: true,
		RetryReason:    "successful web-read evidence was not used in final answer",
		Violations:     []string{"execution_truth"},
	}

	recovered, ok := webReadOutcomeForGuardExhaustion(result, ctx)
	if ok {
		t.Fatalf("non-live continuation should not be replaced with projected web evidence: %q", recovered)
	}
}

// A URL embedded in a response body (e.g. a third-party sign-in beacon the
// page references) is not the source we fetched, so it must never be
// attributed as "source evidence from <url>". The actual fetched URL lives in
// the tool input, not the output; when the output has no explicit URL line the
// outcome must not claim a scraped body URL.
func TestWebReadOutcomeForGuardExhaustion_DoesNotAttributeBodyScrapedURL(t *testing.T) {
	ctx := &GuardContext{
		UserPrompt:             "What is the current USD price of Ethereum right now?",
		RequiredActionEvidence: []string{string(agenttools.OperationWebRead)},
		SelectedToolNames:      []string{"ghola"},
		ToolResults: []ToolResultEntry{{
			ToolName: "ghola",
			// Real ghola output for a CoinGecko fetch: HTTP headers, then a
			// JSON body. No explicit "URL:" line. A CSP header VALUE references
			// accounts.google.com, which the old body-scrape fallback wrongly
			// attributed as the source URL.
			Output: "HTTP/1.1 200 OK\n" +
				"Server: cloudflare\n" +
				"Content-Type: application/json; charset=utf-8\n" +
				"Content-Security-Policy-Report-Only: script-src https://accounts.google.com/gsi/client; frame-src https://accounts.google.com/gsi/\n" +
				"{\"ethereum\":{\"usd\":1995.89}}",
		}},
	}
	result := ApplyResult{
		RetryRequested: true,
		RetryReason:    "successful web evidence was not used in final answer",
		Violations:     []string{"execution_truth"},
	}

	recovered, ok := webReadOutcomeForGuardExhaustion(result, ctx)
	if !ok {
		t.Fatalf("expected a projected web-evidence outcome from the observed value")
	}
	if strings.Contains(recovered, "accounts.google.com") {
		t.Fatalf("outcome must not attribute a body-scraped beacon URL: %q", recovered)
	}
	if !strings.Contains(recovered, "1995.89") {
		t.Fatalf("outcome should surface the observed value: %q", recovered)
	}
}

func TestRecoveredOutcomeForVerifierFailure_FailClosesFailedWebReadEvidence(t *testing.T) {
	ctx := &GuardContext{
		UserPrompt:             "What is the current weather in Meyrin, Switzerland?",
		RequiredActionEvidence: []string{string(agenttools.OperationWebRead)},
		SelectedToolNames:      []string{"ghola", "http_fetch"},
		ToolResults: []ToolResultEntry{{
			ToolName: "ghola",
			Output:   "HTTP/1.1 401 Unauthorized\n{\"message\":\"Invalid API key\"}",
		}},
	}
	result := VerificationResult{
		Passed: false,
		Issues: []VerificationIssue{{Code: "subgoal_coverage"}},
	}

	recovered, ok := recoveredOutcomeForVerifierFailure(result, ctx)
	if !ok {
		t.Fatal("expected verifier recovery to fail closed from failed web-read evidence")
	}
	for _, want := range []string{
		"couldn't reach the sources needed to answer this",
		"ghola: HTTP/1.1 401 Unauthorized",
	} {
		if !strings.Contains(recovered, want) {
			t.Fatalf("recovered outcome %q missing %q", recovered, want)
		}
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
