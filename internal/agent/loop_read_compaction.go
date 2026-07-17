package agent

import (
	"encoding/json"

	"roboticus/internal/llm"
)

// readPageToolName is the browser read whose results supersede one another.
const readPageToolName = "browser_read_page"

// supersededReadNote replaces the BODY of an OLDER browser_read_page result -- both its element set
// and its page text. The url and title stay as a breadcrumb, so the agent can still say which page it
// saw and which listing it picked.
//
// The text used to be kept, on the reasoning that "nothing the agent might reason about is lost". But
// it is a page the agent has already read and can read again, it is 44-58% of the payload (7,477 of
// 16,984 chars on the recorded example-target.test listing page), and it is exactly as superseded as the refs
// dropped beside it. Keeping it inverted the result against what the agent needs: what it ACTS on is
// the live element list, what it accumulated was stale narrative stacked in front of that list.
const supersededReadNote = "[superseded: a newer browser_read_page replaced this page. Its element refs were invalidated and can no longer be actuated, and its text is no longer current. Read the page again if you need its content.]"

// compactSupersededReadPages collapses every browser_read_page result EXCEPT the most recent one down
// to a url+title breadcrumb, dropping both its dead refs and its stale text.
//
// WHY: a read_page result is dominated by its elements, not its text. Measured on example-target.test: the search
// page is 16,862 bytes of which 14,296 (85%) is 127 element records, each carrying an absolute href;
// the listing detail page is 16,523 bytes with 9,637 (58%) in elements. At ~4.2k tokens per read, a
// dozen reads is ~50k tokens -- which is how a 12-turn run blew a 32k context and ended the functional-gate gate
// mid-workflow with "context capacity exceeded".
//
// Dropping OLD elements cannot cost the agent anything: refs are per-page and a newer read re-stamps
// every data-rbt-ref, so a previous page's refs are ALREADY unusable. Keeping them spends ~4k tokens
// per stale read to carry vocabulary the agent is forbidden to use.
//
// The stale TEXT goes with them. It was previously kept, but it is a page the agent has already read
// and can re-read, and on a prose-heavy read it is the bulk: dropping only the elements there could
// even make the message LONGER (measured: 9,126 -> 9,289 chars, because the note outweighed the few
// refs reclaimed). What the agent acts on is the live element list; carrying superseded narrative in
// front of it is the cost with none of the use.
//
// The live read -- the only actionable one -- is left completely untouched, elements included.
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
	if len(v.Elements) == 0 && v.Text == "" {
		return "", false // nothing to reclaim (already compacted, or a non-read payload)
	}

	shrunk := map[string]any{
		"result": map[string]any{
			"value": map[string]any{
				"url":              v.URL,
				"title":            v.Title,
				"elements_omitted": len(v.Elements),
				"note":             supersededReadNote,
			},
		},
	}
	b, err := json.Marshal(shrunk)
	if err != nil {
		return "", false
	}
	return string(b), true
}
