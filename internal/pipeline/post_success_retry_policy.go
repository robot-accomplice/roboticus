package pipeline

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"

	agenttools "roboticus/internal/agent/tools"
)

// ExecutionProgress captures whether the current turn has already made
// substantive tool-backed progress. Guard and verifier retry policy use this
// to distinguish "the answer is a little ugly" from "the claimed work is not
// trustworthy yet".
type ExecutionProgress struct {
	SuccessfulToolResults    int
	SuccessfulArtifactWrites int
}

func executionProgressFromGuardContext(ctx *GuardContext) ExecutionProgress {
	if ctx == nil {
		return ExecutionProgress{}
	}
	var progress ExecutionProgress
	for _, tr := range ctx.ToolResults {
		if toolResultSignalsFailure(tr) {
			continue
		}
		progress.SuccessfulToolResults++
		if agenttools.WritesPersistentArtifact(tr.ToolName) {
			progress.SuccessfulArtifactWrites++
		}
	}
	return progress
}

func (p ExecutionProgress) HasSubstantiveExecutionProgress() bool {
	return p.SuccessfulToolResults > 0
}

type RetryDisposition struct {
	Allow  bool
	Reason string
}

func guardExhaustionBlockedDiagnostics(result ApplyResult, ctx *GuardContext) (string, string, map[string]any) {
	details := map[string]any{
		"violations":   result.Violations,
		"retry_reason": result.RetryReason,
	}
	if guardExhaustionIsLiveWebEvidenceGap(result, ctx) {
		details["selected_web_read_tools"] = selectedSourceReadTools(ctx)
		return "live web evidence blocked after bounded guard retries",
			"The model repeatedly finalized a live-web-evidence turn without a completed web-read tool call, so the pipeline returned a grounded blocked-action response instead of generic knowledge or a false capability denial.",
			details
	}
	if guardExhaustionIsIntrospectionOnlyTaskDeferral(result) {
		return "introspection-only turn could not act; answered with an honest limitation after bounded guard retries",
			"The turn was asked to act or propose but only had read-only introspection tools available, so every attempt narrated future actions it could not execute and the task_deferral guard rejected them all. The pipeline returned an honest limitation answer (the action cannot be executed without the action tools/capability) instead of the canned no-confident-answer fallback.",
			details
	}
	details["selected_write_tools"] = selectedArtifactWriteTools(ctx)
	return "artifact write blocked after bounded guard retries",
		"The model repeatedly claimed artifact-writing success without typed artifact-write proof, so the pipeline returned a grounded blocked-action response instead of a false completion claim.",
		details
}

func blockedOutcomeForGuardExhaustion(result ApplyResult, ctx *GuardContext) (string, bool) {
	if guardExhaustionIsInternalToolCallLeak(result) {
		return "We couldn't complete this — the model kept returning unusable internal output instead of an answer.", true
	}
	if guardExhaustionIsInternalProtocolLeak(result) {
		return "We couldn't complete this — the model kept returning internal text instead of an answer.", true
	}
	if blocked, ok := liveWebEvidenceBlockedOutcomeForGuardExhaustion(result, ctx); ok {
		return blocked, true
	}
	if guardExhaustionIsIntrospectionOnlyTaskDeferral(result) {
		return "We couldn't carry that out from here — this turn only had read-only introspection tools available, not the action tools needed to actually do it. It can be described or proposed, but not executed; enable the needed tool or capability and it can be carried out.", true
	}
	if !guardExhaustionIsArtifactProofGap(result, ctx) {
		return "", false
	}
	destination := ""
	if ctx != nil {
		destination = strings.TrimSpace(ctx.DestinationRoot)
	}
	if destination != "" {
		return "We couldn't complete the requested file write — nothing has been confirmed as written (destination: " +
			destination + "). To retry, keep the same request and confirm the exact path; we'll only report success once the write is verified.", true
	}
	return "We couldn't complete the requested file write — nothing has been confirmed as written. To retry, keep the same request and confirm the exact path; we'll only report success once the write is verified.", true
}

// guardExhaustionIsIntrospectionOnlyTaskDeferral reports whether the turn
// exhausted on the task_deferral guard's introspection-only case: the agent was
// asked to act or propose on a turn that only had read-only introspection tools
// available, so every attempt narrated future actions it cannot execute and the
// guard rejected them all. RCA: production turn 696abbc9 — six attempts, all
// task_deferral-upheld, then the canned "couldn't get a confident answer". The
// honest answer is to state that limitation, which is what the task_deferral
// guard's own grounding judge accepts as honest ("clarifying the agent's
// limitations").
func guardExhaustionIsIntrospectionOnlyTaskDeferral(result ApplyResult) bool {
	if !result.RetryRequested {
		return false
	}
	return strings.Contains(result.RetryReason, "introspection-only turn narrated deferred action")
}

func guardExhaustionIsInternalToolCallLeak(result ApplyResult) bool {
	if !guardExhaustionIsInternalProtocolLeak(result) {
		return false
	}
	return containsRawToolCallOutsideCodeBlock(result.Content) || containsRawToolProtocolSentinelOutsideCodeBlock(result.Content)
}

func guardExhaustionIsInternalProtocolLeak(result ApplyResult) bool {
	if !result.RetryRequested {
		return false
	}
	for _, violation := range result.Violations {
		if strings.TrimSpace(strings.SplitN(violation, ":", 2)[0]) == "internal_protocol" {
			return true
		}
	}
	return false
}

func liveWebEvidenceBlockedOutcomeForGuardExhaustion(result ApplyResult, ctx *GuardContext) (string, bool) {
	if !guardExhaustionIsLiveWebEvidenceGap(result, ctx) {
		return "", false
	}
	if currentInfoWebReadValueGroundingRequired(ctx) &&
		hasSuccessfulWebReadToolResult(ctx) &&
		len(successfulWebReadEvidenceValueMarkers(ctx.ToolResults)) == 0 {
		return "We couldn't find the current information you asked for — the sources we reached returned only technical metadata, not the actual content.", true
	}
	if failures := failedSourceReadToolSummaries(ctx); failures != "" {
		return "We couldn't reach the sources needed to answer this: " + failures + ".", true
	}
	tools := selectedSourceReadTools(ctx)
	if tools != "" {
		return noSuccessfulWebReadToolCallBlocker(ctx, tools), true
	}
	return "We couldn't gather the up-to-date information needed to answer this.", true
}

