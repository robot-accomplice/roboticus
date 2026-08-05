package pipeline

import (
	"strings"
	"testing"

	agenttools "roboticus/internal/agent/tools"
)

func TestFailedSourceReadToolSummaries_SanitizesPrivateAddressBlock(t *testing.T) {
	// The raw SSRF-guard error must never be templated into the user-facing
	// "we couldn't reach the sources" message; it is humanized instead, with the
	// raw detail left in the turn trace for operators.
	ctx := &GuardContext{
		ToolResults: []ToolResultEntry{{
			ToolName: "http_fetch",
			Output:   "Error: error: fetching from private or reserved addresses is not allowed",
			// The SSRF guard refused the fetch, so the call failed. This used to be inferred
			// from the words "not allowed" appearing in the output, which is the coupling the
			// typed status replaced; the row now states the outcome instead of implying it.
			CallFailed: true,
		}},
	}
	summary := failedSourceReadToolSummaries(ctx)
	lower := strings.ToLower(summary)
	if strings.Contains(lower, "fetching from private or reserved addresses") || strings.Contains(lower, "is not allowed") {
		t.Fatalf("summary leaked the raw transport error: %q", summary)
	}
	if !strings.Contains(lower, "publicly reachable") {
		t.Fatalf("summary should humanize the private-address failure; got %q", summary)
	}
}

func TestFailedSourceReadToolSummaries_OmitsUnknownRawError(t *testing.T) {
	// An uncategorized raw error is omitted (never leaked); the caller then falls
	// through to the generic blocker message rather than echoing internals.
	ctx := &GuardContext{
		ToolResults: []ToolResultEntry{{
			ToolName: "http_fetch",
			Output:   "error: internal tool panic\nstack trace: goroutine 42 [running]:",
		}},
	}
	if summary := failedSourceReadToolSummaries(ctx); summary != "" {
		t.Fatalf("uncategorized raw error must be omitted, not leaked; got %q", summary)
	}
}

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

// NOTE: the TestBlockedOutcomeForGuardExhaustion_* canned-message tests
// (internal-protocol leak, introspection-only task-deferral, internal
// execution-state leak) were removed 2026-06-26: per the operator rule, guard
// exhaustion no longer substitutes a canned message — it delivers the model's
// content (blockedOutcomeForGuardExhaustion always returns ("", false)). The
// deliver-content contract is covered by the F25 tests and the de-fang test.

func TestRecoveredOutcomeForGuardExhaustion_ProjectsInspectionListing(t *testing.T) {
	ctx := &GuardContext{
		UserPrompt:      "Now inspect the explicit child path /Users/operator/code/roboticus/docs/testing under that same docs tree and report two filenames you actually observed there.",
		InspectionRoots: []string{"/Users/operator/code/roboticus/docs/testing"},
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
		"/Users/operator/code/roboticus/docs/testing",
	} {
		if !strings.Contains(recovered, want) {
			t.Fatalf("recovered outcome %q missing %q", recovered, want)
		}
	}
}

func TestRecoveredOutcomeForGuardExhaustion_ProjectsWebReadEvidence(t *testing.T) {
	ctx := &GuardContext{
		UserPrompt: "Use a browser tool to open https://example.com and report the observed page title.",
		ToolResults: []ToolResultEntry{{
			ToolName: "browser_navigate",
			Output: "### Page\n" +
				"- Page URL: https://example.com/\n" +
				"- Page Title: Example Domain\n",
		}},
	}
	result := ApplyResult{
		Content:        "Assistant content: The observed title is Example Domain.\nFinalization complete in post-observation reflection mode.",
		RetryRequested: true,
		RetryReason:    "internal execution-state text leaked into assistant output",
		Violations:     []string{"internal_protocol: internal execution-state text leaked into assistant output"},
	}

	recovered, ok := recoveredOutcomeForGuardExhaustion(result, ctx)
	if !ok {
		t.Fatal("expected web-read evidence recovery outcome")
	}
	for _, want := range []string{"https://example.com", "Example Domain"} {
		if !strings.Contains(recovered, want) {
			t.Fatalf("recovered outcome %q missing %q", recovered, want)
		}
	}
	for _, forbidden := range []string{"Assistant content", "Finalization complete", "Nothing further was completed"} {
		if strings.Contains(recovered, forbidden) {
			t.Fatalf("recovered outcome leaked %q: %q", forbidden, recovered)
		}
	}
}

