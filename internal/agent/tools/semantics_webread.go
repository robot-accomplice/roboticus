// Code organization: part of package tools, split from semantics.go (~500-line cap).

package tools

import "strings"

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