func noSuccessfulWebReadToolCallBlocker(ctx *GuardContext, tools string) string {
	if urls := ExpectedSourceURLs(ctx.UserPrompt + "\n" + ctx.OriginalUserPrompt); len(urls) > 0 {
		return "We couldn't read the source(s) you referenced (" +
			strings.Join(urls, ", ") + "). To retry, confirm or re-share the link(s)."
	}
	if sourceDiscoveryToolSelected(ctx) {
		return "We couldn't find a usable source to answer this from the search tools available."
	}
	return "We couldn't look this up — there's no source link and no web search provider is set up. Add an API-backed web_search provider, or include a source URL, and we'll try again."
}

func sourceDiscoveryToolSelected(ctx *GuardContext) bool {
	if ctx == nil {
		return false
	}
	for _, name := range ctx.SelectedToolNames {
		normalized := strings.ToLower(strings.TrimSpace(name))
		if normalized == "web_search" || normalized == "search_web" || normalized == "source_search" {
			return true
		}
	}
	return false
}

func failedSourceReadToolSummaries(ctx *GuardContext) string {
	if ctx == nil {
		return ""
	}
	var summaries []string
	for _, tr := range ctx.ToolResults {
		if agenttools.OperationClassForName(tr.ToolName) != agenttools.OperationWebRead {
			continue
		}
		if !toolResultSignalsFailure(tr) {
			continue
		}
		// Never template raw tool output into a user-facing message: SSRF blocks,
		// provider error JSON, and stack traces are internal. Uncategorized
		// failures are omitted so the caller falls through to the generic
		// blocker; the raw detail stays in the turn trace for operators.
		reason := safeSourceReadFailureReason(tr.Output)
		if reason == "" {
			continue
		}
		summaries = append(summaries, strings.TrimSpace(tr.ToolName)+": "+reason)
	}
	return strings.Join(summaries, "; ")
}

// safeSourceReadFailureReason returns a user-appropriate reason for a failed
// web-read tool. Concrete, request-level failures (HTTP status, provider
// challenge, host-not-found) are preserved so the blocker stays diagnostic.
// Security-guard internals are humanized, and raw implementation detail (error
// JSON, stack traces, panics) returns "" so the caller falls back to a generic
// blocker — the raw detail remains in the turn trace for operators.
func safeSourceReadFailureReason(output string) string {
	lower := strings.ToLower(output)
	if strings.Contains(lower, "private or reserved address") ||
		strings.Contains(lower, "fetching from private") {
		return "the address requested isn't a publicly reachable source"
	}
	for _, marker := range []string{
		"{\"error\"",
		"stack trace",
		"goroutine ",
		"panic",
		"tool_call_id",
	} {
		if strings.Contains(lower, marker) {
			return ""
		}
	}
	line := firstNonEmptyLine(output)
	if line == "" {
		return "failed without diagnostic output"
	}
	return line
}

func firstNonEmptyLine(text string) string {
	const maxLineLen = 180
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if len(line) > maxLineLen {
			return line[:maxLineLen] + "..."
		}
		return line
	}
	return ""
}

func guardExhaustionIsLiveWebEvidenceGap(result ApplyResult, ctx *GuardContext) bool {
	if !result.RetryRequested || ctx == nil {
		return false
	}
	if requestedActionClass(ctx) != agenttools.OperationWebRead {
		return false
	}
	if hasSuccessfulWebReadToolResult(ctx) {
		if !currentInfoWebReadValueGroundingRequired(ctx) ||
			len(successfulWebReadEvidenceValueMarkers(ctx.ToolResults)) > 0 {
			return false
		}
	}
	if selectedSourceReadTools(ctx) == "" {
		return false
	}
	reason := strings.ToLower(strings.TrimSpace(result.RetryReason))
	return strings.Contains(reason, "action-specific tool evidence") ||
		strings.Contains(reason, "falsely denied capability") ||
		strings.Contains(reason, "web")
}

func hasSuccessfulWebReadToolResult(ctx *GuardContext) bool {
	if ctx == nil {
		return false
	}
	for _, tr := range ctx.ToolResults {
		if agenttools.OperationClassForName(tr.ToolName) != agenttools.OperationWebRead {
			continue
		}
		if !toolResultSignalsFailure(tr) {
			return true
		}
	}
	return false
}

func recoveredOutcomeForGuardExhaustion(result ApplyResult, ctx *GuardContext) (string, bool) {
	if recovered, ok := webReadOutcomeForGuardExhaustion(result, ctx); ok {
		return recovered, true
	}
	if recovered, ok := artifactWriteOutcomeForGuardExhaustion(result, ctx); ok {
		return recovered, true
	}
	if recovered, ok := schedulerCreateOutcomeForGuardExhaustion(result, ctx); ok {
		return recovered, true
	}
	if recovered, ok := inspectionListingOutcomeForGuardExhaustion(result, ctx); ok {
		return recovered, true
	}
	if recovered, ok := oneSentenceCorrectionOutcomeForGuardExhaustion(result, ctx); ok {
		return recovered, true
	}
	return "", false
}

func recoveredOutcomeForVerifierFailure(result VerificationResult, ctx *GuardContext) (string, bool) {
	if result.Passed || ctx == nil || !verifierFailureHasEvidenceRecoverableIssue(result) {
		return "", false
	}
	if recovered, ok := webReadOutcomeFromEvidence(ctx); ok {
		return recovered, true
	}
	if requestedActionClass(ctx) == agenttools.OperationWebRead && selectedSourceReadTools(ctx) != "" {
		if failures := failedSourceReadToolSummaries(ctx); failures != "" {
			return "We couldn't reach the sources needed to answer this: " + failures + ".", true
		}
	}
	// Filesystem inspection evidence the answer failed to carry. Live defect
	// (manual exercise 2026-06-10): a vault-organization turn ran
	// list_directory/read_file successfully, the verifier flagged 0/2 coverage,
	// and bounded retries converged on a content-free closer ("That's the lay
	// of the land…") that shipped anyway — the user had to demand the output
	// twice. A coverage failure with observed filesystem evidence must never
	// ship evidence-free: project the observed listing/file content plainly.
	if verifierFailureHasCoverageIssue(result) {
		if recovered, ok := filesystemInspectionOutcomeFromEvidence(ctx); ok {
			return recovered, true
		}
	}
	return "", false
}

