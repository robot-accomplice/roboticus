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

func TestDecideGuardRetryAfterProgress_NormalizesGuardViolationBeforeSuppression(t *testing.T) {
	ctx := &GuardContext{
		ToolResults: []ToolResultEntry{{ToolName: "browser_navigate", Output: "Page Title: Example Domain"}},
	}
	result := ApplyResult{
		Content:        `Assistant content: The observed title is "Example Domain".`,
		RetryRequested: true,
		RetryReason:    "internal execution-state text leaked into assistant output",
		Violations:     []string{"internal_protocol: internal execution-state text leaked into assistant output"},
	}

	disposition := decideGuardRetryAfterProgress(result, ctx)
	if !disposition.Allow {
		t.Fatal("Allow = false, want true for normalized internal_protocol violation after tool progress")
	}
}

func TestBlockedOutcomeForGuardExhaustion_InternalToolCallLeak(t *testing.T) {
	result := ApplyResult{
		Content:        `Let me fetch that. <tool_call name="web_search" arguments="{&quot;query&quot;:&quot;weather&quot;}"/>`,
		RetryRequested: true,
		RetryReason:    "raw tool_call protocol leaked outside a fenced code block",
		Violations:     []string{"internal_protocol"},
	}

	blocked, ok := blockedOutcomeForGuardExhaustion(result, &GuardContext{})
	if !ok {
		t.Fatal("expected internal protocol blocked outcome")
	}
	if strings.Contains(blocked, "tool_call") || strings.Contains(blocked, "<") {
		t.Fatalf("blocked outcome leaked internal protocol details: %q", blocked)
	}
	if strings.Contains(strings.ToLower(blocked), "i ") {
		t.Fatalf("framework blocker should not use first person: %q", blocked)
	}
}

// TestBlockedOutcomeForGuardExhaustion_IntrospectionOnlyTaskDeferral pins the
// honest-blocker escape valve (RCA: production turn 696abbc9). When the agent is
// asked to propose action on an introspection-only turn (no action tools), it
// narrates future actions it cannot execute, the task_deferral guard rejects
// every attempt, and the turn used to exhaust into the canned "couldn't get a
// confident answer" fallback. Instead, exhaustion on the introspection-only
// task_deferral reason must yield an honest limitation answer (framework voice,
// not first person) that names the missing action surface.
func TestBlockedOutcomeForGuardExhaustion_IntrospectionOnlyTaskDeferral(t *testing.T) {
	result := ApplyResult{
		Content:        "Let me check the cron jobs and then I'll propose what to do next.",
		RetryRequested: true,
		RetryReason:    "introspection-only turn narrated deferred action (semantic TASK_DEFERRAL)",
	}

	blocked, ok := blockedOutcomeForGuardExhaustion(result, &GuardContext{})
	if !ok {
		t.Fatal("expected an honest limitation outcome instead of the canned guard-exhaustion error")
	}
	low := strings.ToLower(blocked)
	if !strings.Contains(low, "introspection") {
		t.Fatalf("blocked outcome should name the introspection-only limitation: %q", blocked)
	}
	if strings.Contains(low, "i ") {
		t.Fatalf("framework blocker should not use first person: %q", blocked)
	}
	if strings.Contains(low, "couldn't get an answer") {
		t.Fatalf("should be an honest limitation, not the canned fallback: %q", blocked)
	}
}

