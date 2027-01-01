package pipeline

import (
	"context"
	"strings"
	"testing"

	"roboticus/internal/pipeline/turndiag"
)

// The scaffold filters used to be three hand-copied detect/record/blank branches
// inside the inference stage; they are now one table. These tests hold the two
// properties that made the table worth having: EVERY entry carries a complete
// diagnostic identity (a new scaffold class cannot be added half-wired), and the
// runner applies EVERY entry rather than stopping at the first one that fires.

// scaffoldEvents flushes the recorder and returns the events it captured.
// hasEvent lives in turn_ceiling_diagnostics_test.go.
func scaffoldEvents(t *testing.T, dr *turndiag.TurnDiagnosticsRecorder) []turndiag.TurnDiagnosticEvent {
	t.Helper()
	_, events := dr.Finish("ok")
	return events
}

// WHY: the diagnostic event names are load-bearing — RCA queries and the soak
// leak-monitor select on them. A new scaffold class added as a table entry that
// omits its record half would strip content with no trail, which is exactly the
// silent-loss failure the table exists to prevent.
func TestScaffoldFilters_EveryEntryFullyWired(t *testing.T) {
	if len(scaffoldFilters) == 0 {
		t.Fatal("scaffoldFilters is empty: the inference stage would strip nothing")
	}
	for i, f := range scaffoldFilters {
		if f.apply == nil {
			t.Errorf("scaffoldFilters[%d]: apply is nil", i)
		}
		for name, val := range map[string]string{
			"dumpEvent":    f.dumpEvent,
			"dumpSummary":  f.dumpSummary,
			"dumpDetail":   f.dumpDetail,
			"stripEvent":   f.stripEvent,
			"stripSummary": f.stripSummary,
			"stripDetail":  f.stripDetail,
		} {
			if strings.TrimSpace(val) == "" {
				t.Errorf("scaffoldFilters[%d] (%s): empty — a hit would be recorded with no identity", i, name)
			}
		}
	}
}

// WHY: a dump is framework context echoed as the answer. It must be blanked so
// the empty-response recovery owns it, and the rejection must be recorded —
// otherwise the turn looks like the model simply said nothing.
func TestStripLeakedScaffolds_BlanksDumpAndRecords(t *testing.T) {
	p := &Pipeline{}
	dr := turndiag.NewTurnDiagnosticsRecorder("sess-scaffold", "turn-scaffold", "api")

	dump := "[Memory Index — call recall_memory(id) to load a memory]\n" +
		"- the operator prefers concise answers (recall: abc123)\n" +
		"- deployment uses blue-green cutover (recall: def456)"

	got := p.stripLeakedScaffolds(context.Background(), nil, dump, dr)
	if got != "" {
		t.Fatalf("a raw recalled-record dump must be blanked, got %q", got)
	}
	if events := scaffoldEvents(t, dr); !hasEvent(events, "memory_scaffold_dump_rejected") {
		t.Errorf("dump rejection must be recorded; events = %v", events)
	}
}

// WHY: answer fidelity — a genuine answer that merely CARRIES a leaked scaffold
// header must survive with the header removed, never be discarded wholesale.
func TestStripLeakedScaffolds_StripsHeaderPreservingAnswer(t *testing.T) {
	p := &Pipeline{}
	dr := turndiag.NewTurnDiagnosticsRecorder("sess-scaffold", "turn-scaffold", "api")

	const synthesis = "The observed results are sufficient to answer the question about the deployment cutover."
	got := p.stripLeakedScaffolds(context.Background(), nil, "FINALIZATION INSTRUCTION\n"+synthesis, dr)
	if got != synthesis {
		t.Fatalf("authored synthesis must be preserved with the leaked header removed; got %q", got)
	}
	if events := scaffoldEvents(t, dr); !hasEvent(events, "totof_scaffold_prefix_stripped") {
		t.Errorf("strip must be recorded; events = %v", events)
	}
}

// WHY: the classes are independent and a single answer can carry more than one.
// If the runner stopped at the first filter that fired (or bailed once an answer
// was blanked), a TOTOF echo hiding behind a leaked memory-index prefix would
// reach the user. This is the property the table's loop must hold.
func TestStripLeakedScaffolds_AppliesEveryFilterNotJustTheFirst(t *testing.T) {
	p := &Pipeline{}
	dr := turndiag.NewTurnDiagnosticsRecorder("sess-scaffold", "turn-scaffold", "api")

	// A leaked memory-index prefix (filter 2 strips it) in front of a full TOTOF
	// multi-section echo (filter 3 must then reject what remains as a non-answer).
	content := "[Memory Index — call recall_memory(id) to load a memory]\n" +
		"- deployment uses blue-green cutover (recall: def456)\n" +
		"TASK\nList the files in my workspace.\n\n" +
		"AUTHORITATIVE OBSERVED RESULTS\n- FIRMWARE.toml (1342 bytes)"

	got := p.stripLeakedScaffolds(context.Background(), nil, content, dr)
	if got != "" {
		t.Fatalf("the TOTOF echo behind the memory prefix must still be rejected; got %q", got)
	}
	events := scaffoldEvents(t, dr)
	if !hasEvent(events, "memory_scaffold_prefix_stripped") {
		t.Errorf("the first-firing filter must record its strip; events = %v", events)
	}
	if !hasEvent(events, "totof_scaffold_dump_rejected") {
		t.Errorf("a later filter must still run after an earlier one fired; events = %v", events)
	}
}