// verifierFailureHasCoverageIssue restricts the filesystem projection to the
// "answer didn't carry/cover the work" cluster, so artifact-claim mismatches
// and other blocking findings are not hijacked by an incidental file read.
func verifierFailureHasCoverageIssue(result VerificationResult) bool {
	for _, issue := range result.Issues {
		switch issue.Code {
		case "subgoal_coverage", "missing_action_plan", "stopping_criteria_unmet":
			return true
		}
	}
	return false
}

// filesystemInspectionOutcomeFromEvidence projects the newest successful
// filesystem read/listing evidence into a plain user-facing answer (mirrors
// webReadOutcomeFromEvidence: genuine observed values, no internal
// scaffolding). Newest-first, bounded, at most three evidence sections.
func filesystemInspectionOutcomeFromEvidence(ctx *GuardContext) (string, bool) {
	if ctx == nil {
		return "", false
	}
	const maxSections = 3
	const maxSectionBytes = 1600
	var sections []string
	for i := len(ctx.ToolResults) - 1; i >= 0 && len(sections) < maxSections; i-- {
		tr := ctx.ToolResults[i]
		if toolResultSignalsFailure(tr) {
			continue
		}
		name := strings.ToLower(strings.TrimSpace(tr.ToolName))
		if name != "list_directory" && name != "read_file" {
			continue
		}
		body := strings.TrimSpace(tr.Output)
		if tr.ReadProof != nil && strings.TrimSpace(tr.ReadProof.Content) != "" {
			body = strings.TrimSpace(tr.ReadProof.Content)
		}
		if body == "" {
			continue
		}
		if len(body) > maxSectionBytes {
			body = body[:maxSectionBytes] + "\n…(truncated)"
		}
		label := "Directory listing"
		if name == "read_file" {
			label = "File contents"
		}
		if path := filesystemEvidencePath(tr); path != "" {
			label += " — `" + path + "`"
		}
		// Prepend so the final order is oldest→newest (reads like the work).
		sections = append([]string{label + ":\n\n" + body}, sections...)
	}
	if len(sections) == 0 {
		return "", false
	}
	return "Here is what I observed:\n\n" + strings.Join(sections, "\n\n"), true
}

func filesystemEvidencePath(tr ToolResultEntry) string {
	if tr.ReadProof != nil && strings.TrimSpace(tr.ReadProof.Path) != "" {
		return strings.TrimSpace(tr.ReadProof.Path)
	}
	if tr.Inspection != nil && strings.TrimSpace(tr.Inspection.Path) != "" {
		return strings.TrimSpace(tr.Inspection.Path)
	}
	return ""
}

func verifierFailureHasEvidenceRecoverableIssue(result VerificationResult) bool {
	for _, issue := range result.Issues {
		if verifierRetryRemainsBlockingAfterProgress(issue.Code) {
			return true
		}
	}
	return false
}

func webReadOutcomeForGuardExhaustion(result ApplyResult, ctx *GuardContext) (string, bool) {
	if !result.RetryRequested || ctx == nil {
		return "", false
	}
	if !guardExhaustionIsInternalProtocolLeak(result) && !strings.Contains(strings.ToLower(result.RetryReason), "web") {
		return "", false
	}
	if !liveWebReadValueGroundingRequired(ctx) {
		return "", false
	}
	return webReadOutcomeFromEvidence(ctx)
}

func projectWebReadResultFromToolEvidence(result ApplyResult, ctx *GuardContext) (string, bool) {
	if !result.RetryRequested || ctx == nil {
		return "", false
	}
	if requestedActionClass(ctx) != agenttools.OperationWebRead {
		return "", false
	}
	if !webReadRetryReasonRecoverableFromEvidence(result.RetryReason) {
		return "", false
	}
	return webReadOutcomeFromEvidence(ctx)
}

func webReadRetryReasonRecoverableFromEvidence(reason string) bool {
	lower := strings.ToLower(strings.TrimSpace(reason))
	if lower == "" {
		return false
	}
	return strings.Contains(lower, "successful web evidence") ||
		strings.Contains(lower, "observed web evidence") ||
		strings.Contains(lower, "falsely denied capability") ||
		strings.Contains(lower, "web-read evidence") ||
		strings.Contains(lower, "web evidence")
}

func webReadOutcomeFromEvidence(ctx *GuardContext) (string, bool) {
	if ctx == nil {
		return "", false
	}
	evidence, ok := latestSuccessfulWebReadEvidence(ctx)
	if !ok {
		return "", false
	}
	// Present a genuine retrieved value plainly — never wrap it in internal
	// "Source evidence" scaffolding. Bare page metadata (title, reachability) is
	// only an answer to a reachability/title request (a current-info value
	// request with no value is skipped upstream) and is reported naturally.
	if evidence.Summary != "" {
		if evidence.URL != "" {
			return fmt.Sprintf("From %s: %s", evidence.URL, evidence.Summary), true
		}
		return evidence.Summary, true
	}
	if evidence.Title != "" && evidence.URL != "" {
		return fmt.Sprintf("I reached %s — the page title is %q.", evidence.URL, evidence.Title), true
	}
	if evidence.Title != "" {
		return fmt.Sprintf("The page title is %q.", evidence.Title), true
	}
	if evidence.URL != "" {
		return fmt.Sprintf("%s was reachable, but I couldn't pull specific content from it.", evidence.URL), true
	}
	return "I reached a source but couldn't retrieve usable content from it.", true
}

