// Code organization: part of package pipeline, split from post_success_retry_policy.go (~500-line cap).
package retrypolicy

import (
	"strings"

	agenttools "kopos/internal/agent/tools"
	"kopos/internal/pipeline/guards"
	"kopos/internal/pipeline/turntext"
	"kopos/internal/textutil"
)

type webReadEvidence struct {
	URL      string
	Title    string
	ToolName string
	Summary  string
}

func latestSuccessfulWebReadEvidence(ctx *guards.GuardContext) (webReadEvidence, bool) {
	if ctx == nil {
		return webReadEvidence{}, false
	}
	results := ctx.ToolResults
	for i := len(results) - 1; i >= 0; i-- {
		tr := results[i]
		if agenttools.OperationClassForName(tr.ToolName) != agenttools.OperationWebRead || guards.ToolResultSignalsFailure(tr) {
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
		// A structured browser reader narrates the PAGE, never an answer: read_page emits
		// "url: ... title: ... N interactive elements ... e20 combobox", navigate and click emit
		// "Clicked ref e23 -> now at ...". The line-oriented hygiene above cannot recognise any of
		// that, because every filter there names a known TEXT artifact.
		//
		// Keying on the payload's SHAPE was the first attempt and it was wrong: the same reader has
		// shipped both a JSON envelope and the text form above, so a brace check caught one and let
		// the other straight through, where it again became a turn's final answer (KOP-150 (#387)). The tool is
		// the stable signal; its serialization is not.
		//
		// This is not cosmetic. webReadOutcomeFromEvidence produces a FINAL answer, so a page dump
		// accepted here ENDS the turn: a run that had searched example-target.test and reached a results page was
		// cut off and handed back "From <url>: 132 interactive elements". Dropping the summary leaves
		// only the typed url and title, and where those are absent the projection declines entirely -
		// which is the repair, because this path only ever REPLACES the model's answer, so refusing to
		// speak leaves the model's own words and lets the turn continue.
		//
		// Fetchers (ghola, http_fetch) are untouched: a small JSON body is often the answer itself
		// (a price, a rate), which the projector is meant to surface and a test pins.
		if isStructuredBrowserReader(evidence.ToolName) {
			evidence.Summary = ""
		}
		if webReadEvidenceNeedsValue(ctx) && evidence.Summary == "" {
			continue
		}
		if evidence.URL != "" || evidence.Title != "" || evidence.Summary != "" {
			return evidence, true
		}
	}
	return webReadEvidence{}, false
}

func webReadEvidenceNeedsValue(ctx *guards.GuardContext) bool {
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
		// A bare URL is a link, not evidence content. Treating it as the evidence
		// summary made the grounding guard demand the answer quote a raw URL — which
		// a synthesized sitrep paraphrases away — and made the recovery ship a
		// degenerate `From <url>: <url>` answer over a good 3285-char synthesis
		// (geopolitical_sitrep RCA, 2026-06-17). Fall through to the next line.
		if isBareURLLine(line, lower) {
			continue
		}
		// Machine noise (browser accessibility refs [ref=eN], Playwright echoes,
		// transport status, "Waited for N") is never a usable evidence summary;
		// selecting it once shipped `From <url>: generic [ref=e2]` as the answer.
		// This is the single filter applied at every web-read recovery sink, so the
		// projector itself is clean rather than relying on a downstream re-guard
		// (audit Group C, 2026-06-17).
		if agenttools.ToolOutputLacksReadableContent(line) {
			continue
		}
		line = strings.TrimRight(line, " \t.")
		// Raw HTML must never reach the user: reduce a markup-bearing line to its
		// readable text before it becomes user-facing evidence (clean-web-value
		// rendering). The structured-output path above is unaffected.
		if turntext.ContainsHTMLMarkup(line) {
			line = strings.TrimSpace(turntext.StripHTML(line))
		}
		if !webEvidenceSummaryLineHasValue(line) {
			continue
		}
		if len(line) > 220 {
			line = textutil.TruncateBytes(line, 220) + "..."
		}
		return line
	}
	return ""
}

// isBareURLLine reports whether a line is just a URL (a single token beginning
// with http:// or https://), with no surrounding prose. Such a line is a link,
// not synthesizable evidence content.
func isBareURLLine(line, lower string) bool {
	if !strings.HasPrefix(lower, "http://") && !strings.HasPrefix(lower, "https://") {
		return false
	}
	return len(strings.Fields(line)) == 1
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

// isStructuredBrowserReader reports whether a web-read tool's output describes the PAGE rather than
// saying anything a person would read as an answer.
//
// Every browser tool classified OperationWebRead is structural: navigate, read_page, screenshot,
// snapshot, wait_for, tabs, switch_tab, console_messages, network_requests, get_source. They narrate
// structure ("url: ... title: ... N interactive elements ... e20 combobox") or the framework's own
// action ("Clicked ref e23 -> now at ..."). browser_read_text, which returns the page's visible
// text, is deliberately NOT in that class and so never reaches this path.
func isStructuredBrowserReader(toolName string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(toolName)), "browser_")
}
