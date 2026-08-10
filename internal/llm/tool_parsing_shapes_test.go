package llm

import (
	"slices"
	"testing"
)

// TestParseToolCallsFromTextWithShapes_NamesTheMatcherThatFired pins the attribution the strip
// decision depends on.
//
// The recovery path was instrumented to a log line that says a recovery happened but never WHICH
// shape matched, and the parser accepts eight. The system prompt teaches exactly one of them
// ({"tool_call": ...}) on every turn in the cacheable prefix. Twelve recoveries sit in the
// production log (27 Jun - 9 Jul 2026: recall_memory, email, proton_bridge, search_files,
// list_directory, ingest_policy) with no shape attached, so whether that instruction earns its
// place was unanswerable from recorded state - and an unattributable mechanism cannot be safely
// deleted.
func TestParseToolCallsFromTextWithShapes_NamesTheMatcherThatFired(t *testing.T) {
	calls, shapes := ParseToolCallsFromTextWithShapes(
		`Sure, doing that now: {"tool_call": {"name": "recall_memory", "params": {"query": "x"}}}`)
	if len(calls) == 0 {
		t.Fatal("the documented format must still parse")
	}
	if !slices.Contains(shapes, "json_tool_call") {
		t.Errorf("the documented {\"tool_call\"} shape must be attributable as json_tool_call; got %v", shapes)
	}
}

// No recovery, no shapes: a clean native-channel turn must not look like a text recovery, or the
// evidence used to judge the prompt instruction is inflated by turns that never needed it.
func TestParseToolCallsFromTextWithShapes_SilentWhenNothingMatched(t *testing.T) {
	calls, shapes := ParseToolCallsFromTextWithShapes("Here is a plain answer with no tool syntax.")
	if len(calls) != 0 || len(shapes) != 0 {
		t.Errorf("expected no calls and no shapes; got %d calls, shapes=%v", len(calls), shapes)
	}
}

// The shape list must stay in step with the calls it explains: shapes present but no calls (or the
// reverse) would make the record unreadable.
func TestParseToolCallsFromTextWithShapes_ShapesAccompanyCalls(t *testing.T) {
	for _, in := range []string{
		`{"tool_call": {"name": "a", "params": {}}}`,
		"no tools here",
		`{"functionCall": {"name": "b", "params": {}}}`,
	} {
		calls, shapes := ParseToolCallsFromTextWithShapes(in)
		if (len(calls) > 0) != (len(shapes) > 0) {
			t.Errorf("input %q: %d calls but %d shapes", in, len(calls), len(shapes))
		}
	}
}