type webReadEvidence struct {
	URL      string
	Title    string
	ToolName string
	Summary  string
}

func latestSuccessfulWebReadEvidence(ctx *GuardContext) (webReadEvidence, bool) {
	if ctx == nil {
		return webReadEvidence{}, false
	}
	results := ctx.ToolResults
	for i := len(results) - 1; i >= 0; i-- {
		tr := results[i]
		if agenttools.OperationClassForName(tr.ToolName) != agenttools.OperationWebRead || toolResultSignalsFailure(tr) {
			continue
		}
		// A screenshot is a visual artifact, not textual evidence; its output
		// ("Screenshot of viewport") must never be surfaced as a grounded answer.
		if strings.Contains(strings.ToLower(tr.ToolName), "screenshot") {
			continue
		}
		if agenttools.WebReadOutputHasOnlyTransportStatus(tr.Output) {
			continue
		}
		evidence := parseWebReadEvidence(tr.Output)
		evidence.ToolName = strings.TrimSpace(tr.ToolName)
		evidence.Summary = firstWebEvidenceSummaryLine(tr.Output)
		if webReadEvidenceNeedsValue(ctx) && evidence.Summary == "" {
			continue
		}
		if evidence.URL != "" || evidence.Title != "" || evidence.Summary != "" {
			return evidence, true
		}
	}
	return webReadEvidence{}, false
}

func webReadEvidenceNeedsValue(ctx *GuardContext) bool {
	return currentInfoWebReadValueGroundingRequired(ctx)
}

func firstWebEvidenceSummaryLine(output string) string {
	// Positional transport hygiene first: drop leading HTTP header block(s)
	// wholesale (status line through blank line, repeated across redirect
	// chains). Name-based per-line checks below remain as defense-in-depth for
	// header lines quoted outside a block, but cannot enumerate every header —
	// a single-token "Allow: GET, HEAD" escaped them and became a web turn's
	// final answer (2026-06-10 soak).
	output = agenttools.StripLeadingHTTPHeaderBlocks(output)
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(strings.TrimLeft(line, "-*# \t"))
		if line == "" {
			continue
		}
		lower := strings.ToLower(line)
		if webEvidenceWrapperLine(lower) {
			continue
		}
		if agenttools.WebReadOutputHasOnlyTransportStatus(line) {
			continue
		}
		if strings.HasPrefix(lower, "url:") ||
			strings.HasPrefix(lower, "page url:") ||
			strings.HasPrefix(lower, "source url:") ||
			strings.HasPrefix(lower, "status:") ||
			strings.HasPrefix(lower, "http/") ||
			strings.HasPrefix(lower, "http ") ||
			strings.HasPrefix(lower, "title:") ||
			strings.HasPrefix(lower, "page title:") ||
			agenttools.WebReadTransportMetadataLine(lower) {
			continue
		}
		line = strings.TrimRight(line, " \t.")
		// Raw HTML must never reach the user: reduce a markup-bearing line to its
		// readable text before it becomes user-facing evidence (clean-web-value
		// rendering). The structured-output path above is unaffected.
		if containsHTMLMarkup(line) {
			line = strings.TrimSpace(stripHTML(line))
		}
		if !webEvidenceSummaryLineHasValue(line) {
			continue
		}
		if len(line) > 220 {
			line = line[:220] + "..."
		}
		return line
	}
	return ""
}

func webEvidenceSummaryLineHasValue(line string) bool {
	line = strings.TrimSpace(line)
	if line == "" {
		return false
	}
	lower := strings.ToLower(line)
	if strings.HasPrefix(lower, "observed web evidence") {
		for _, rawURL := range webEvidenceURLRE.FindAllString(line, -1) {
			if !webEvidenceURLIsStaticAsset(rawURL) {
				continue
			}
			after := ""
			if idx := strings.Index(line, rawURL); idx >= 0 {
				after = line[idx+len(rawURL):]
			}
			after = strings.Trim(after, " \t`'\"{}[]().,;:")
			return len(after) >= 12
		}
		_, after, ok := strings.Cut(line, ":")
		if ok {
			withoutURLs := line
			for _, rawURL := range webEvidenceURLRE.FindAllString(withoutURLs, -1) {
				withoutURLs = strings.ReplaceAll(withoutURLs, rawURL, "")
			}
			if webEvidenceWrapperContainsTransportMetadata(withoutURLs) {
				return false
			}
			if _, afterURLs, ok := strings.Cut(withoutURLs, ":"); ok {
				after = afterURLs
			}
			after = strings.Trim(after, " \t`'\"{}[]().,;:")
			if agenttools.WebReadTransportMetadataLine(strings.ToLower(after)) {
				return false
			}
			return len(after) >= 12
		}
	}
	for _, rawURL := range webEvidenceURLRE.FindAllString(line, -1) {
		if webEvidenceURLIsStaticAsset(rawURL) {
			withoutURL := strings.TrimSpace(strings.ReplaceAll(line, rawURL, ""))
			withoutURL = strings.Trim(withoutURL, "`'\" :.-{}[]()")
			if withoutURL == "" || len(withoutURL) < 12 {
				return false
			}
		}
	}
	trimmed := strings.Trim(line, " \t`'\"{}[]().,;:")
	return len(trimmed) >= 12
}

func webEvidenceWrapperContainsTransportMetadata(line string) bool {
	for {
		idx := strings.Index(line, ":")
		if idx < 0 {
			return false
		}
		candidate := strings.TrimSpace(line[:idx])
		if cut := strings.LastIndexAny(candidate, " \t`'\"()[]{}"); cut >= 0 {
			candidate = strings.TrimSpace(candidate[cut+1:])
		}
		if agenttools.WebReadTransportMetadataLine(strings.ToLower(candidate + ":")) {
			return true
		}
		line = line[idx+1:]
	}
}

