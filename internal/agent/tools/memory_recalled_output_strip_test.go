package tools

import "testing"

// On 2026-12-05 (turn 4576f425) the turn hit its deadline with no answer, and the finalizer built a
// reply from tool results. It sent the user this recall-by-id result verbatim: the memory subsystem
// narrating an empty lookup, wrapped in the recall header. StripMemoryRecallEnvelope removed neither
// the "Recalled output of" header nor, behind it, the recall_empty lines.
func TestStripMemoryRecallEnvelope_RecalledOutputCarriesNoAnswer(t *testing.T) {
	shipped := "Recalled output of recall_memory (tool_call_id call_d9e6123f621c45b2b912f8a5, success):\n" +
		"recall_empty: no stored memory matched \"EZS1467 EasyJet flight\" (internal lookup only).\n\n" +
		"recall_empty: no stored memory matched \"easyjet flight status task\" (internal lookup only).\n"
	if got := StripMemoryRecallEnvelope(shipped); got != "" {
		t.Fatalf("a recalled empty lookup left %q as answer text", got)
	}
	// A recalled result of another tool skipped that tool's own filters on the way in, so it is not
	// passed through as an answer either.
	other := "Recalled output of bash (tool_call_id call_d99685263b86498fa8a9bd9f, success):\n<!DOCTYPE html><html>"
	if got := StripMemoryRecallEnvelope(other); got != "" {
		t.Fatalf("a recalled bash result left %q as answer text", got)
	}
	// Control: a recalled memory hit keeps its values.
	hit := "Recalled output of recall_memory (tool_call_id call_7e026f4a, success):\n" +
		"recall_memory found 1 stored value(s) for \"EZS1467\":\n1. EZS1467 departs GVA 13:45 (recall id: abc)"
	if got := StripMemoryRecallEnvelope(hit); got != "EZS1467 departs GVA 13:45" {
		t.Fatalf("a recalled memory hit lost its value: %q", got)
	}
}
