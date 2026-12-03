package pipeline

import (
	"strings"
	"testing"

	agenttools "kopos/internal/agent/tools"
	"kopos/internal/pipeline/guards"
)

func TestDecideGuardRetryAfterProgress_SuppressesNarrativeOnlyGuard(t *testing.T) {
	ctx := &guards.GuardContext{
		ToolResults: []guards.ToolResultEntry{{ToolName: "obsidian_write", Output: "wrote 32 bytes"}},
	}
	result := guards.ApplyResult{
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
	ctx := &guards.GuardContext{
		ToolResults: []guards.ToolResultEntry{{ToolName: "obsidian_write", Output: "wrote 32 bytes"}},
	}
	// This case was written against execution_truth, which is deleted. The
	// contract under test survives it: a guard on the hard-safety list must keep
	// its retry even after the turn made substantive tool progress, while a
	// narrative-only finding has it suppressed (the test above).
	result := guards.ApplyResult{
		Content:        "Created the note.",
		RetryRequested: true,
		RetryReason:    "claimed an action it did not verify",
		Violations:     []string{"action_verification"},
	}

	disposition := decideGuardRetryAfterProgress(result, ctx)
	if !disposition.Allow {
		t.Fatal("Allow = false, want true")
	}
}

// NOTE: the TestBlockedOutcomeForGuardExhaustion_* canned-message tests
// (internal-protocol leak, introspection-only task-deferral, internal
// execution-state leak) were removed 2026-06-26: per the operator rule, guard
// exhaustion no longer substitutes a canned message — it delivers the model's
// content (blockedOutcomeForGuardExhaustion always returns ("", false)). The
// deliver-content contract is covered by the F25 tests and the de-fang test.

func TestFirstWebEvidenceSummaryLine_IgnoresHTTPHeaders(t *testing.T) {
	output := "HTTP/1.1 200 OK\n" +
		"Server: ESF\n" +
		"Date: Mon, 25 May 2026 13:22:44 GMT\n" +
		"Content-Type: text/html; charset=utf-8\n" +
		"Access-Control-Allow-Credentials: true\n" +
		"Cross-Origin-Opener-Policy: same-origin-allow-popups\n" +
		"Report-To: {\"group\":\"g\"}\n" +
		"Nel: {\"report_to\":\"g\"}\n" +
		"X-Frame-Options: SAMEORIGIN\n"

	if got := firstWebEvidenceSummaryLine(output); got != "" {
		t.Fatalf("transport headers must not become web evidence summary, got %q", got)
	}
}

func TestFirstWebEvidenceSummaryLine_IgnoresStaticAssetFragments(t *testing.T) {
	output := "Observed web evidence from `https://cdn.worldweatheronline.com/images/wsymbols01_png_64/wsymbol_0001_sunny.png`: {.\n"

	if got := firstWebEvidenceSummaryLine(output); got != "" {
		t.Fatalf("static asset fragments must not become web evidence summary, got %q", got)
	}
}

func TestFirstWebEvidenceSummaryLine_StripsRawHTMLToReadableText(t *testing.T) {
	// Live Telegram regression: a MeteoSwiss web-read returned raw page HTML that
	// was surfaced verbatim as "Source evidence from <url>: <!DOCTYPE html>...".
	// Raw markup must never reach the user; the readable page text is surfaced
	// instead (clean-web-value-rendering).
	output := `<!DOCTYPE html><html lang="en"><head><title>MeteoSwiss</title></head>` +
		`<body><h1>Geneve / Cointrin</h1><p>Wednesday: 22 degrees, sunny</p></body></html>`
	got := firstWebEvidenceSummaryLine(output)
	if got == "" {
		t.Fatal("expected readable text extracted from HTML, got empty")
	}
	if strings.Contains(got, "<") || strings.Contains(strings.ToLower(got), "doctype") {
		t.Fatalf("raw HTML markup leaked into the evidence summary: %q", got)
	}
	if !strings.Contains(got, "Cointrin") || !strings.Contains(got, "22") {
		t.Fatalf("readable page value not extracted from HTML: %q", got)
	}
}

func TestFirstWebEvidenceSummaryLine_RejectsHTMLComment(t *testing.T) {
	// Live Telegram regression: a page whose first content line is an HTML comment
	// shipped "Source evidence from <url>: <!-- For non-Retina ... -->". An HTML
	// comment is not content and must never become evidence summary.
	out := "Source URL: https://www.meteoswiss.admin.ch/local-forecasts/springfield/1217.html\n" +
		"<!-- For non-Retina (@1x display) iPhone, iPod Touch, and Android devices: -->"
	if got := firstWebEvidenceSummaryLine(out); got != "" {
		t.Fatalf("an HTML comment must not become evidence summary, got %q", got)
	}
}

func TestLatestSuccessfulWebReadEvidence_SkipsScreenshotArtifacts(t *testing.T) {
	// Live Telegram regression: "Source evidence from mcp__playwright__browser_take_screenshot:
	// Screenshot of viewport." A screenshot is a visual artifact, not textual
	// evidence, and must not be surfaced as a grounded answer.
	ctx := &guards.GuardContext{
		ToolResults: []guards.ToolResultEntry{{
			ToolName: "mcp__playwright__browser_take_screenshot",
			Output:   "Screenshot of viewport.",
		}},
	}
	if _, ok := latestSuccessfulWebReadEvidence(ctx); ok {
		t.Fatal("a screenshot (visual artifact) must not be treated as textual web-read evidence")
	}
}

func TestWebReadOutcomeFromEvidence_PrefersRetrievedValueOverMetadata(t *testing.T) {
	// A real retrieved value takes precedence over bare page-title metadata, so a
	// content read never ships "has page title X" scaffolding when actual content
	// was retrieved. (A bare reachability/title request, where the title is the
	// answer, still surfaces it — covered by the recovery-projection tests.)
	ctx := &guards.GuardContext{
		ToolResults: []guards.ToolResultEntry{{
			ToolName: "http_fetch",
			Output:   "Source URL: https://example.com\nTitle: Example Domain\nThe ethereum price is 2001 USD right now.",
		}},
	}
	msg, ok := webReadOutcomeFromEvidence(ctx)
	if !ok {
		t.Fatal("expected a recovered outcome")
	}
	if !strings.Contains(msg, "2001") {
		t.Fatalf("recovered outcome should surface the retrieved value, not the page title: %q", msg)
	}
	if strings.Contains(msg, "has page title") {
		t.Fatalf("page-title metadata must not shadow a retrieved value: %q", msg)
	}
}

func TestWebReadOutcomeFromEvidence_DoesNotLeakRawHTML(t *testing.T) {
	ctx := &guards.GuardContext{
		ToolResults: []guards.ToolResultEntry{{
			ToolName: "http_fetch",
			Output: "Source URL: https://www.meteoswiss.admin.ch\n" +
				`<!DOCTYPE html><html lang="en"><head><title>MeteoSwiss</title></head><body><p>Geneve: 22 sunny</p></body></html>`,
		}},
	}
	msg, ok := webReadOutcomeFromEvidence(ctx)
	if !ok {
		t.Fatal("expected a web-read outcome message")
	}
	if strings.Contains(msg, "<!DOCTYPE") || strings.Contains(msg, "<html") || strings.Contains(msg, "<body") || strings.Contains(msg, "<p>") {
		t.Fatalf("delivered web-read outcome leaked raw HTML: %q", msg)
	}
}

func TestSynthesizePipelineResultFromToolObservations_SkipsStatusOnlyWebEvidence(t *testing.T) {
	session := NewSession("s", "a", "n")
	session.AddToolResult("call-1", "http_fetch", "Observed web evidence from https://apis.google.com: HTTP/1.1 200 OK.", false)

	if got := synthesizePipelineResultFromToolObservations(session); got != "" {
		t.Fatalf("status-only web observation must not become fallback user content: %q", got)
	}
}

// The guard-exhaustion recovery path is deleted along with the guards that could
// exhaust. The same web-evidence projection is still reached from the terminal
// inference-error path, so the properties those tests pinned (never project a bare
// HTTP status, never project a static asset) are pinned there instead.

// The single-case sibling of this test lives in post_success_retry_policy_recovery_test.go.
// These are the extra shapes the deleted guard-exhaustion tests carried: a bare status line,
// a transport-header block, an already-templated observation, and a one-word body.
func TestRecoveredOutcomeForTerminalInferenceError_RejectsStatusOnlyWebEvidenceVariants(t *testing.T) {
	for _, output := range []string{
		"URL: https://apis.google.com\nHTTP/1.1 200 OK",
		"Source URL: https://www.m%C3%A9t%C3%A9o.fr/France/Springfield\nHTTP 200 200 OK\nContent-Type: text/html; charset=UTF-8\nContent-Length: 0",
		"https://apis.google.com: HTTP/1.1 200 OK",
		"Observed web evidence from https://apis.google.com: HTTP/1.1 200 OK.",
		"HTTP/1.1 200 OK\nCross-Origin-Opener-Policy: same-origin-allow-popups\nReport-To: {\"group\":\"g\"}\nNel: {\"report_to\":\"g\"}",
		"Observed web evidence from https://apis.google.com: Cross-Origin-Opener-Policy: same-origin-allow-popups.",
		"Result",
	} {
		ctx := &guards.GuardContext{
			UserPrompt:             "I'm thinking about taking this motorcycle route today: https://maps.app.goo.gl/8jfsTisSnqoueth68. What do you think?",
			Intents:                []string{"current_events"},
			SelectedToolNames:      []string{"http_fetch"},
			RequiredActionEvidence: []string{string(agenttools.OperationWebRead)},
			ToolResults: []guards.ToolResultEntry{{
				ToolName: "http_fetch",
				Output:   output,
			}},
		}

		recovered, ok := recoveredOutcomeForTerminalInferenceError(ctx)
		if ok {
			t.Fatalf("status-only web evidence should not be projected into a user-facing answer: %q", recovered)
		}
	}
}

func TestRecoveredOutcomeForTerminalInferenceError_DoesNotProjectStaticAssetWebEvidence(t *testing.T) {
	ctx := &guards.GuardContext{
		UserPrompt:             "Reconcile whether the weather timestamp was UTC, stale source data, or your own mistake.",
		Intents:                []string{"current_events"},
		SelectedToolNames:      []string{"http_fetch"},
		RequiredActionEvidence: []string{string(agenttools.OperationWebRead)},
		ToolResults: []guards.ToolResultEntry{{
			ToolName: "http_fetch",
			Output:   "Observed web evidence from `https://cdn.worldweatheronline.com/images/wsymbols01_png_64/wsymbol_0001_sunny.png`: {.",
		}},
	}

	recovered, ok := recoveredOutcomeForTerminalInferenceError(ctx)
	if ok {
		t.Fatalf("static asset web evidence should not be projected into a user-facing answer: %q", recovered)
	}
}
