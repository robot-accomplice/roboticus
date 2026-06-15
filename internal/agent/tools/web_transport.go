package tools

import "strings"

// SanitizeWebReadOutput removes HTTP transport headers from a web-read tool's
// output so they never enter the model's context as "source evidence". It is the
// single enforcement point every web-read tool must route its output through: a
// raw response header (Content-Type, Server, Access-Control-*, Strict-Transport-
// Security, ...) is transport metadata, not the content the user asked for, and a
// model fed the raw header block will sometimes template a header verbatim into
// its cited answer — ADV-WEB-TRANSPORT-LEAK. Grounding (the "Source URL:" / "HTTP
// <status>" lines) and the response body are preserved; stripping stops at the
// first body line so source content that happens to read like "Label: value" is
// never removed.
func SanitizeWebReadOutput(output string) string {
	// 1. Drop raw leading HTTP header blocks wholesale (ghola -i, redirect
	//    chains): status line through the blank-line body terminator.
	output = StripLeadingHTTPHeaderBlocks(output)
	// 2. Drop transport-header lines remaining in the leading metadata region
	//    (e.g. http_fetch's templated Content-Type/Content-Length), keeping
	//    grounding lines and stopping at the body.
	lines := strings.Split(output, "\n")
	kept := make([]string, 0, len(lines))
	inBody := false
	for _, line := range lines {
		if inBody {
			kept = append(kept, line)
			continue
		}
		trimmed := strings.TrimSpace(strings.TrimLeft(line, "-*# \t"))
		if trimmed == "" {
			kept = append(kept, line)
			continue
		}
		lower := strings.ToLower(trimmed)
		if WebReadTransportMetadataLine(lower) {
			continue // drop the transport header
		}
		if webReadGroundingLine(lower) {
			kept = append(kept, line) // keep URL / status grounding
			continue
		}
		inBody = true // first real content line: the body follows
		kept = append(kept, line)
	}
	return strings.Join(kept, "\n")
}

// webReadGroundingLine reports whether a line is legitimate web-read grounding
// (the fetched URL or the HTTP status) that should be preserved while transport
// headers around it are stripped.
func webReadGroundingLine(lower string) bool {
	return strings.HasPrefix(lower, "url:") ||
		strings.HasPrefix(lower, "page url:") ||
		strings.HasPrefix(lower, "source url:") ||
		strings.HasPrefix(lower, "status:") ||
		strings.HasPrefix(lower, "http/") ||
		strings.HasPrefix(lower, "http ")
}

// StripLeadingHTTPHeaderBlocks removes contiguous HTTP response-header blocks
// from the start of a web-read tool output: a status line ("HTTP/1.1 200 OK")
// followed by header lines, terminated by the first blank line. Redirect
// chains emit several consecutive blocks (curl/ghola -L -i), so blocks are
// stripped repeatedly.
//
// This is the positional complement to WebReadTransportMetadataLine's
// name-based recognition: inside a header block EVERY line is transport
// metadata — including vendor headers and standard single-token names (Allow,
// Link, Warning) that no name list or header-key grammar can enumerate
// reliably. The 2026-06-10 behavior soak caught exactly that: Cloudflare
// began fronting example.com with an "Allow: GET, HEAD" header, which escaped
// the name-based checks and was projected verbatim as a web-read turn's final
// answer. Body content ("Label: value" source lines) is unaffected because it
// only begins after the blank-line terminator.
func StripLeadingHTTPHeaderBlocks(output string) string {
	rest := output
	for {
		trimmed := strings.TrimLeft(rest, " \t\r\n")
		if !strings.HasPrefix(strings.ToLower(trimmed), "http/") {
			return rest
		}
		lines := strings.SplitAfter(trimmed, "\n")
		consumed := len(lines[0]) // the HTTP/x status line itself
		for _, line := range lines[1:] {
			stripped := strings.TrimSpace(line)
			if stripped == "" {
				// Blank-line terminator: consume it; the body follows.
				consumed += len(line)
				break
			}
			// Some captures run headers straight into the body with no blank
			// separator (observed in real ghola fixtures: a JSON body directly
			// after the CSP header). Stop at the first line that does not read
			// as a header so the body is never swallowed as transport.
			if !WebReadTransportMetadataLine(strings.ToLower(stripped)) {
				break
			}
			consumed += len(line)
		}
		rest = trimmed[consumed:]
	}
}
