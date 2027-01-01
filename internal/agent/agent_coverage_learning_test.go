// Code organization: test file split by responsibility (~500-line cap).
package agent

import (
	"context"
	"testing"

	"roboticus/internal/testutil"
)

func TestDetectCandidateProcedures(t *testing.T) {
	le := NewLearningExtractor()

	// Not enough calls.
	procs := le.DetectCandidateProcedures([]ToolCallRecord{
		{ToolName: "a", Success: true},
	})
	if len(procs) != 0 {
		t.Error("too few calls should return nil")
	}

	// Create a repeating sequence: a→b→c appears twice.
	calls := []ToolCallRecord{
		{ToolName: "a", Success: true},
		{ToolName: "b", Success: true},
		{ToolName: "c", Success: true},
		{ToolName: "a", Success: true},
		{ToolName: "b", Success: true},
		{ToolName: "c", Success: true},
	}
	procs = le.DetectCandidateProcedures(calls)
	if len(procs) == 0 {
		t.Error("should detect repeating a→b→c procedure")
	}

	// All failures: no successful calls.
	failCalls := []ToolCallRecord{
		{ToolName: "a", Success: false},
		{ToolName: "b", Success: false},
		{ToolName: "c", Success: false},
		{ToolName: "a", Success: false},
	}
	procs = le.DetectCandidateProcedures(failCalls)
	if len(procs) != 0 {
		t.Error("all-failed calls should yield no procedures")
	}
}

func TestPersistLearnedSkill(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	proc := Procedure{
		Steps: []string{"toolA", "toolB", "toolC"},
		Count: 3,
	}
	PersistLearnedSkill(ctx, store, proc)
	PersistLearnedSkill(ctx, store, proc) // ON CONFLICT: the same procedure must not duplicate

	// The claim in the name is that the skill is PERSISTED, and the second call's claim is that a
	// repeat upserts. Neither is observable from "did not panic": a silently failing INSERT and a
	// duplicate row both look identical to a body with no assertion.
	var n int
	if err := store.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM learned_skills WHERE name = ?`, "toolA-toolB-toolC").Scan(&n); err != nil {
		t.Fatalf("count learned_skills: %v", err)
	}
	if n != 1 {
		t.Errorf("learned_skills holds %d rows for one procedure, want 1: the skill was not persisted, or the repeat duplicated it", n)
	}
}

// ---------------------------------------------------------------------------
// Context builder: compact / extractTopic (low coverage)
// ---------------------------------------------------------------------------

func TestExtractTopic(t *testing.T) {
	cases := []struct {
		input string
		want  string
	}{
		{"Hello world.", "Hello world."},
		{"First sentence. Second sentence.", "First sentence."},
		{"No period at all", "No period at all"},
		{"Question? Answer.", "Question?"},
		{"Exciting! More text.", "Exciting!"},
	}
	for _, tc := range cases {
		got := extractTopic(tc.input)
		if got != tc.want {
			t.Errorf("extractTopic(%q) = %q, want %q", tc.input, got, tc.want)
		}
	}

	// Long input should be capped at ~120 chars.
	long := ""
	for i := 0; i < 200; i++ {
		long += "a"
	}
	got := extractTopic(long)
	if len(got) > 130 { // 120 + "..."
		t.Errorf("extractTopic should cap long input, got %d chars", len(got))
	}
}
