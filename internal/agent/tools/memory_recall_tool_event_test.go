package tools

import (
	"context"
	"strings"
	"testing"

	"kopos/testutil"
)

// On 2026-12-05 (turn 4576f425) the turn ran out of time with no answer, and the fallback sent
// recalled memory values as the reply: "bash: EZS1467 - EZS 1467 Flight Tracker" and the start of
// a rustormy usage text. Those values are tool_event rows: memory keeps the first 150 characters
// of a tool output. They never passed that tool's own filters on the way to a reply, so a recalled
// one is not an answer. A recalled fact still is. The model still sees both.
func TestStripMemoryRecallEnvelope_DropsRecalledToolOutput(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	for _, row := range [][2]string{
		{"tool_event", "bash: EZS1467 - EZS 1467 Flight Tracker"}, // recorded row 11b6dee6
		{"project", "EZS1467 lands in Funchal at 16:05"},
	} {
		if _, err := store.ExecContext(ctx,
			`INSERT INTO episodic_memory (id, classification, content, importance, memory_state)
			 VALUES (?, ?, ?, 7, 'active')`, row[0]+"-1", row[0], row[1]); err != nil {
			t.Fatal(err)
		}
	}
	result, err := NewMemoryRecallTool(store).Execute(ctx, `{"query": "EZS1467"}`, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(result.Output, "EZS 1467 Flight Tracker") {
		t.Fatalf("premise: the model must still see the recalled tool output, got: %s", result.Output)
	}
	got := StripMemoryRecallEnvelope(result.Output)
	if strings.Contains(got, "Flight Tracker") {
		t.Errorf("a recalled tool output stayed as answer text: %q", got)
	}
	if !strings.Contains(got, "EZS1467 lands in Funchal at 16:05") {
		t.Errorf("a recalled fact was lost: %q", got)
	}
}