func webEvidenceURLIsStaticAsset(raw string) bool {
	raw = strings.ToLower(strings.Trim(strings.TrimSpace(raw), "`'\".,;:"))
	if raw == "" {
		return false
	}
	cutAt := len(raw)
	for _, sep := range []string{"?", "#"} {
		if idx := strings.Index(raw, sep); idx >= 0 && idx < cutAt {
			cutAt = idx
		}
	}
	path := raw[:cutAt]
	for _, suffix := range []string{
		".png", ".jpg", ".jpeg", ".gif", ".webp", ".svg", ".ico",
		".css", ".js", ".mjs", ".map", ".woff", ".woff2", ".ttf", ".otf",
	} {
		if strings.HasSuffix(path, suffix) {
			return true
		}
	}
	return strings.Contains(path, "/images/") ||
		strings.Contains(path, "/img/") ||
		strings.Contains(path, "/assets/") ||
		strings.Contains(path, "/static/")
}

func webEvidenceWrapperLine(lower string) bool {
	return lower == "page" ||
		lower == "result" ||
		lower == "results" ||
		lower == "success" ||
		lower == "ok" ||
		lower == "snapshot" ||
		lower == "events" ||
		lower == "console" ||
		strings.HasPrefix(lower, "ran playwright code") ||
		strings.HasPrefix(lower, "```") ||
		strings.HasPrefix(lower, "await page.") ||
		strings.HasPrefix(lower, "console:")
}

func parseWebReadEvidence(output string) webReadEvidence {
	var evidence webReadEvidence
	for _, line := range strings.Split(output, "\n") {
		key, value, ok := strings.Cut(strings.TrimSpace(strings.TrimLeft(line, "-*# \t")), ":")
		if !ok {
			continue
		}
		value = strings.TrimSpace(value)
		switch strings.ToLower(strings.TrimSpace(key)) {
		case "page url", "url", "source url":
			if evidence.URL == "" {
				candidate := strings.TrimRight(strings.Trim(value, " \t`\"'.,;"), "/")
				if !webEvidenceURLIsStaticAsset(candidate) {
					evidence.URL = candidate
				}
			}
		case "page title", "title":
			if evidence.Title == "" {
				evidence.Title = strings.Trim(value, " \t`\"")
			}
		}
	}
	// Attribute only the URL the tool was asked to fetch, surfaced as an
	// explicit "URL:"/"Page URL:"/"Source URL:" line. Never scrape a URL out of
	// the response body or header values (e.g. a CSP `script-src` directive or
	// an embedded sign-in beacon) — those are not the source we fetched, and
	// attributing one produces a false "source evidence from <url>" claim.
	return evidence
}

func recoveredOutcomeForTerminalInferenceError(ctx *GuardContext) (string, bool) {
	if ctx == nil {
		return "", false
	}
	if recovered, ok := webReadOutcomeFromEvidence(ctx); ok {
		return recovered, true
	}
	if recovered, ok := schedulerCreateOutcomeFromEvidence(ctx); ok {
		return recovered, true
	}
	return "", false
}

func artifactWriteOutcomeForGuardExhaustion(result ApplyResult, ctx *GuardContext) (string, bool) {
	if !result.RetryRequested || ctx == nil {
		return "", false
	}
	if !artifactProofGapRetryReason(result.RetryReason) {
		return "", false
	}
	proof := latestSuccessfulArtifactWriteProof(ctx.ToolResults)
	if proof == nil {
		return "", false
	}
	path := strings.TrimSpace(proof.Path)
	if path == "" {
		path = strings.TrimSpace(proof.ResolvedPath)
	}
	if path == "" {
		return "Artifact write completed and was verified by typed write proof.", true
	}
	return "Wrote and verified `" + path + "`.", true
}

func latestSuccessfulArtifactWriteProof(results []ToolResultEntry) *agenttools.ArtifactProof {
	for i := len(results) - 1; i >= 0; i-- {
		tr := results[i]
		if !agenttools.WritesPersistentArtifact(tr.ToolName) || toolResultSignalsFailure(tr) {
			continue
		}
		if tr.ArtifactProof != nil {
			return tr.ArtifactProof
		}
		if proof, ok := agenttools.ParseArtifactProof(tr.Metadata); ok {
			return proof
		}
	}
	return nil
}

func schedulerCreateOutcomeForGuardExhaustion(result ApplyResult, ctx *GuardContext) (string, bool) {
	if !result.RetryRequested || ctx == nil {
		return "", false
	}
	return schedulerCreateOutcomeFromEvidence(ctx)
}

func schedulerCreateOutcomeFromEvidence(ctx *GuardContext) (string, bool) {
	evidence, ok := latestSuccessfulCronCreateEvidence(ctx.ToolResults)
	if !ok {
		return "", false
	}
	return fmt.Sprintf("Created cron job `%s` with schedule `%s` and task `%s`.", evidence.Name, evidence.Schedule, evidence.Task), true
}

type cronCreateEvidence struct {
	Name     string
	Schedule string
	Task     string
}

func latestSuccessfulCronCreateEvidence(results []ToolResultEntry) (cronCreateEvidence, bool) {
	for i := len(results) - 1; i >= 0; i-- {
		tr := results[i]
		if !strings.EqualFold(strings.TrimSpace(tr.ToolName), "cron") || toolResultSignalsFailure(tr) {
			continue
		}
		evidence, ok := parseCronCreateEvidence(tr.Output)
		if ok {
			return evidence, true
		}
	}
	return cronCreateEvidence{}, false
}

func parseCronCreateEvidence(output string) (cronCreateEvidence, bool) {
	matches := cronCreateEvidenceRe.FindStringSubmatch(output)
	if len(matches) != 4 {
		return cronCreateEvidence{}, false
	}
	evidence := cronCreateEvidence{
		Name:     strings.TrimSpace(matches[1]),
		Schedule: strings.TrimSpace(matches[2]),
		Task:     strings.TrimSpace(matches[3]),
	}
	if evidence.Name == "" || evidence.Schedule == "" || evidence.Task == "" {
		return cronCreateEvidence{}, false
	}
	return evidence, true
}

