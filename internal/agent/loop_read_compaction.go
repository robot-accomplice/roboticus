package agent

import (
	"context"
	"encoding/json"
	"slices"

	"roboticus/internal/llm"
)

// readPageToolName is the browser read whose results supersede one another.
const readPageToolName = "browser_read_page"

// largeContextWindowKeepsSupersededText is the model-context-window boundary (in tokens) above which
// a superseded read_page's TEXT is preserved (its dead element refs are still dropped). Below it, the
// text is dropped too, because accumulation risks the 32k-local-context overflow the compaction was
// built for; above it (a cloud-scale window) that pressure does not exist and dropping prior pages'
// text would needlessly break a multi-page comparison. This is a policy boundary between the
// local-overflow class (~32k) and cloud windows (128k+), not a per-model tunable.
const largeContextWindowKeepsSupersededText = 100_000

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

// reclaimSupersededReads is the ONE place a stored tool result triggers read_page compaction, and
// it is called from every path that stores one.
//
// It is a method rather than an inline block because the inline block was unreachable. The hook
// lived only in addToolResultAndRecord, behind `!isError` - and every caller of that function is a
// failure path (out-of-surface, blocked, denied, invalid-arguments, unknown-tool) passing
// isError=true. Successful results are stored by recordToolSuccess, which had no hook. The result:
// `superseded_read_pages_compacted` has ZERO rows in the production database across all recorded
// history, while a single turn (3c28a7a0, 2026-08-10) made 16 successful browser_read_page calls
// and then died of context exhaustion. The compaction was not mistuned; it never ran.
//
// A read_page result is ~85% element records whose refs die at the next navigation. Reclaiming
// them the moment a newer read supersedes them is what keeps a dozen reads from blowing the
// model's context carrying vocabulary the agent is forbidden to use.
func (l *Loop) reclaimSupersededReads(ctx context.Context, session *Session, toolName string, isError bool) {
	if toolName != readPageToolName || isError {
		return
	}
	// COMPACT-1: dead element refs are ALWAYS reclaimed (per-page, unusable after a newer read),
	// but the superseded page TEXT is only dropped when the model's context window is small enough
	// that accumulation risks overflow (the 32k-local-context failure this compaction was built
	// for). On a large-context model, keep the text so a multi-page comparison task does not lose
	// prior pages' content for a budget problem it does not have. 0 (unknown window) stays
	// conservative and drops the text.
	windowTokens := l.modelContextWindow()
	keepText := windowTokens >= largeContextWindowKeepsSupersededText
	n := compactSupersededReadPages(session, keepText)
	if n == 0 {
		return
	}
	// Dropping page text the agent read is a mid-turn context mutation an RCA must be able to
	// see ("why did the multi-page comparison lose page 1?"), not a silent SetMessages.
	if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
		obs.RecordEvent("superseded_read_pages_compacted", "info",
			"older browser_read_page results compacted",
			"A newer browser_read_page superseded earlier reads; the framework reclaimed their dead element refs, and (on a small context window) their page text, to avoid a context overflow that would end the workflow. The live read is untouched.",
			map[string]any{
				"compacted_reads":      n,
				"page_text_dropped":    !keepText,
				"model_context_window": windowTokens,
			})
	}
}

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
// compactSupersededReadPages returns the number of superseded reads it compacted, so the caller can
// record the context mutation (dropping page text the agent read is a mid-turn state change an RCA
// must be able to see, not a silent SetMessages).
func compactSupersededReadPages(session *Session, keepText bool) int {
	msgs := session.Messages()

	newest := -1
	for i, msg := range slices.Backward(msgs) {
		if msg.Role == "tool" && msg.Name == readPageToolName {
			newest = i
			break
		}
	}
	if newest < 0 {
		return 0
	}

	compactedCount := 0
	out := make([]llm.Message, len(msgs))
	copy(out, msgs)
	for i := 0; i < newest; i++ {
		if out[i].Role != "tool" || out[i].Name != readPageToolName {
			continue
		}
		compacted, ok := stripReadPageElements(readPageStructuredPayload(out[i]), keepText)
		if !ok {
			continue
		}
		out[i].Content = compacted
		compactedCount++
	}
	if compactedCount > 0 {
		session.SetMessages(out)
	}
	return compactedCount
}

// readPageStructuredPayload returns the STRUCTURED read_page payload for a stored tool message.
//
// The content is not it. The live path (scrubBrowserDataAsPage, browser_native.go) runs the read
// through browser.ShapeReadPageForModel and stores salience-SHAPED TEXT as the output, keeping the
// redacted JSON in Metadata - its own comment says so: "Metadata keeps the full, valid, redacted
// JSON for machine consumers." This compaction is a machine consumer, and it was reading the
// rendered text instead, so its json.Unmarshal failed and it silently compacted nothing.
//
// Metadata is preferred and content is the fallback, which keeps payloads stored as raw JSON (the
// non-shaping tools, and every existing test) working unchanged. Deliberately NOT a text parse of
// the shaped form: recovering structure the framework already holds by re-parsing its own rendered
// output is the anti-pattern that produced this bug.
func readPageStructuredPayload(msg llm.Message) string {
	if len(msg.Metadata) > 0 && json.Valid(msg.Metadata) {
		return string(msg.Metadata)
	}
	return msg.Content
}

// stripReadPageElements rewrites one read_page payload without its element set, preserving url,
// title and text. ok=false leaves the message untouched: a payload we cannot parse is one we must
// not mangle, and an already-compacted one has no elements left to drop.
func stripReadPageElements(content string, keepText bool) (string, bool) {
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
	// Nothing to reclaim: no elements to drop, and either we are keeping text or there is none.
	if len(v.Elements) == 0 && (keepText || v.Text == "") {
		return "", false
	}

	value := map[string]any{
		"url":              v.URL,
		"title":            v.Title,
		"elements_omitted": len(v.Elements),
		"note":             supersededReadNote,
	}
	// COMPACT-1: on a large-context model, keep the superseded page's TEXT (only its dead refs are
	// dropped) so a multi-page comparison retains prior pages' content. The note still tells the agent
	// the refs are invalidated and the text may be stale.
	if keepText && v.Text != "" {
		value["text"] = v.Text
	}
	shrunk := map[string]any{"result": map[string]any{"value": value}}
	b, err := json.Marshal(shrunk)
	if err != nil {
		return "", false
	}
	return string(b), true
}
