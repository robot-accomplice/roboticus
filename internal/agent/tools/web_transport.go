package tools

import "strings"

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