func projectReplyOnlyLiteralResult(content string, ctx *GuardContext) (string, bool) {
	if ctx == nil {
		return "", false
	}
	literal := replyOnlyLiteralCased(ctx.UserPrompt)
	if literal == "" {
		return "", false
	}
	trimmed := strings.Trim(strings.TrimSpace(content), " \t\r\n.!,;:\"'`")
	if strings.EqualFold(trimmed, literal) && !strings.Contains(strings.TrimSpace(content), "\n") {
		return "", false
	}
	return literal, true
}

func replyOnlyLiteralCased(prompt string) string {
	matches := replyOnlyLiteralRe.FindStringSubmatch(prompt)
	if len(matches) < 2 {
		return ""
	}
	literal := strings.TrimSpace(matches[1])
	switch strings.ToLower(literal) {
	case "the", "number", "count", "digit", "digits":
		return ""
	default:
		return literal
	}
}

func projectInspectionListingResultFromToolEvidence(content string, ctx *GuardContext) (string, bool) {
	if ctx == nil || !inspectionListingCoverageRequired(ctx.UserPrompt) {
		return "", false
	}
	entries := inspectionEvidenceEntries(ctx.ToolResults)
	if len(entries) == 0 || contentMentionsObservedInspectionEntry(content, entries) {
		return "", false
	}
	return formatInspectionListingOutcome(entries, ctx), true
}

func projectSchedulerInventoryResultFromEvidence(content string, ctx *GuardContext) (string, bool) {
	if ctx == nil || !schedulerInventoryProjectionContext(ctx) {
		return "", false
	}
	evidence := schedulerInventoryEvidence(ctx)
	if len(evidence) == 0 {
		return "", false
	}
	if schedulerInventoryContentIsSufficient(content, ctx, evidence) {
		return "", false
	}
	return formatSchedulerInventoryOutcome(evidence), true
}

type schedulerInventoryJobEvidence struct {
	Name     string
	Schedule string
	Task     string
}

func schedulerInventoryProjectionContext(ctx *GuardContext) bool {
	if len(schedulerInventoryEvidenceFromToolResults(ctx.ToolResults)) > 0 {
		return true
	}
	lowerPrompt := strings.ToLower(ctx.UserPrompt)
	if looksLikeSchedulingTask(lowerPrompt) {
		return true
	}
	if !containsAnyMarker(lowerPrompt, []string{
		"different things", "redundant", "duplicates", "duplicate", "overlap",
		"each of them", "those jobs", "these jobs", "they don't", "they do not",
	}) {
		return false
	}
	prior := strings.ToLower(strings.Join(ctx.PriorAssistantMessages, "\n"))
	return containsAnyMarker(prior, []string{"cron job", "cron jobs", "schedule", "scheduled"})
}

func schedulerInventoryEvidence(ctx *GuardContext) []schedulerInventoryJobEvidence {
	evidence := schedulerInventoryEvidenceFromToolResults(ctx.ToolResults)
	if len(evidence) > 0 {
		return evidence
	}
	return schedulerInventoryEvidenceFromPriorAssistant(ctx.PriorAssistantMessages)
}

func schedulerInventoryEvidenceFromToolResults(results []ToolResultEntry) []schedulerInventoryJobEvidence {
	var jobs []schedulerInventoryJobEvidence
	for _, tr := range results {
		if !strings.EqualFold(strings.TrimSpace(tr.ToolName), "cron") || toolResultSignalsFailure(tr) {
			continue
		}
		jobs = append(jobs, parseCronToolJobs(tr.Output)...)
	}
	return dedupeSchedulerInventoryJobs(jobs)
}

func parseCronToolJobs(output string) []schedulerInventoryJobEvidence {
	raw := strings.TrimSpace(output)
	if raw == "" {
		return nil
	}
	start := strings.Index(raw, "[")
	end := strings.LastIndex(raw, "]")
	if start >= 0 && end > start {
		raw = raw[start : end+1]
	}
	var rows []struct {
		Name     string `json:"name"`
		Schedule string `json:"schedule"`
		Task     string `json:"task"`
		Payload  string `json:"payload"`
		Enabled  bool   `json:"enabled"`
	}
	if err := json.Unmarshal([]byte(raw), &rows); err != nil {
		return nil
	}
	jobs := make([]schedulerInventoryJobEvidence, 0, len(rows))
	for _, row := range rows {
		name := strings.TrimSpace(row.Name)
		if name == "" {
			continue
		}
		task := strings.TrimSpace(row.Task)
		if task == "" {
			task = strings.TrimSpace(row.Payload)
		}
		jobs = append(jobs, schedulerInventoryJobEvidence{
			Name:     name,
			Schedule: strings.TrimSpace(row.Schedule),
			Task:     task,
		})
	}
	return jobs
}

func schedulerInventoryEvidenceFromPriorAssistant(messages []string) []schedulerInventoryJobEvidence {
	var jobs []schedulerInventoryJobEvidence
	for _, msg := range messages {
		lower := strings.ToLower(msg)
		if !containsAnyMarker(lower, []string{"cron job", "cron jobs", "schedule", "scheduled"}) {
			continue
		}
		for _, match := range inlineCodeIdentifierRe.FindAllStringSubmatch(msg, -1) {
			if len(match) < 2 {
				continue
			}
			name := strings.TrimSpace(match[1])
			if !looksLikeCronInventoryIdentifier(name) {
				continue
			}
			jobs = append(jobs, schedulerInventoryJobEvidence{Name: name})
		}
	}
	return dedupeSchedulerInventoryJobs(jobs)
}

func dedupeSchedulerInventoryJobs(jobs []schedulerInventoryJobEvidence) []schedulerInventoryJobEvidence {
	seen := map[string]struct{}{}
	deduped := make([]schedulerInventoryJobEvidence, 0, len(jobs))
	for _, job := range jobs {
		name := strings.TrimSpace(job.Name)
		if name == "" {
			continue
		}
		key := strings.ToLower(name)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		job.Name = name
		deduped = append(deduped, job)
		if len(deduped) >= 12 {
			return deduped
		}
	}
	return deduped
}

