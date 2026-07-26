package tools

import "testing"

func TestWebSourceFingerprint_CollapsesURLVariants(t *testing.T) {
	base, ok := WebSourceFingerprint("http_fetch", `{"url":"https://www.meteoswiss.admin.ch/springfield.html"}`)
	if !ok || base == "" {
		t.Fatalf("expected a fingerprint for a web-read URL, got %q ok=%v", base, ok)
	}
	variants := []string{
		`{"url":"https://www.meteoswiss.admin.ch/springfield.html/"}`,    // trailing slash
		`{"url":"https://www.meteoswiss.admin.ch/springfield.html#now"}`, // fragment
		`{"url":"https://www.MeteoSwiss.admin.ch/springfield.html"}`,     // host case
	}
	for _, v := range variants {
		got, ok := WebSourceFingerprint("http_fetch", v)
		if !ok {
			t.Fatalf("variant %s: expected ok", v)
		}
		if got != base {
			t.Errorf("variant %s collapsed to %q, want %q", v, got, base)
		}
	}
}

func TestWebSourceFingerprint_NonWebToolReturnsFalse(t *testing.T) {
	if got, ok := WebSourceFingerprint("read_file", `{"path":"/tmp/x"}`); ok {
		t.Fatalf("read_file is not a web-read tool, got %q ok=true", got)
	}
}

func TestWebSourceFingerprint_BrowserAndSearch(t *testing.T) {
	if _, ok := WebSourceFingerprint("browser_navigate", `{"url":"https://example.com"}`); !ok {
		t.Error("browser_navigate with a url should produce a fingerprint")
	}
	// web_search carries a query, not a URL; it must still fingerprint so a
	// repeated dead-end search is recognizable.
	q, ok := WebSourceFingerprint("web_search", `{"query":"springfield weather"}`)
	if !ok || q == "" {
		t.Errorf("web_search query should fingerprint, got %q ok=%v", q, ok)
	}
}

func TestWebSourceFingerprint_EmptyArgs(t *testing.T) {
	if _, ok := WebSourceFingerprint("http_fetch", ``); ok {
		t.Error("empty args must not fingerprint")
	}
	if _, ok := WebSourceFingerprint("http_fetch", `{}`); ok {
		t.Error("args with no url/query must not fingerprint")
	}
}

func TestIsPermanentWebFailure_HTTPClientErrorsArePermanent(t *testing.T) {
	// A 404 comes back as a SUCCESSFUL tool result with the status line in the
	// output body — the failure lives in the output, not the status column.
	perm := []string{
		"Source URL: https://x/y\nHTTP 404 Not Found\n\n<html>",
		"HTTP 410 Gone",
		"HTTP 403 Forbidden",
		"HTTP 401 Unauthorized",
	}
	for _, out := range perm {
		if !IsPermanentWebFailure("success", out) {
			t.Errorf("output %q should be a permanent web failure", out)
		}
	}
}

func TestIsPermanentWebFailure_DNSAndPolicyArePermanent(t *testing.T) {
	cases := []string{
		"error: fetch failed: dial tcp: lookup nope.invalid: no such host",
		"error: fetching from private or reserved addresses is not allowed",
	}
	for _, out := range cases {
		if !IsPermanentWebFailure("error", out) {
			t.Errorf("output %q should be a permanent web failure", out)
		}
	}
}

func TestIsPermanentWebFailure_BrowserRenderedPageTitle404IsPermanent(t *testing.T) {
	// The playwright MCP browser records a 404 as a SUCCESSFUL navigation whose
	// 404 lives only in the rendered page title, not an HTTP status line.
	cases := []string{
		"### Ran Playwright code\n```js\nawait page.goto('https://x/springfield.html');\n```\n### Page\n- Page URL: https://x/springfield.html\n- Page Title: 404 Error - Page Not Found\n- Console: 2 err",
		"### Page\n- Page Title: Page Not Found\n- Console: 1 err",
	}
	for _, out := range cases {
		if !IsPermanentWebFailure("success", out) {
			t.Errorf("browser-rendered 404 page title should be a permanent failure: %q", out)
		}
	}
}

func TestIsPermanentWebFailure_PageBodyMentioning404IsNotPermanent(t *testing.T) {
	// A real, reachable page whose CONTENT discusses 404s (but whose title is a
	// normal title) must NOT be blocked — only the title line is authoritative.
	out := "### Page\n- Page URL: https://blog/http-status-codes\n- Page Title: Understanding HTTP Status Codes\n\nA 404 error means the page was not found on the server..."
	if IsPermanentWebFailure("success", out) {
		t.Error("a reachable page that merely discusses 404 in its body must not be blocked")
	}
}

func TestIsPermanentWebFailure_TransientAreNotPermanent(t *testing.T) {
	transient := []struct{ status, output string }{
		{"error", "error: fetch failed: context deadline exceeded"},
		{"error", "error: fetch failed: connection refused"},
		{"success", "HTTP 503 Service Unavailable"},
		{"success", "HTTP 502 Bad Gateway"},
		{"success", "HTTP 429 Too Many Requests"},
	}
	for _, c := range transient {
		if IsPermanentWebFailure(c.status, c.output) {
			t.Errorf("status=%q output=%q must NOT be permanent (retry may succeed)", c.status, c.output)
		}
	}
}

func TestIsPermanentWebFailure_SuccessAndUnknownAreNotPermanent(t *testing.T) {
	if IsPermanentWebFailure("success", "Source URL: https://x\nHTTP 200 OK\n\nhello") {
		t.Error("a clean 200 must not be a failure")
	}
	if IsPermanentWebFailure("error", "error: something inscrutable happened") {
		t.Error("an unclassifiable error must default to NOT permanent (avoid over-blocking)")
	}
}
