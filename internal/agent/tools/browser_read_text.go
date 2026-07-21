// Code organization: the page's PROSE reader, split from browser_native.go (~500-line cap).
package tools

import (
	"context"
	"encoding/json"

	"roboticus/internal/browser"
)

// BrowserReadTextTool answers "what does this page SAY".
//
// It exists because browser_read_page answers a different question -- "what can I act on" -- and used
// to answer both. Measured on a real recorded read (example-target.test listing detail, 17,854 chars): 6,566 (36%)
// was page prose the model waded through before its first ref. Every actuation read paid for narrative
// it was not going to act on.
//
// So the map lost its prose and the prose got its own tool. An agent that must ingest and reason about
// page content -- summarize an article, extract a listing's requirements, answer a question about a page --
// asks for it deliberately, once, instead of every read carrying it forever.
type BrowserReadTextTool struct{}

func (t *BrowserReadTextTool) Name() string { return "browser_read_text" }
func (t *BrowserReadTextTool) Description() string {
	return "Read the visible TEXT of the current page in the managed browser (its content, as a person would read it) plus its url and title. Use this when you need to UNDERSTAND or REASON ABOUT what a page says: summarize it, extract facts from it, answer a question about it, or read a description before deciding. It returns NO element refs and cannot be acted on. To find out what you can click or type into, call browser_read_page, which returns the page's actionable element map."
}
func (t *BrowserReadTextTool) Risk() RiskLevel { return RiskSafe }
func (t *BrowserReadTextTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{},"required":[]}`)
}

func (t *BrowserReadTextTool) Execute(ctx context.Context, params string, tctx *Context) (*Result, error) {
	res, early := runBrowserAction(ctx, tctx, &browser.BrowserAction{Kind: browser.ActionReadText})
	if early != nil {
		return early, nil
	}
	out, meta, _ := scrubBrowserData(res.Data)
	return &Result{Output: out, Metadata: meta, Source: "builtin"}, nil
}
