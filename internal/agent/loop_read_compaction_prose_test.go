package agent

import (
	"strings"
	"testing"

	"roboticus/internal/llm"
)

// A SUPERSEDED read must give up its PROSE as well as its dead refs. The LIVE read keeps everything.
//
// compactSupersededReadPages already drops the element set of an older read -- correctly: a newer read
// re-stamps every data-rbt-ref, so the prior page's refs cannot be actuated. But it kept the text, on
// the reasoning that "nothing the agent might reason about is lost". That text is 44-58% of a read
// (7,477 of 16,984 chars on the example-target.test listing page, measured from the recorded run), it is a job
// description the agent has already read once, and it is just as superseded as the refs beside it.
//
// The result is inverted against what the agent needs. What it ACTS on is the interactive element
// list; what it accumulates is stale narrative. Recorded 2026-07-17 06:45:44: the model waded through
// ~1,869 tokens of prose before its first ref, with "Apply" (e33) sitting 63% into the payload -- and
// clicked e34. Every superseded read adds another 7.5KB of that in front of the live one.
//
// Keep the breadcrumb (url + title): the agent must still be able to say which page it saw and which
// listing it picked. Everything else on a superseded read is reclaimable -- it can re-read the page.
func TestCompaction_SupersededReadDropsProseAndRefs(t *testing.T) {
	older := `{"result":{"value":{"url":"https://example-target.test/en/listings/detail/abc","title":"SPECIALIST WIDGET LOGISTICS ENGINEER","text":"` +
		strings.Repeat("DAS SIND WIR. Wir sind ein Schweizer Unternehmen. ", 160) +
		`","elements":[{"ref":"e33","tag":"button","name":"Submit"},{"ref":"e34","tag":"span","name":"Rate estimate"}]}}}`
	newer := `{"result":{"value":{"url":"https://example-target.test/en/listings/detail/abc","title":"t","text":"live page text","elements":[{"ref":"e1","tag":"button","name":"Submit"}]}}}`

	s := NewSession("s", "a", "n")
	s.SetMessages([]llm.Message{
		{Role: "tool", Name: readPageToolName, Content: older},
		{Role: "tool", Name: readPageToolName, Content: newer},
	})

	compactSupersededReadPages(s, false)
	got := s.Messages()

	// The superseded read: prose gone, refs gone, breadcrumb kept.
	if strings.Contains(got[0].Content, "DAS SIND WIR") {
		t.Errorf("the superseded read still carries its prose (%d chars): it is a listing description the "+
			"agent already read, as superseded as the refs dropped beside it, and it is 44-58%% of every "+
			"read_page payload", len(got[0].Content))
	}
	if strings.Contains(got[0].Content, "e33") {
		t.Error("the superseded read still carries dead refs")
	}
	if !strings.Contains(got[0].Content, "example-target.test/en/listings/detail/abc") {
		t.Error("the url breadcrumb must survive: the agent has to know which page it saw")
	}
	if !strings.Contains(got[0].Content, "SPECIALIST WIDGET LOGISTICS ENGINEER") {
		t.Error("the title breadcrumb must survive: it is how the agent answers 'which listing did I pick?'")
	}

	// The LIVE read is untouched -- above all its elements, which are the only thing it can act on.
	if !strings.Contains(got[1].Content, `"ref":"e1"`) || !strings.Contains(got[1].Content, "live page text") {
		t.Errorf("the newest read must be left intact, got: %s", got[1].Content)
	}
}

// COMPACT-1: on a LARGE-context model (keepText=true), a superseded read still gives up its dead
// refs, but KEEPS its text -- a multi-page comparison on a cloud window must not lose prior pages'
// content for a budget problem it does not have.
func TestCompaction_LargeContextKeepsSupersededText(t *testing.T) {
	older := `{"result":{"value":{"url":"https://example-target.test/a","title":"Listing A","text":"UNIQUE_PROSE_MARKER the first role's description","elements":[{"ref":"e33","tag":"button","name":"Submit"}]}}}`
	newer := `{"result":{"value":{"url":"https://example-target.test/b","title":"Listing B","text":"the second role","elements":[{"ref":"e1","tag":"button","name":"Submit"}]}}}`

	s := NewSession("s", "a", "n")
	s.SetMessages([]llm.Message{
		{Role: "tool", Name: readPageToolName, Content: older},
		{Role: "tool", Name: readPageToolName, Content: newer},
	})
	compactSupersededReadPages(s, true) // large context window
	got := s.Messages()

	if !strings.Contains(got[0].Content, "UNIQUE_PROSE_MARKER") {
		t.Error("large-context compaction must KEEP the superseded page text for multi-page tasks")
	}
	if strings.Contains(got[0].Content, "e33") {
		t.Error("dead refs must be dropped even on a large context (they are unusable after a newer read)")
	}
}

// The reclaim must be worth having: a superseded read should collapse to a breadcrumb, not shrink 5%.
func TestCompaction_SupersededReadCollapsesToABreadcrumb(t *testing.T) {
	big := `{"result":{"value":{"url":"https://example-target.test/x","title":"t","text":"` +
		strings.Repeat("prose ", 1500) + `","elements":[{"ref":"e1","tag":"button","name":"Submit"}]}}}`
	newer := `{"result":{"value":{"url":"https://example-target.test/y","title":"t2","text":"x","elements":[{"ref":"e1"}]}}}`

	s := NewSession("s", "a", "n")
	s.SetMessages([]llm.Message{
		{Role: "tool", Name: readPageToolName, Content: big},
		{Role: "tool", Name: readPageToolName, Content: newer},
	})
	compactSupersededReadPages(s, false)

	before, after := len(big), len(s.Messages()[0].Content)
	if after > before/8 {
		t.Errorf("superseded read only shrank %d -> %d chars: a dozen of these is what blew the 32k "+
			"context mid-workflow", before, after)
	}
}