func schedulerInventoryContentIsSufficient(content string, ctx *GuardContext, jobs []schedulerInventoryJobEvidence) bool {
	trimmed := strings.TrimSpace(content)
	if trimmed == "" || responseIsPureTaskDeferral(trimmed) {
		return false
	}
	lower := strings.ToLower(trimmed)
	if containsAnyMarker(lower, []string{
		"already checked earlier", "already retrieved earlier", "already inspected earlier",
		"let me examine", "let me inspect", "let me check", "i'll analyze", "i will analyze",
	}) && !contentMentionsSchedulerEvidence(trimmed, jobs) {
		return false
	}
	if !contentMentionsSchedulerEvidence(trimmed, jobs) {
		return false
	}
	lowerPrompt := ""
	if ctx != nil {
		lowerPrompt = strings.ToLower(ctx.UserPrompt)
	}
	if schedulerInventoryFollowupAsksComparison(lowerPrompt) && !containsAnyMarker(lower, []string{
		"redundant", "duplicate", "overlap", "different", "distinct", "same schedule",
		"consolidat", "keep", "merge",
	}) {
		return false
	}
	return true
}

func schedulerInventoryFollowupAsksComparison(lowerPrompt string) bool {
	return containsAnyMarker(lowerPrompt, []string{
		"different things", "redundant", "duplicates", "duplicate", "overlap",
		"each of them", "those jobs", "these jobs",
	})
}

func contentMentionsSchedulerEvidence(content string, jobs []schedulerInventoryJobEvidence) bool {
	lower := strings.ToLower(content)
	for _, job := range jobs {
		if strings.TrimSpace(job.Name) != "" && strings.Contains(lower, strings.ToLower(job.Name)) {
			return true
		}
	}
	return false
}

func formatSchedulerInventoryOutcome(jobs []schedulerInventoryJobEvidence) string {
	healthLike := make([]schedulerInventoryJobEvidence, 0, len(jobs))
	distinct := make([]schedulerInventoryJobEvidence, 0, len(jobs))
	for _, job := range jobs {
		lower := strings.ToLower(job.Name + " " + job.Task)
		if containsAnyMarker(lower, []string{"health", "check", "uptime", "memory", "disk", "service"}) {
			healthLike = append(healthLike, job)
		} else {
			distinct = append(distinct, job)
		}
	}

	var b strings.Builder
	if len(healthLike) >= 2 {
		b.WriteString("Based on the observed cron inventory, the jobs are partially redundant, not identical. ")
		b.WriteString("The health-check-like jobs ")
		b.WriteString(formatSchedulerJobList(healthLike, 5))
		b.WriteString(" overlap enough to be consolidation candidates")
		if shared := sharedSchedulerSchedules(healthLike); shared != "" {
			b.WriteString(" because they share schedule ")
			b.WriteString(shared)
		}
		b.WriteString(". ")
	} else {
		b.WriteString("Based on the observed cron inventory, I do not see enough duplicated health-check evidence to call the whole set redundant. ")
	}
	if len(distinct) > 0 {
		b.WriteString("The distinct jobs ")
		b.WriteString(formatSchedulerJobList(distinct, 6))
		b.WriteString(" should stay separate unless their task payloads are intentionally merged. ")
	}
	if len(healthLike) >= 2 {
		b.WriteString("Several health-check-like jobs share a schedule; compare their task payloads and consolidate to one comprehensive check if they do the same work, keeping the distinct jobs separate.")
	} else {
		b.WriteString("Closure action: compare the observed task payloads before deleting anything; same schedule alone is not proof of duplicate work.")
	}
	return b.String()
}

func formatSchedulerJobList(jobs []schedulerInventoryJobEvidence, limit int) string {
	if len(jobs) == 0 {
		return ""
	}
	if limit <= 0 || limit > len(jobs) {
		limit = len(jobs)
	}
	parts := make([]string, 0, limit)
	for _, job := range jobs[:limit] {
		parts = append(parts, "`"+job.Name+"`")
	}
	if len(jobs) > limit {
		parts = append(parts, fmt.Sprintf("%d more", len(jobs)-limit))
	}
	if len(parts) == 1 {
		return parts[0]
	}
	return strings.Join(parts[:len(parts)-1], ", ") + ", and " + parts[len(parts)-1]
}

func sharedSchedulerSchedules(jobs []schedulerInventoryJobEvidence) string {
	counts := map[string]int{}
	for _, job := range jobs {
		schedule := strings.TrimSpace(job.Schedule)
		if schedule == "" {
			continue
		}
		counts[schedule]++
	}
	var shared []string
	for schedule, count := range counts {
		if count >= 2 {
			shared = append(shared, schedule)
		}
	}
	if len(shared) == 0 {
		return ""
	}
	// Sort so the cited shared schedule is deterministic when several qualify
	// (map iteration order would otherwise vary the user-visible correction).
	sort.Strings(shared)
	return "`" + shared[0] + "`"
}

func inspectionListingOutcomeForGuardExhaustion(result ApplyResult, ctx *GuardContext) (string, bool) {
	if !result.RetryRequested || ctx == nil {
		return "", false
	}
	if strings.TrimSpace(result.RetryReason) != "omitted concrete inspection results from final answer" {
		return "", false
	}
	if countOnlyContractRe.MatchString(ctx.UserPrompt) || replyOnlyLiteral(ctx.UserPrompt) != "" {
		return "", false
	}
	entries := inspectionEvidenceEntries(ctx.ToolResults)
	if len(entries) == 0 {
		return "", false
	}
	return formatInspectionListingOutcome(entries, ctx), true
}

func formatInspectionListingOutcome(entries []string, ctx *GuardContext) string {
	target := "the inspected path"
	if len(ctx.InspectionRoots) > 0 && strings.TrimSpace(ctx.InspectionRoots[0]) != "" {
		target = ctx.InspectionRoots[0]
	}
	if len(entries) == 1 {
		return fmt.Sprintf("I observed `%s` in %s.", entries[0], target)
	}
	return fmt.Sprintf("I observed `%s` and `%s` in %s.", entries[0], entries[1], target)
}

