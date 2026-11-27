package tools

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
)

// Deterministic fixtures for http_fetch's admission (KOP-174, KOP-177).
//
// The context budget is enforced centrally, per result, in tokens (agent.BoundToolResultToTokens).
// http_fetch's own job is narrower: do not hand the model markup. A news page is mostly tags and
// attributes, so the model's first bytes were boilerplate and the article sat past any cut
// (KOP-177: 131k tokens retained as a DOCTYPE). The tool extracts text structurally and keeps a
// download ceiling only to bound bandwidth and memory.

// fixtureTransport serves a fixed body without touching the network. httpClientForFetch returns the
// client unmodified when its Transport is not an *http.Transport, so this is the supported seam.
type fixtureTransport struct{ body []byte }

func (f fixtureTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return &http.Response{
		StatusCode: http.StatusOK,
		Status:     "200 OK",
		Body:       io.NopCloser(bytes.NewReader(f.body)),
		Header:     http.Header{"Content-Type": []string{"text/html; charset=utf-8"}},
		Request:    r,
	}, nil
}

// publicFixtureResolver reports a public address so the SSRF guard admits the fixture host. The guard
// itself is untouched and still rejects literal private hosts (see the web SSRF tests).
type publicFixtureResolver struct{}

func (publicFixtureResolver) LookupIPAddr(_ context.Context, _ string) ([]net.IPAddr, error) {
	return []net.IPAddr{{IP: net.ParseIP("93.184.216.34")}}, nil
}

// bigHTMLPage builds a page whose shape matches what actually overflowed: a real news page's markup,
// where the first 150 characters are boilerplate and the substance is far down.
func bigHTMLPage(minBytes int) []byte {
	var b bytes.Buffer
	b.WriteString(`<!DOCTYPE html><html lang="en-GB"><head><meta charSet="utf-8" data-next-head=""/>` +
		`<meta name="viewport" content="width=device-width"/><title>World news</title></head><body>`)
	for i := 0; b.Len() < minBytes; i++ {
		fmt.Fprintf(&b, `<div class="gs-c-promo" data-i="%d"><h3 class="gs-c-promo-heading__title">`+
			`Headline %d about an ongoing situation</h3><p class="gs-c-promo-summary">`+
			`Paragraph %d of reporting with enough words to resemble real article text.</p></div>`, i, i, i)
	}
	b.WriteString(`</body></html>`)
	return b.Bytes()
}

func fetchPage(t *testing.T, page []byte) string {
	t.Helper()
	tool := &HTTPFetchTool{
		httpClient: &http.Client{Transport: fixtureTransport{body: page}},
		resolver:   publicFixtureResolver{},
	}
	res, err := tool.Execute(context.Background(),
		`{"url":"https://fixture.example/news/world"}`, &Context{})
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	return res.Output
}

// TestHTTPFetch_ReturnsTextNotMarkup: the model must receive the article text, not the tags around it.
func TestHTTPFetch_ReturnsTextNotMarkup(t *testing.T) {
	out := fetchPage(t, bigHTMLPage(8*1024))
	for _, markup := range []string{"<div", "<h3", "class=", "<!DOCTYPE", "<meta"} {
		if strings.Contains(out, markup) {
			t.Errorf("output still holds markup %q", markup)
		}
	}
	if !strings.Contains(out, "fixture.example") {
		t.Error("the result lost its source URL: provenance must survive")
	}
	if !strings.Contains(out, "Headline") || !strings.Contains(out, "Paragraph") {
		t.Error("the result holds no article text")
	}
}

// TestHTTPFetch_DownloadCeilingIsFixedNotWindowDerived: the ceiling bounds bandwidth only. The token
// budget is applied centrally, so the tool must not guess a window share of its own.
func TestHTTPFetch_DownloadCeilingIsFixedNotWindowDerived(t *testing.T) {
	page := bigHTMLPage(2 * maxFetchDownloadBytes)
	out := fetchPage(t, page)
	if got, all := strings.Count(out, "Headline"), strings.Count(string(page), "Headline"); got >= all || got == 0 {
		t.Errorf("download was not capped: output has %d of %d headlines", got, all)
	}
}
