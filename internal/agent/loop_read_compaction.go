package agent

import (
	"encoding/json"

	"roboticus/internal/llm"
)

// readPageToolName is the browser read whose results supersede one another.
const readPageToolName = "browser_read_page"

// supersededReadNote replaces the element set of an OLDER browser_read_page result. The page's text
// is kept: the agent may still reason about what it saw ("which listing did I pick?"). Only the refs go,
// and only because they are already dead.
const supersededReadNote = "[elements omitted: a newer browser_read_page superseded this page. Its element refs were invalidated by navigation and can no longer be actuated. The page text above is retained.]"

// compactSupersededReadPages strips the element set out of every browser_read_page result EXCEPT the
// most recent one.
//
// WHY: a read_page result is dominated by its elements, not its text. Measured on example-target.test: the search
// page is 16,862 bytes of which 14,296 (85%) is 127 element records, each carrying an absolute href;
// the listing detail page is 16,523 bytes with 9,637 (58%) in elements. At ~4.2k tokens per read, a
// dozen reads is ~50k tokens -- which is how a 12-turn run blew a 32k context and ended the functional-gate gate
// mid-workflow with "context capacity exceeded".
//
// Dropping OLD elements cannot cost the agent anything, and that is the whole point: refs are
// per-page and navigation clears them (navProvenance.clearReadStamped), so a previous page's refs are
// ALREADY unusable. Keeping them spends ~4k tokens per stale read to carry vocabulary the agent is
// forbidden to use. The live ref set -- the only actionable one -- is the newest read, which is left
// untouched.
//
// This is deliberately narrower than trimming the trail wholesale: the text stays, so nothing the
// agent might reason about is lost. It only stops paying for dead references.
func compactSupersededReadPages(session *Session) {
	msgs := session.Messages()

	newest := -1
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == "tool" && msgs[i].Name == readPageToolName {
			newest = i
			break
		}
	}
	if newest < 0 {
		return
	}

	changed := false
	out := make([]llm.Message, len(msgs))
	copy(out, msgs)
	for i := 0; i < newest; i++ {
		if out[i].Role != "tool" || out[i].Name != readPageToolName {
			continue
		}
		compacted, ok := stripReadPageElements(out[i].Content)
		if !ok {
			continue
		}
		out[i].Content = compacted
		changed = true
	}
	if changed {
		session.SetMessages(out)
	}
}

// stripReadPageElements rewrites one read_page payload without its element set, preserving url,
// title and text. ok=false leaves the message untouched: a payload we cannot parse is one we must
// not mangle, and an already-compacted one has no elements left to drop.
func stripReadPageElements(content string) (string, bool) {
	var env struct {
		Result struct {
			Value struct {
				URL      string            `json:"url"`
				Title    string            `json:"title"`
				Text     string            `json:"text"`
				Elements []json.RawMessage `json:"elements"`
				More     int               `json:"more,omitempty"`
			} `json:"value"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(content), &env); err != nil {
		return "", false
	}
	v := env.Result.Value
	if len(v.Elements) == 0 {
		return "", false // nothing to reclaim (already compacted, or a non-read payload)
	}

	shrunk := map[string]any{
		"result": map[string]any{
			"value": map[string]any{
				"url":              v.URL,
				"title":            v.Title,
				"text":             v.Text,
				"elements_omitted": len(v.Elements),
				"elements_note":    supersededReadNote,
			},
		},
	}
	b, err := json.Marshal(shrunk)
	if err != nil {
		return "", false
	}
	return string(b), true
}
