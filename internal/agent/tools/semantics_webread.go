// Code organization: part of package tools, split from semantics.go (~500-line cap).

package tools

import (
	"regexp"
	"strings"
)

// browserAccessibilityRefRE matches Playwright accessibility-snapshot element
// refs (e.g. `[ref=e2]`). Such output is a machine accessibility tree, not prose.
var browserAccessibilityRefRE = regexp.MustCompile(`(?i)\[ref=e\d+\]`)

// ToolOutputLacksReadableContent reports whether a tool result is non-prose
// machine noise unsuitable for synthesis into a user-facing answer: HTTP/browser
// transport status, Playwright code/snapshot echoes, accessibility-tree refs, or
// a trivial control echo. Finalization fallbacks must SKIP such output rather
// than dump it verbatim as the turn's answer — the empty-reflect fallback once
// shipped a raw `### Ran Playwright code … [ref=e2]` snapshot as a geopolitical
// sitrep (geopolitical_sitrep RCA, 2026-06-17).
func ToolOutputLacksReadableContent(output string) bool {
	trimmed := strings.TrimSpace(output)
	if trimmed == "" {
		return true
	}
	lower := strings.ToLower(trimmed)
	if strings.HasPrefix(lower, "### ran playwright code") ||
		strings.HasPrefix(lower, "waited for ") {
		return true
	}
	if browserAccessibilityRefRE.MatchString(trimmed) {
		return true
	}
	// A Wikipedia-REST "no-extract" payload means the fetched page returned no prose
	// body — content-less regardless of the JSON envelope's length. Rejecting it here
	// (the kept finalization backstop) replaces the culled checkRawFetchArtifactEcho
	// guard's unique catch of a >200-char no-extract echo shipped as the answer.
	if strings.Contains(lower, `"type":"no-extract"`) ||
		strings.Contains(lower, `"type": "no-extract"`) {
		return true
	}
	// `From <url>: <thin>` echo — a tool-step narration with no synthesized
	// content (e.g. `From https://…/world: Waited for 3`). Bounded body, few
	// words: the absence of synthesis measured by substance.
	if strings.HasPrefix(lower, "from http") && len(trimmed) < 200 {
		body := trimmed
		if idx := strings.Index(body, ": "); idx >= 0 {
			body = strings.TrimSpace(body[idx+2:])
		}
		if len(strings.Fields(body)) < 8 {
			return true
		}
	}
	return WebReadOutputHasOnlyTransportStatus(trimmed)
}

// WebReadOutputHasOnlyTransportStatus reports whether a web-read tool result
// contains only transport metadata such as URL/status lines. Such output proves
// that a request reached an endpoint, but it is not source evidence about the
// user's requested current-info question.
func WebReadOutputHasOnlyTransportStatus(output string) bool {
	sawLine := false
	for _, line := range strings.Split(output, "\n") {
		trimmed := strings.TrimSpace(strings.TrimLeft(line, "-*# \t"))
		if trimmed == "" {
			continue
		}
		sawLine = true
		lower := strings.ToLower(trimmed)
		if strings.HasPrefix(lower, "url:") ||
			strings.HasPrefix(lower, "page url:") ||
			strings.HasPrefix(lower, "source url:") ||
			strings.HasPrefix(lower, "status:") ||
			WebReadTransportMetadataLine(lower) ||
			webReadTransportStatusLine(lower) {
			continue
		}
		return false
	}
	return sawLine
}

