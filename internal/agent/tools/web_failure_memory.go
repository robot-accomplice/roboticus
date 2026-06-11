package tools

import "strings"

// WebSourceFingerprint returns a normalized, dedup-stable identity for the
// source a web-read tool call targets (the URL, or the search query when the
// tool searches rather than fetches). It returns ("", false) for any tool that
// is not a web-read operation or whose arguments carry no source.
//
// Normalization collapses trivial variations that would otherwise evade
// cross-turn failure recognition: host case, trailing slash, and URL fragment.
// firstSemanticResource already lower-cases and trims the extracted value.
func WebSourceFingerprint(toolName, rawArgs string) (string, bool) {
	if OperationClassForName(toolName) != OperationWebRead {
		return "", false
	}
	raw := firstSemanticResource(rawArgs, "url", "uri", "query", "q", "search")
	if raw == "" {
		return "", false
	}
	raw = strings.SplitN(raw, "#", 2)[0] // drop fragment
	// Strip surrounding whitespace and trailing slashes to convergence: trimming
	// a trailing slash can expose a trailing space (and vice versa), so a single
	// pass leaves trivial variants like "x /" and "x" with different identities,
	// which would let a looping model evade cross-turn suppression.
	for {
		before := raw
		raw = strings.TrimRight(strings.TrimSpace(raw), "/")
		if raw == before {
			break
		}
	}
	if raw == "" {
		return "", false
	}
	return raw, true
}

// IsPermanentWebFailure reports whether a recorded web-read execution failed in
// a way that re-attempting the identical source is futile (so the agent should
// not loop on it across turns). It is deliberately conservative: anything that
// might succeed on retry (timeouts, 5xx, rate limits, network blips) and any
// unclassifiable error returns false, so we never block a source that could
// still work.
//
// The signal lives in the OUTPUT, not the status column: an HTTP 404 is returned
// by the fetch tool as a *successful* result whose body carries the status line.
// Only genuine transport failures (DNS/SSRF/network) land with status "error".
func IsPermanentWebFailure(status, output string) bool {
	lo := strings.ToLower(output)

	// Permanent HTTP client errors. 408 (timeout) and 429 (rate limit) are
	// intentionally excluded — those are transient. 5xx are server-side and
	// may recover.
	for _, marker := range []string{
		"http 400", "http 401", "http 403", "http 404", "http 405", "http 410",
		"400 bad request", "401 unauthorized", "403 forbidden",
		"404 not found", "405 method not allowed", "410 gone",
	} {
		if strings.Contains(lo, marker) {
			return true
		}
	}

	// DNS / SSRF / scheme-policy failures arrive as status "error". The host is
	// unreachable or forbidden, so re-attempting the same URL cannot succeed.
	if status == "error" || status == "blocked" {
		for _, marker := range []string{
			"no such host",
			"could not resolve",
			"name or service not known",
			"server misbehaving",
			"private or reserved addresses",
			"only http and https",
		} {
			if strings.Contains(lo, marker) {
				return true
			}
		}
	}

	// Browser navigation (e.g. the playwright MCP tool) records a 404 as a
	// SUCCESSFUL navigation whose only failure signal is the rendered page title
	// ("Page Title: 404 Error - Page Not Found"). Scope the check to the title
	// line so a reachable page that merely discusses 404s in its body is not
	// blocked.
	return browserPageTitleIndicatesNotFound(lo)
}

func browserPageTitleIndicatesNotFound(lowerOutput string) bool {
	for _, line := range strings.Split(lowerOutput, "\n") {
		title, ok := pageTitleFromLine(line)
		if !ok {
			continue
		}
		if strings.Contains(title, "404") || strings.Contains(title, "page not found") {
			return true
		}
	}
	return false
}

func pageTitleFromLine(lowerLine string) (string, bool) {
	trimmed := strings.TrimSpace(strings.TrimLeft(lowerLine, "-*# \t"))
	const marker = "page title:"
	if !strings.HasPrefix(trimmed, marker) {
		return "", false
	}
	return strings.TrimSpace(trimmed[len(marker):]), true
}
