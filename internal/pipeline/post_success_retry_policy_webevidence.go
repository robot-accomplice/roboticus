// Code organization: part of package pipeline, split from post_success_retry_policy.go (~500-line cap).
package pipeline

import (
	"strings"
	"unicode"
	"unicode/utf8"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/textutil"
)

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
		// A structured browser reader returns its whole result as one line of JSON (an
		// accessibility tree: url, title, and an elements array of ref/role/tag). That is machine
		// structure, not something a person reads as an answer, and the line-oriented hygiene
		// above cannot see it: every filter there names a known TEXT artifact, so a single-line
		// payload matches none of them. It was surfaced intact as a turn's final answer,
		// displacing the correct model response (#387).
		//
		// Scoped to these tools deliberately. A fetcher (ghola, http_fetch) returns a response
		// BODY, and a small JSON body often IS the answer the user asked for - a price, a rate -
		// which the projector is meant to surface and a test pins.
		//
		// Dropping the summary here leaves NOTHING: parseWebReadEvidence is key/value oriented and
		// reads no url or title out of a JSON envelope, so this evidence stops qualifying and the
		// projection declines. That is the repair rather than a shortfall. This path only ever
		// REPLACES the model's answer, so a projector that refuses to speak leaves the model's own
		// correct words standing, which is the outcome the user should have had.
		if isStructuredBrowserReader(evidence.ToolName) && isSerializedPayloadLine(evidence.Summary) {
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
		if containsHTMLMarkup(line) {
			line = strings.TrimSpace(stripHTML(line))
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

// isSerializedPayloadLine reports whether a candidate evidence line is a machine-serialized
// structure rather than something a person would read as an answer.
//
// It tests SHAPE, not content: a complete JSON object or array. That is deliberately narrow. Prose
// that merely mentions a brace ("the config uses {} for an empty object") does not start and end as
// one, and a bare scalar like `42` is valid JSON but is not bracketed, so genuine evidence still
// surfaces. Anything caught here is dropped and the scan falls through to the next line; if nothing
// readable remains the projector returns no summary at all, which fails closed. Delivering nothing
// is strictly better than delivering protocol markup as the user's answer.
func isSerializedPayloadLine(line string) bool {
	// Shape, not validity, and judged from the first MEANINGFUL byte.
	//
	// Requiring parseable JSON was the obvious rule and it is wrong here: output reaching this
	// path is frequently truncated, and the payload that actually shipped as a user's answer
	// ended mid-token (`..."tag":"but...`), so json.Valid rejected it and the leak survived.
	// Judging the opening byte after strings.TrimSpace is also not enough: TrimSpace cannot trim
	// an INVALID UTF-8 byte (it decodes to RuneError, which is not a space), so a single stray
	// 0xA0 ahead of the brace hid the payload again - found by fuzzing, not by review. Skip
	// leading whitespace, control and non-decodable bytes, then judge what actually opens the
	// content: prose a person would read does not begin with a brace or a bracket.
	for _, r := range line {
		if r == utf8.RuneError || unicode.IsSpace(r) || unicode.IsControl(r) {
			continue
		}
		return r == '{' || r == '['
	}
	return false
}

// isStructuredBrowserReader reports whether a web-read tool returns a machine-structured envelope
// rather than page text. The native browser readers share the browser_ prefix and all return the
// same JSON result shape; a fetcher returns the response body itself.
func isStructuredBrowserReader(toolName string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(toolName)), "browser_")
}