// WebReadTransportMetadataLine reports whether a line is HTTP/browser transport
// metadata rather than user-requested source content. Keep this connector-neutral:
// web tools, guards, and recovery paths should all agree on what is not evidence.
func WebReadTransportMetadataLine(lower string) bool {
	key, _, ok := strings.Cut(strings.ToLower(strings.TrimSpace(lower)), ":")
	if !ok {
		return false
	}
	switch strings.TrimSpace(key) {
	case "accept-ch", "accept-ranges", "access-control-allow-credentials",
		"access-control-allow-headers", "access-control-allow-methods",
		"access-control-allow-origin", "access-control-expose-headers", "age",
		"alt-svc", "cache-control", "clear-site-data", "connection",
		"content-encoding", "content-length", "content-security-policy",
		"content-type", "cross-origin-embedder-policy", "cross-origin-opener-policy",
		"cross-origin-resource-policy", "date", "etag", "expires", "last-modified",
		"location", "nel", "permissions-policy", "pragma", "referrer-policy",
		"report-to", "server", "set-cookie", "strict-transport-security",
		"transfer-encoding", "vary", "via", "x-cache", "x-content-type-options",
		"x-frame-options", "x-request-id", "x-xss-protection",
		// Standard single-token response headers: the hyphen-grammar fallback
		// below cannot catch these, and one of them leaking proved costly —
		// Cloudflare fronting example.com added "Allow: GET, HEAD", which
		// escaped both lists and was projected verbatim as the final answer of
		// a web-read turn (caught by the 2026-06-10 behavior soak).
		"allow", "digest", "link", "refresh", "sourcemap", "status",
		"trailer", "upgrade", "warning":
		return true
	default:
		// An allow-list can't enumerate every vendor/standard response header
		// (cf-*, x-*, alternate-protocol, strict-transport-security, fly-*, ...).
		// Recognize HTTP-header grammar generically: a single hyphenated token
		// key is a response header, i.e. transport metadata, not value-bearing
		// source content. Biasing header-shaped lines toward metadata is the
		// safe direction — a raw header must never be templated into a
		// fabricated "Source evidence" answer.
		return looksLikeHTTPHeaderKey(strings.TrimSpace(key))
	}
}

// looksLikeHTTPHeaderKey reports whether key matches HTTP response-header
// grammar: a single hyphenated token of header-name-legal characters
// (lowercase letters, digits, hyphen) with no spaces. key is expected to be
// already lowercased. A non-hyphenated label (e.g. "price") is treated as
// content, so genuine "Label: value" source lines are preserved.
func looksLikeHTTPHeaderKey(key string) bool {
	if key == "" || !strings.Contains(key, "-") {
		return false
	}
	for _, r := range key {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-' {
			return false
		}
	}
	return true
}

func webReadTransportStatusLine(lower string) bool {
	if strings.HasPrefix(lower, "http/") {
		return true
	}
	if strings.HasPrefix(lower, "http ") {
		fields := strings.Fields(lower)
		if len(fields) >= 2 {
			switch fields[1] {
			case "200", "204", "301", "302", "304", "400", "401", "403", "404", "429", "500", "502", "503", "504":
				return true
			}
		}
	}
	if !strings.Contains(lower, "http/1.") &&
		!strings.Contains(lower, "http/2") &&
		!strings.Contains(lower, "http/3") {
		return false
	}
	return strings.Contains(lower, " 200 ") ||
		strings.Contains(lower, " 204 ") ||
		strings.Contains(lower, " 301 ") ||
		strings.Contains(lower, " 302 ") ||
		strings.Contains(lower, " ok") ||
		strings.Contains(lower, " moved") ||
		strings.Contains(lower, " found")
}

// discoveryScaffoldingTools are the framework's own tool-DISCOVERY tools. Their output describes
// what the agent could do, never what it found, so it is never an answer to a user's question.
var discoveryScaffoldingTools = map[string]bool{
	"get_tool_list":        true,
	"request_tools":        true,
	SearchCapabilitiesName: true,
}

// ToolIsDiscoveryScaffolding reports whether a tool's output is framework scaffolding rather than
// evidence about the user's request.
//
// THE DEFECT THIS CLOSES, from a real turn. Asked to review a week of email, the agent called
// get_tool_list three times across four react turns, never called read_inbox despite it appearing
// in the second and third listings, and the answer-synthesis fallback then handed the user the tool
// catalogue itself:
//
//	Available tools (73). Load the ones you need with request_tools:
//	- echo: Echo the input message back as output. Useful for testing.
//	...
//
// The existing filter asks whether output is READABLE, and a tool catalogue is perfectly readable
// prose, so it passed. The question that filter cannot answer is whether the output is an ANSWER.
// That is a property of which tool produced it, not of how the text looks, so this matches on the
// tool's IDENTITY rather than its content: a name check cannot be defeated by a catalogue that
// happens to read well, and does not accidentally suppress a genuine result that happens to
// mention tools.
func ToolIsDiscoveryScaffolding(toolName string) bool {
	return discoveryScaffoldingTools[strings.ToLower(strings.TrimSpace(toolName))]
}
