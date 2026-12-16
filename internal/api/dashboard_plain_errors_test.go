package api

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"
)

// plainErrorRule is one row of the dashboard's PLAIN_ERRORS table.
type plainErrorRule struct {
	re      *regexp.Regexp
	summary string
}

var plainErrorRow = regexp.MustCompile(`^\s*\[/(.+)/i, '([^']+)'\],?\s*$`)

// dashboardPlainErrors reads the PLAIN_ERRORS table out of the served page and compiles each
// pattern as a Go regexp. The patterns use only syntax that JavaScript and RE2 read the same
// way, so the Go match is the browser match.
func dashboardPlainErrors(t *testing.T) []plainErrorRule {
	t.Helper()
	content := dashboardSource(t)
	start := strings.Index(content, "var PLAIN_ERRORS = [")
	if start < 0 {
		t.Fatal("PLAIN_ERRORS table not found")
	}
	end := strings.Index(content[start:], "\n  ];")
	if end < 0 {
		t.Fatal("PLAIN_ERRORS table has no end")
	}
	var rules []plainErrorRule
	for _, line := range strings.Split(content[start:start+end], "\n")[1:] {
		m := plainErrorRow.FindStringSubmatch(line)
		if m == nil {
			t.Fatalf("PLAIN_ERRORS row does not parse: %q", line)
		}
		rules = append(rules, plainErrorRule{re: regexp.MustCompile("(?i)" + m[1]), summary: m[2]})
	}
	if len(rules) == 0 {
		t.Fatal("PLAIN_ERRORS table is empty")
	}
	return rules
}

// plainSummary applies the table as plainError does: the first match wins, and text that no
// row matches has no summary.
func plainSummary(rules []plainErrorRule, raw string) string {
	for _, r := range rules {
		if r.re.MatchString(raw) {
			return r.summary
		}
	}
	return ""
}

// The dashboard replaces a raw runtime error with a plain summary. A summary that is wrong
// for the error is worse than the raw text, so these cases use errors that Go produces, not
// strings written to match the patterns.
func TestDashboard_PlainErrorsDescribeRealNetworkFailures(t *testing.T) {
	rules := dashboardPlainErrors(t)

	// A refused connection: listen, take the port, close.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	if err := ln.Close(); err != nil {
		t.Fatal(err)
	}
	_, refused := net.Dial("tcp", addr)
	if refused == nil {
		t.Skip("port was reused before the dial")
	}

	// An HTTP client timeout: the server holds the request past the client deadline.
	block := make(chan struct{})
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { <-block }))
	defer slow.Close()
	defer close(block)
	_, timeout := (&http.Client{Timeout: 50 * time.Millisecond}).Get(slow.URL)

	// An untrusted certificate: the default client does not trust the test server's CA.
	tlsSrv := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer tlsSrv.Close()
	_, untrusted := http.Get(tlsSrv.URL)

	// A context deadline on a dial that never completes is reported by the dial.
	ctx, cancel := context.WithTimeout(context.Background(), time.Nanosecond)
	defer cancel()
	_, dialDeadline := (&net.Dialer{}).DialContext(ctx, "tcp", addr)

	cases := []struct {
		name string
		err  error
		want string
	}{
		{"refused", refused, "could not connect"},
		{"client timeout", timeout, "took too long"},
		{"untrusted certificate", untrusted, "certificate was not accepted"},
		{"dial deadline", dialDeadline, "could not connect"},
	}
	for _, c := range cases {
		if c.err == nil {
			t.Fatalf("%s: no error was produced", c.name)
		}
		if got := plainSummary(rules, c.err.Error()); !strings.Contains(got, c.want) {
			t.Errorf("%s: %q -> %q, want a summary with %q", c.name, c.err.Error(), got, c.want)
		}
	}
}

// Status codes are matched only where the text names them as a status. A port or a count
// that happens to be 401 or 503 must not turn into a credentials or server-fault summary.
func TestDashboard_PlainErrorsNeedStatusContext(t *testing.T) {
	rules := dashboardPlainErrors(t)
	cases := []struct{ raw, want string }{
		{"provider returned status 401: invalid key", "did not accept the credentials"},
		{"HTTP 429 Too Many Requests", "too many requests"},
		{"unexpected status code 503", "internal problem"},
		{"no providers available for chat", "No AI model is available"},
		{"skipped 503 duplicate rows", ""},
		{"loaded 401 entries from cache", ""},
		{"something unusual happened", ""},
	}
	for _, c := range cases {
		got := plainSummary(rules, c.raw)
		if c.want == "" && got != "" {
			t.Errorf("%q -> %q, want no summary (raw text shown as it is)", c.raw, got)
		}
		if c.want != "" && !strings.Contains(got, c.want) {
			t.Errorf("%q -> %q, want a summary with %q", c.raw, got, c.want)
		}
	}
}

// Every place that shows a runtime error goes through errorDetailsHtml, so the raw text stays
// one click away under the summary.
func TestDashboard_ErrorSitesUsePlainSummary(t *testing.T) {
	content := dashboardSource(t)
	for _, raw := range []string{
		"esc(ch.last_error)",
		"esc(String(ch.last_error)",
		"esc(cd.error)",
		"esc(snap.error)",
		"esc(String(snap.error))",
		"esc(snapshot.error)",
		"esc(evaluation.error)",
		"esc(e.message || 'Failed to load')",
	} {
		if strings.Contains(content, raw) {
			t.Errorf("an error is rendered raw with %s; use errorDetailsHtml", raw)
		}
	}
}