func TestRecoveredOutcomeForGuardExhaustion_DoesNotProjectStatusOnlyWebEvidence(t *testing.T) {
	result := ApplyResult{
		Content:        "I could not retrieve route-specific details from the link you provided, so I can't make a grounded recommendation about this trip yet.",
		RetryRequested: true,
		RetryReason:    "successful web-read evidence was not used in final answer",
		Violations:     []string{"execution_truth"},
	}

	for _, output := range []string{
		"URL: https://apis.google.com\nHTTP/1.1 200 OK",
		"Source URL: https://www.m%C3%A9t%C3%A9o.fr/France/Springfield\nHTTP 200 200 OK\nContent-Type: text/html; charset=UTF-8\nContent-Length: 0",
		"https://apis.google.com: HTTP/1.1 200 OK",
		"Observed web evidence from https://apis.google.com: HTTP/1.1 200 OK.",
		"HTTP/1.1 200 OK\nCross-Origin-Opener-Policy: same-origin-allow-popups\nReport-To: {\"group\":\"g\"}\nNel: {\"report_to\":\"g\"}",
		"Observed web evidence from https://apis.google.com: Cross-Origin-Opener-Policy: same-origin-allow-popups.",
		"Result",
	} {
		ctx := &GuardContext{
			UserPrompt:             "I'm thinking about taking this motorcycle route today: https://maps.app.goo.gl/8jfsTisSnqoueth68. What do you think?",
			Intents:                []string{"current_events"},
			SelectedToolNames:      []string{"http_fetch"},
			RequiredActionEvidence: []string{string(agenttools.OperationWebRead)},
			ToolResults: []ToolResultEntry{{
				ToolName: "http_fetch",
				Output:   output,
			}},
		}

		recovered, ok := recoveredOutcomeForGuardExhaustion(result, ctx)
		if ok {
			t.Fatalf("status-only web evidence should not be projected into a user-facing answer: %q", recovered)
		}
	}
}

func TestRecoveredOutcomeForGuardExhaustion_DoesNotProjectStaticAssetWebEvidence(t *testing.T) {
	result := ApplyResult{
		Content:        "The weather source timestamp appears to be UTC; the local Geneva time is two hours later.",
		RetryRequested: true,
		RetryReason:    "successful web-read evidence was not used in final answer",
		Violations:     []string{"execution_truth"},
	}
	ctx := &GuardContext{
		UserPrompt:             "Reconcile whether the weather timestamp was UTC, stale source data, or your own mistake.",
		Intents:                []string{"current_events"},
		SelectedToolNames:      []string{"http_fetch"},
		RequiredActionEvidence: []string{string(agenttools.OperationWebRead)},
		ToolResults: []ToolResultEntry{{
			ToolName: "http_fetch",
			Output:   "Observed web evidence from `https://cdn.worldweatheronline.com/images/wsymbols01_png_64/wsymbol_0001_sunny.png`: {.",
		}},
	}

	recovered, ok := recoveredOutcomeForGuardExhaustion(result, ctx)
	if ok {
		t.Fatalf("static asset web evidence should not be projected into a user-facing answer: %q", recovered)
	}
}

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
	ctx := &GuardContext{
		ToolResults: []ToolResultEntry{{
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
	ctx := &GuardContext{
		ToolResults: []ToolResultEntry{{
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
	ctx := &GuardContext{
		ToolResults: []ToolResultEntry{{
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

func TestExecutionTruthGuard_AllowsResolvedRouteAnswerGroundedInBrowserEvidence(t *testing.T) {
	ctx := &GuardContext{
		UserPrompt:             "I'm thinking about taking this trip on my motorcycle at some point today: https://maps.app.goo.gl/8jfsTisSnqoueth68\n\nwhat do you think?",
		Intents:                []string{"current_events"},
		SelectedToolNames:      []string{"browser_navigate"},
		RequiredActionEvidence: []string{string(agenttools.OperationWebRead)},
		ToolResults: []ToolResultEntry{{
			ToolName: "browser_navigate",
			Output: "### Page\n" +
				"- Page URL: https://www.google.com/maps/dir/Springfield/Gex/Les+Rousses/Saint-Cergue/Springfield\n" +
				"- Page Title: Av. de Mategnin 71, 1217 Springfield nach Av. de Mategnin 71, 1217 Springfield - Google Maps\n",
		}},
	}
	content := "That looks like a solid Jura motorcycle loop: Springfield to Gex, up toward Les Rousses, across Saint-Cergue, then back to Springfield. I would check same-day weather and daylight before leaving."

	result := (&ExecutionTruthGuard{}).CheckWithContext(content, ctx)
	if !result.Passed || result.Retry {
		t.Fatalf("resolved route answer should be considered grounded in browser evidence: %+v", result)
	}
}

func TestSynthesizePipelineResultFromToolObservations_SkipsStatusOnlyWebEvidence(t *testing.T) {
	session := NewSession("s", "a", "n")
	session.AddToolResult("call-1", "http_fetch", "Observed web evidence from https://apis.google.com: HTTP/1.1 200 OK.", false)

	if got := synthesizePipelineResultFromToolObservations(session); got != "" {
		t.Fatalf("status-only web observation must not become fallback user content: %q", got)
	}
}