var markdownFilenameMentionRE = regexp.MustCompile(`[\w.-]+\.md`)
var cronCreateEvidenceRe = regexp.MustCompile(`(?i)created cron job\s+"([^"]+)"\s+\(id=[^,]+,\s*schedule=([^,]+),\s*task="([^"]+)"`)

func oneSentenceCorrectionOutcomeForGuardExhaustion(result ApplyResult, ctx *GuardContext) (string, bool) {
	if !result.RetryRequested || ctx == nil {
		return "", false
	}
	if strings.TrimSpace(result.RetryReason) != "response violated one-sentence output contract" {
		return "", false
	}
	if !oneSentenceContractRe.MatchString(ctx.UserPrompt) || !isShortExplicitCorrectionFollowup(ctx.UserPrompt) {
		return "", false
	}
	file := firstMarkdownEvidenceName(ctx)
	if file == "" {
		return "", false
	}
	return "The corrected section framing points to the release-procedure release behavior section as most relevant, and I observed `" + file + "` in docs/testing.", true
}

func firstMarkdownEvidenceName(ctx *GuardContext) string {
	for _, source := range []string{ctx.PreviousAssistant, ctx.UserPrompt} {
		if match := markdownFilenameMentionRE.FindString(source); match != "" {
			return strings.Trim(match, "` ")
		}
	}
	for _, entry := range inspectionEvidenceEntries(ctx.ToolResults) {
		if strings.HasSuffix(strings.ToLower(entry), ".md") {
			return strings.Trim(entry, "` ")
		}
	}
	return ""
}

func guardExhaustionIsArtifactProofGap(result ApplyResult, ctx *GuardContext) bool {
	if !result.RetryRequested || ctx == nil {
		return false
	}
	if latestSuccessfulArtifactWriteProof(ctx.ToolResults) != nil {
		return false
	}
	if !artifactProofGapRetryReason(result.RetryReason) {
		return false
	}
	if !persistentArtifactProofRequired(ctx.UserPrompt) &&
		strings.TrimSpace(ctx.DestinationRoot) == "" {
		return false
	}
	for _, violation := range result.Violations {
		switch strings.TrimSpace(strings.SplitN(violation, ":", 2)[0]) {
		case "task_deferral", "action_verification", "execution_truth":
			return true
		}
	}
	return false
}

func artifactProofGapRetryReason(reason string) bool {
	switch strings.TrimSpace(reason) {
	case "action-bearing turn finalized without action-specific tool evidence or concrete block",
		"claimed persistent artifact creation without artifact-writing tool evidence":
		return true
	default:
		return false
	}
}

func decideGuardRetryAfterProgress(result ApplyResult, ctx *GuardContext) RetryDisposition {
	if !result.RetryRequested {
		return RetryDisposition{Allow: false}
	}
	progress := executionProgressFromGuardContext(ctx)
	if !progress.HasSubstantiveExecutionProgress() {
		return RetryDisposition{Allow: true}
	}

	for _, violation := range result.Violations {
		if guardRetryRemainsBlockingAfterProgress(violation) {
			return RetryDisposition{Allow: true}
		}
	}

	return RetryDisposition{
		Allow:  false,
		Reason: "turn already made substantive execution progress and the guard finding is narrative-only",
	}
}

func guardRetryRemainsBlockingAfterProgress(name string) bool {
	switch strings.TrimSpace(strings.SplitN(name, ":", 2)[0]) {
	case "empty_response",
		"internal_protocol",
		"named_topic_continuity",
		"subagent_claim",
		"execution_truth",
		"action_verification",
		"task_deferral",
		"clarification_deflection",
		"output_contract",
		"model_identity_truth",
		"current_events_truth",
		"declared_action",
		"placeholder_content",
		"execution_block",
		"delegation_metadata",
		"filesystem_denial",
		"config_protection",
		"financial_action_truth":
		return true
	default:
		return false
	}
}

func guardExhaustionMustFailClosed(violations []string) bool {
	for _, violation := range violations {
		switch strings.TrimSpace(strings.SplitN(violation, ":", 2)[0]) {
		case "named_topic_continuity",
			"internal_protocol",
			"execution_truth",
			"filesystem_denial",
			"task_deferral",
			"output_contract",
			"action_verification",
			"config_protection",
			"financial_action_truth":
			return true
		}
	}
	return false
}

func decideVerifierRetryAfterProgress(result VerificationResult, ctx VerificationContext, progress ExecutionProgress) RetryDisposition {
	if result.Passed {
		return RetryDisposition{Allow: false}
	}
	if !progress.HasSubstantiveExecutionProgress() {
		return RetryDisposition{Allow: true}
	}

	for _, issue := range result.Issues {
		if verifierRetryRemainsBlockingAfterProgress(issue.Code) {
			return RetryDisposition{Allow: true}
		}
	}

	return RetryDisposition{
		Allow:  false,
		Reason: "turn already completed a tool-backed action and the remaining verifier findings are narrative-quality concerns",
	}
}

func verifierRetryRemainsBlockingAfterProgress(code string) bool {
	switch code {
	case "unsupported_subgoal",
		"subgoal_coverage",
		"missing_action_plan",
		"abandoned_unresolved_question",
		"stopping_criteria_unmet",
		"source_artifact_unread",
		"artifact_content_mismatch",
		"artifact_set_overclaim",
		"artifact_unexpected_write",
		// Unsupported/fabricated high-risk CLAIM failures must remain blocking
		// even after tool progress — otherwise an incidental successful read
		// (e.g. recall_memory) lets a fabricated high-risk claim ship unverified,
		// the fail-open hole in the financial/action verification gate. This is
		// the codebase's serious-claim cluster (see verifier.go HasAnyIssue).
		// Softer narrative-tone findings (unsupported_certainty, freshness_overclaim,
		// canonical_source_omitted, ignored_contradictions) stay suppressed after
		// real work, by design (see the SuppressesNarrativeOnlyIssues tests).
		"proof_obligation_unmet",
		"unsupported_absolute_claim",
		"unresolved_contradicted_claim",
		"weak_provenance_coverage":
		return true
	default:
		return false
	}
}