func TestBlockedOutcomeForGuardExhaustion_InternalExecutionStateLeak(t *testing.T) {
	result := ApplyResult{
		Content:        "Observation mode: tools disabled, delivering finalization.",
		RetryRequested: true,
		RetryReason:    "internal execution-state text leaked into assistant output",
		Violations:     []string{"internal_protocol"},
	}

	blocked, ok := blockedOutcomeForGuardExhaustion(result, &GuardContext{})
	if !ok {
		t.Fatal("expected internal execution-state blocked outcome")
	}
	if strings.Contains(strings.ToLower(blocked), "tool-call") || strings.Contains(strings.ToLower(blocked), "observation mode") {
		t.Fatalf("blocked outcome used incorrect or leaked internal wording: %q", blocked)
	}
	if strings.Contains(strings.ToLower(blocked), "i ") {
		t.Fatalf("framework blocker should not use first person: %q", blocked)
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
		"Source URL: https://www.m%C3%A9t%C3%A9o.fr/France/Meyrin\nHTTP 200 200 OK\nContent-Type: text/html; charset=UTF-8\nContent-Length: 0",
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
	out := "Source URL: https://www.meteoswiss.admin.ch/local-forecasts/meyrin/1217.html\n" +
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
				"- Page URL: https://www.google.com/maps/dir/Meyrin/Gex/Les+Rousses/Saint-Cergue/Meyrin\n" +
				"- Page Title: Av. de Mategnin 71, 1217 Meyrin nach Av. de Mategnin 71, 1217 Meyrin - Google Maps\n",
		}},
	}
	content := "That looks like a solid Jura motorcycle loop: Meyrin to Gex, up toward Les Rousses, across Saint-Cergue, then back to Meyrin. I would check same-day weather and daylight before leaving."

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
		UserPrompt:             "What is the current weather in Meyrin?",
		Intents:                []string{"current_events"},
		RequiredActionEvidence: []string{string(agenttools.OperationWebRead)},
		ToolResults: []ToolResultEntry{{
			ToolName: "http_fetch",
			Output: "Source URL: https://www.m%C3%A9t%C3%A9o.fr/France/Meyrin\n" +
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

func TestBlockedOutcomeForGuardExhaustion_LiveWebEvidenceGap(t *testing.T) {
	ctx := &GuardContext{
		UserPrompt:        "Use any available browser or web tools to open https://example.com and tell me whether this runtime can browse the page.",
		SelectedToolNames: []string{"web_search"},
	}
	result := ApplyResult{
		RetryRequested: true,
		RetryReason:    "action-bearing turn finalized without action-specific tool evidence or concrete block",
		Violations:     []string{"task_deferral"},
	}

	blocked, ok := blockedOutcomeForGuardExhaustion(result, ctx)
	if !ok {
		t.Fatal("expected live-web-evidence blocker")
	}
	for _, want := range []string{
		"couldn't read the source(s) you referenced",
		"confirm or re-share",
		"https://example.com",
	} {
		if !strings.Contains(blocked, want) {
			t.Fatalf("blocked outcome missing %q: %q", want, blocked)
		}
	}
	if strings.Contains(strings.ToLower(blocked), "i could not") {
		t.Fatalf("framework blocker should not use agent first person: %q", blocked)
	}
}

func TestBlockedOutcomeForGuardExhaustion_LiveWebEvidenceGapWithoutSourceDiscovery(t *testing.T) {
	ctx := &GuardContext{
		UserPrompt:        "What is the current weather in Mayran, Switzerland?",
		SelectedToolNames: []string{"ghola", "http_fetch", "browser_navigate"},
	}
	result := ApplyResult{
		RetryRequested: true,
		RetryReason:    "action-bearing turn finalized without action-specific tool evidence or concrete block",
		Violations:     []string{"task_deferral"},
	}

	blocked, ok := blockedOutcomeForGuardExhaustion(result, ctx)
	if !ok {
		t.Fatal("expected live-web-evidence blocker")
	}
	for _, want := range []string{
		"couldn't look this up",
		"no web search provider is set up",
		"include a source URL",
	} {
		if !strings.Contains(blocked, want) {
			t.Fatalf("blocked outcome missing %q: %q", want, blocked)
		}
	}
	for _, generic := range []string{
		"Required live web evidence was not produced",
		"Selected web-read tools were available",
		"no successful web-read tool call completed",
	} {
		if strings.Contains(blocked, generic) {
			t.Fatalf("blocked outcome preserved generic framework blocker %q: %q", generic, blocked)
		}
	}
}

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
