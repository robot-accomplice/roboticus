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

// Deterministic fixture for the context-admission bound on http_fetch (KOP-174 (#422)).
//
// WHY A FIXTURE AND NOT A LIVE RUN. The first A/B on this compared two live soak runs against the
// real web and was worthless: the scenario picks its own URLs, so arm A fetched two large news pages
// (65,559 tokens from ONE result, three turns at ~70,500 against an 11,785-token budget, unused=0)
// while arm B's fetch happened to return HTTP 400 and 464 tokens. The scenario passed, but it passed
// a turn where the bound had nothing to bound. Two runs, two different inputs, no controlled variable.
//
// Here both arms face byte-identical payloads and the ONLY variable is the bound.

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

func fetchWithWindow(t *testing.T, page []byte, windowTokens int) string {
	t.Helper()
	tool := &HTTPFetchTool{
		httpClient: &http.Client{Transport: fixtureTransport{body: page}},
		resolver:   publicFixtureResolver{},
	}
	res, err := tool.Execute(context.Background(),
		`{"url":"https://fixture.example/news/world"}`,
		&Context{ContextWindowTokens: windowTokens})
	if err != nil {
		t.Fatalf("fetch (window=%d): %v", windowTokens, err)
	}
	return res.Output
}

// approxTokens mirrors llm.EstimateTokens' chars/4, which is the currency the context budget is
// counted in. Imported arithmetic rather than the package, to keep tools free of an llm dependency.
func approxTokens(s string) int { return len(s) / 4 }

// TestHTTPFetch_BoundIsDenominatedInTokensNotBytes is the controlled A/B.
//
// The measured defect: the cap was `io.LimitReader(resp.Body, 256*1024)`. 262,144 chars / 4 =
// 65,536 tokens. On the 3B that ships, one such result cost 65,559 tokens against an 11,785-token
// budget -- 5.6x the entire budget from a single call, with everything else in the turn (system
// 1,429, tool catalog 1,207, grounding 1,098) comfortably small.
func TestHTTPFetch_BoundIsDenominatedInTokensNotBytes(t *testing.T) {
	page := bigHTMLPage(400 * 1024) // larger than either cap, so both arms are actually bounded

	// ARM A: window unknown (zero) -- the pre-existing behaviour must be preserved exactly, so this
	// change cannot regress a caller that does not supply a window.
	armA := fetchWithWindow(t, page, 0)
	tokensA := approxTokens(armA)
	if tokensA < 60_000 {
		t.Fatalf("arm A produced %d tokens; expected the ~65,536-token 256KB cap. The fixture or the "+
			"fallback path changed, and this test is no longer measuring the defect", tokensA)
	}

	// ARM B: the real floor -- the 16,384-token window the bundled sidecar actually launches with.
	const window = 16384
	armB := fetchWithWindow(t, page, window)
	tokensB := approxTokens(armB)

	if tokensB >= tokensA {
		t.Fatalf("the bound did nothing: arm B (%d tokens) is not smaller than arm A (%d)", tokensB, tokensA)
	}
	// The load-bearing assertion. A single tool result must not exceed the whole window, and in fact
	// must leave room for system, catalog, grounding, history and an answer.
	if tokensB >= window {
		t.Errorf("one fetch still consumes the entire %d-token window (%d tokens): the bound is not "+
			"denominated in the currency it spends", window, tokensB)
	}
	if share := float64(tokensB) / float64(window); share > 0.30 {
		t.Errorf("one fetch takes %.0f%% of the window (%d of %d); a turn must hold several results "+
			"plus system, catalog, grounding and an answer", share*100, tokensB, window)
	}
	t.Logf("arm A (byte cap): %d tokens = %.1fx a %d window", tokensA, float64(tokensA)/float64(window), window)
	t.Logf("arm B (token bound): %d tokens = %.0f%% of the window", tokensB, float64(tokensB)/float64(window)*100)
}

// TestHTTPFetch_BoundScalesWithTheWindow pins that the bound is DERIVED, not a second magic number.
// A fixed replacement constant would pass the test above while reproducing the original defect on
// any host whose window differs from the one it was tuned against.
func TestHTTPFetch_BoundScalesWithTheWindow(t *testing.T) {
	page := bigHTMLPage(400 * 1024)
	small := approxTokens(fetchWithWindow(t, page, 8192))
	large := approxTokens(fetchWithWindow(t, page, 32768))
	if small >= large {
		t.Fatalf("the bound does not scale with the window: 8k window gave %d tokens, 32k gave %d — "+
			"it is a constant wearing a variable's clothes", small, large)
	}
	if ratio := float64(large) / float64(small); ratio < 3.5 || ratio > 4.5 {
		t.Errorf("a 4x window change moved the bound %.2fx; expected ~4x (proportional)", ratio)
	}
}

// TestHTTPFetch_StillReturnsUsableContentWhenBounded guards the OTHER half of the objective. A bound
// that fits the window by returning nothing has traded an overflow for an empty answer, which is the
// failure the persistence path already commits (KOP-177 (#425): 131k tokens retained as a DOCTYPE).
func TestHTTPFetch_StillReturnsUsableContentWhenBounded(t *testing.T) {
	out := fetchWithWindow(t, bigHTMLPage(400*1024), 16384)
	if !strings.Contains(out, "fixture.example") {
		t.Error("the bounded result lost its source URL: provenance must survive a bound")
	}
	if !strings.Contains(out, "Headline") || !strings.Contains(out, "Paragraph") {
		t.Error("the bounded result contains no article text — it kept only boilerplate, which is " +
			"the truncation failure this bound exists to avoid, not a fix for it")
	}
}
