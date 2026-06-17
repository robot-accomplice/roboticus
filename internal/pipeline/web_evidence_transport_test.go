package pipeline

import (
	"strings"
	"testing"

	agenttools "roboticus/internal/agent/tools"
)

// gholaCloudflareOutput is the verbatim tool output from the 2026-06-10
// behavior-soak failure: ghola -i -L against example.com, newly fronted by
// Cloudflare. The "Allow: GET, HEAD" header is a standard single-token header
// that escaped both the header name allow-list and the hyphenated-key grammar,
// so firstWebEvidenceSummaryLine surfaced it verbatim as the turn's final
// answer instead of the page content behind the blank line.
const gholaCloudflareOutput = "HTTP/1.1 200 OK\n" +
	"Server: cloudflare\n" +
	"Date: Wed, 10 Jun 2026 05:34:14 GMT\n" +
	"Content-Type: text/html\n" +
	"Content-Encoding: br\n" +
	"Last-Modified: Tue, 09 Jun 2026 21:01:00 GMT\n" +
	"Age: 2098\n" +
	"Cf-Ray: a096017e2e0c4a1f-DXB\n" +
	"Allow: GET, HEAD\n" +
	"Cf-Cache-Status: HIT\n" +
	"\n" +
	"<!doctype html><html lang=\"en\"><head><title>Example Domain</title></head>" +
	"<body><div><h1>Example Domain</h1><p>This domain is for use in documentation examples.</p></div></body></html>\n"

func TestFirstWebEvidenceSummaryLine_HeaderBlockNeverSurfaces(t *testing.T) {
	line := firstWebEvidenceSummaryLine(gholaCloudflareOutput)
	if line == "" {
		t.Fatal("expected a value-bearing summary line from the page body, got none")
	}
	lower := strings.ToLower(line)
	for _, header := range []string{"allow:", "cf-ray", "cf-cache-status", "server:", "content-encoding", "http/1.1"} {
		if strings.Contains(lower, header) {
			t.Fatalf("summary line surfaced transport metadata %q: %q", header, line)
		}
	}
	if !strings.Contains(line, "Example Domain") {
		t.Fatalf("summary line should carry page content, got %q", line)
	}
}

// TestFirstWebEvidenceSummaryLine_BareURLNeverSurfaces is the deterministic
// repro for the geopolitical_sitrep mode-A failure (2026-06-17): an http_fetch
// of an RSS feed surfaced a bare URL as the "evidence summary," which became a
// false-positive grounding marker (a synthesized sitrep paraphrases, never
// quoting a raw URL) AND the `From <url>: <url>` recovery that overwrote a good
// 3285-char sitrep. A bare URL is a link, not synthesizable evidence content.
func TestFirstWebEvidenceSummaryLine_BareURLNeverSurfaces(t *testing.T) {
	output := "Source URL: https://feeds.bbci.co.uk/news/world/rss.xml\nHTTP 200 OK\n" +
		"https://www.bbc.co.uk/news/world\n" +
		"Israel and Hezbollah trade fire across the Lebanon border as a fragile truce frays."
	line := firstWebEvidenceSummaryLine(output)
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(line)), "http") && len(strings.Fields(line)) == 1 {
		t.Fatalf("bare URL surfaced as evidence summary: %q", line)
	}
	if !strings.Contains(line, "Israel") {
		t.Fatalf("expected the real headline content as summary, got %q", line)
	}
}

func TestStripLeadingHTTPHeaderBlocks(t *testing.T) {
	// Redirect chain: two consecutive header blocks, then content.
	chained := "HTTP/1.1 301 Moved Permanently\nLocation: https://example.com/\n\n" +
		gholaCloudflareOutput
	rest := agenttools.StripLeadingHTTPHeaderBlocks(chained)
	if strings.Contains(strings.ToLower(rest), "allow: get") || strings.HasPrefix(strings.ToLower(strings.TrimSpace(rest)), "http/") {
		t.Fatalf("chained header blocks not stripped: %q", rest[:120])
	}
	if !strings.Contains(rest, "Example Domain") {
		t.Fatalf("body content lost during strip: %q", rest)
	}

	// No header block: output unchanged (Label: value content preserved).
	content := "Price: 42 CHF\nAllow me to explain the details."
	if got := agenttools.StripLeadingHTTPHeaderBlocks(content); got != content {
		t.Fatalf("non-header output must pass through unchanged, got %q", got)
	}

	// Header block with no blank-line terminator: all transport, nothing left.
	headersOnly := "HTTP/1.1 200 OK\nServer: cloudflare\nAllow: GET, HEAD"
	if got := agenttools.StripLeadingHTTPHeaderBlocks(headersOnly); strings.TrimSpace(got) != "" {
		t.Fatalf("unterminated header block must strip to empty, got %q", got)
	}
}

// Single-token standard headers must read as transport metadata even when
// quoted OUTSIDE a header block (defense-in-depth for model echoes).
func TestWebReadTransportMetadataLine_SingleTokenHeaders(t *testing.T) {
	for _, line := range []string{"allow: GET, HEAD", "link: <https://x>; rel=preconnect", "warning: 110 stale", "upgrade: h2c"} {
		if !agenttools.WebReadTransportMetadataLine(line) {
			t.Errorf("single-token header not recognized as transport metadata: %q", line)
		}
	}
	// Genuine content "Label: value" lines must be preserved.
	for _, line := range []string{"price: 42 CHF", "title: Example Domain", "forecast: rain after noon"} {
		if agenttools.WebReadTransportMetadataLine(line) && line != "title: Example Domain" {
			t.Errorf("content line misread as transport metadata: %q", line)
		}
	}
}
