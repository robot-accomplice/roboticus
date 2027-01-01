package tools

import (
	"context"
	"strings"
	"testing"
	"time"

	"roboticus/internal/browser"
)

type stubLinkGraphBrowser struct {
	entries []browser.LinkGraphEntry
}

func (s *stubLinkGraphBrowser) Start() error { return nil }
func (s *stubLinkGraphBrowser) Execute(_ context.Context, _ *browser.BrowserAction) browser.ActionResult {
	return browser.ActionResult{Success: true}
}
func (s *stubLinkGraphBrowser) CurrentRefs() []string { return nil }
func (s *stubLinkGraphBrowser) CurrentURL() string    { return "" }
func (s *stubLinkGraphBrowser) QueryLinkGraph(origin, query string, limit int) []browser.LinkGraphEntry {
	var out []browser.LinkGraphEntry
	for _, e := range s.entries {
		if origin != "" && !strings.Contains(strings.ToLower(e.Origin), strings.ToLower(origin)) {
			continue
		}
		if query != "" && !strings.Contains(strings.ToLower(e.URL+e.Title), strings.ToLower(query)) {
			continue
		}
		out = append(out, e)
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out
}

func TestBrowserLinkGraphTool_QueriesAndTaintsTurn(t *testing.T) {
	tool := &BrowserLinkGraphTool{}
	if tool.Risk() != RiskSafe {
		t.Fatalf("expected RiskSafe, got %v", tool.Risk())
	}
	if OperationClassForName(tool.Name()) != OperationWebRead {
		t.Fatalf("expected OperationWebRead, got %v", OperationClassForName(tool.Name()))
	}
	if !TaintsTurn(tool.Name()) {
		t.Fatal("browser_link_graph returns web page titles and must taint the turn")
	}

	// Nil browser degrades cleanly.
	nilRes, err := tool.Execute(context.Background(), `{}`, &Context{})
	if err != nil || !strings.Contains(nilRes.Output, "not enabled") {
		t.Fatalf("unexpected nil-browser output: res=%+v err=%v", nilRes, err)
	}

	stub := &stubLinkGraphBrowser{
		entries: []browser.LinkGraphEntry{
			{URL: "https://example.com/docs", Title: "API Docs", Origin: "https://example.com", Visited: true, ObservedAt: time.Now()},
			{URL: "https://example.com/pricing", Title: "Pricing", Origin: "https://example.com", Visited: false, ObservedAt: time.Now()},
		},
	}
	res, err := tool.Execute(context.Background(), `{"origin":"example.com","query":"docs"}`, &Context{Browser: stub})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if !res.OutsideAuthor {
		t.Fatal("expected OutsideAuthor=true on browser_link_graph result")
	}
	if !strings.Contains(res.Output, "[visited] API Docs") || strings.Contains(res.Output, "Pricing") {
		t.Fatalf("unexpected filtered output:\n%s", res.Output)
	}
}
