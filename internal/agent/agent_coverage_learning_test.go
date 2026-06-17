// Code organization: test file split by responsibility (~500-line cap).
package agent

import (
	"context"
	"testing"

	"roboticus/testutil"
)

func TestLearningExtractor_ExtractFromTurn(t *testing.T) {
	le := NewLearningExtractor()

	// Successful tool use.
	patterns := le.ExtractFromTurn("run test", []string{"test result"}, true)
	if len(patterns) == 0 {
		t.Error("should extract pattern from successful tool use")
	}

	// Failed tool use.
	patterns = le.ExtractFromTurn("run test", []string{"error"}, false)
	foundProc := false
	for _, p := range patterns {
		if p.Pattern == "successful_tool_use" {
			t.Error("should not mark failed tool use as successful")
		}
	}
	_ = foundProc

	// Procedural query.
	patterns = le.ExtractFromTurn("how to deploy to production", nil, false)
	found := false
	for _, p := range patterns {
		if p.Pattern == "procedural_query" {
			found = true
		}
	}
	if !found {
		t.Error("should detect procedural query")
	}

	// Empty results.
	patterns = le.ExtractFromTurn("hello", nil, true)
	if len(patterns) != 0 {
		t.Errorf("no tools and no 'how to' should yield 0 patterns, got %d", len(patterns))
	}
}

func TestLearningExtractor_RegisterAndOutcome(t *testing.T) {
	le := NewLearningExtractor()

	le.Register(LearnedPattern{ID: "p1", Pattern: "test"})

	le.RecordOutcome("p1", true)
	le.RecordOutcome("p1", true)
	le.RecordOutcome("p1", false)

	rate := le.SuccessRate("p1")
	// 2 successes out of 3 total = ~0.667.
	if rate < 0.6 || rate > 0.7 {
		t.Errorf("SuccessRate = %f, want ~0.667", rate)
	}

	// Unknown pattern.
	le.RecordOutcome("unknown", true) // should not panic.
	if le.SuccessRate("unknown") != 0 {
		t.Error("unknown pattern should have 0 success rate")
	}
}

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

func TestSynthesizeSkillMarkdown(t *testing.T) {
	proc := Procedure{
		Steps: []string{"fetch", "parse", "store"},
		Count: 5,
	}
	md := SynthesizeSkillMarkdown(proc)
	if md == "" {
		t.Error("should produce non-empty markdown")
	}
	if !strContains(md, "fetch-parse-store") {
		t.Error("should contain joined step name")
	}
	if !strContains(md, "5 successful") {
		t.Error("should mention count")
	}
	if !strContains(md, "1. Execute `fetch`") {
		t.Error("should list steps")
	}
}

func TestPersistLearnedSkill(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	proc := Procedure{
		Steps: []string{"toolA", "toolB", "toolC"},
		Count: 3,
	}
	// Should not panic or error.
	PersistLearnedSkill(ctx, store, proc)

	// Insert again to test ON CONFLICT.
	PersistLearnedSkill(ctx, store, proc)
}

func TestReinforceLearning(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()

	// First persist a skill to reinforce.
	proc := Procedure{Steps: []string{"x", "y", "z"}, Count: 1}
	PersistLearnedSkill(ctx, store, proc)

	// Reinforce with success and failure.
	ReinforceLearning(ctx, store, "x-y-z", true)
	ReinforceLearning(ctx, store, "x-y-z", false)
	// Nonexistent skill (should not panic).
	ReinforceLearning(ctx, store, "nonexistent", true)
}

func TestTruncateForLearning(t *testing.T) {
	if got := truncateForLearning("short", 100); got != "short" {
		t.Errorf("should not truncate short string, got %q", got)
	}
	long := "a very long string that exceeds the limit"
	if got := truncateForLearning(long, 10); len(got) != 10 {
		t.Errorf("should truncate to 10 chars, got %d", len(got))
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
