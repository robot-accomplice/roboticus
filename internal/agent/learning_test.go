package agent

import (
	"testing"
)

func TestLearningExtractor_ExtractToolUse(t *testing.T) {
	le := NewLearningExtractor()

	results := []string{"tool output A", "tool output B"}
	patterns := le.ExtractFromTurn("Run the thing", results, true)

	// Should produce one pattern per tool result on success
	if len(patterns) != 2 {
		t.Fatalf("expected 2 patterns from 2 tool results, got %d", len(patterns))
	}
	for _, p := range patterns {
		if p.Pattern != "successful_tool_use" {
			t.Errorf("expected pattern 'successful_tool_use', got %q", p.Pattern)
		}
		if p.SuccessCount != 1 {
			t.Errorf("expected SuccessCount 1, got %d", p.SuccessCount)
		}
	}
}

func TestLearningExtractor_ExtractToolUseFailure(t *testing.T) {
	le := NewLearningExtractor()

	results := []string{"some output"}
	patterns := le.ExtractFromTurn("Do something", results, false)

	// Failed turn should not produce successful_tool_use patterns
	for _, p := range patterns {
		if p.Pattern == "successful_tool_use" {
			t.Errorf("should not extract successful_tool_use for failed turn")
		}
	}
}

func TestLearningExtractor_ProceduralQueryDetection(t *testing.T) {
	le := NewLearningExtractor()

	patterns := le.ExtractFromTurn("How to deploy the service?", nil, true)
	if len(patterns) == 0 {
		t.Fatal("expected at least one pattern for 'how to' query")
	}
	found := false
	for _, p := range patterns {
		if p.Pattern == "procedural_query" {
			found = true
		}
	}
	if !found {
		t.Error("expected 'procedural_query' pattern for 'how to' content")
	}

	// Case insensitive check
	patterns2 := le.ExtractFromTurn("HOW TO restart nginx?", nil, false)
	found2 := false
	for _, p := range patterns2 {
		if p.Pattern == "procedural_query" {
			found2 = true
		}
	}
	if !found2 {
		t.Error("expected 'procedural_query' to be case-insensitive")
	}
}

func TestLearningExtractor_RecordOutcomeAndSuccessRate(t *testing.T) {
	le := NewLearningExtractor()

	le.Register(LearnedPattern{ID: "p1", Pattern: "some_pattern"})

	// Unknown pattern — should be no-op
	le.RecordOutcome("nonexistent", true)

	le.RecordOutcome("p1", true)
	le.RecordOutcome("p1", true)
	le.RecordOutcome("p1", false)

	rate := le.SuccessRate("p1")
	expected := 2.0 / 3.0
	if rate < expected-0.001 || rate > expected+0.001 {
		t.Errorf("expected success rate ~%.4f, got %.4f", expected, rate)
	}
}

func TestLearningExtractor_SuccessRateUnknownPattern(t *testing.T) {
	le := NewLearningExtractor()
	rate := le.SuccessRate("does_not_exist")
	if rate != 0 {
		t.Errorf("expected 0 for unknown pattern, got %f", rate)
	}
}

func TestLearningExtractor_SuccessRateNoOutcomes(t *testing.T) {
	le := NewLearningExtractor()
	le.Register(LearnedPattern{ID: "p2", Pattern: "empty"})
	rate := le.SuccessRate("p2")
	if rate != 0 {
		t.Errorf("expected 0 rate with no outcomes, got %f", rate)
	}
}

func TestLearningExtractor_EmptyTurn(t *testing.T) {
	le := NewLearningExtractor()
	patterns := le.ExtractFromTurn("", nil, true)
	if len(patterns) != 0 {
		t.Errorf("empty turn with no tool results should produce no patterns, got %d", len(patterns))
	}
}

func TestProcedureStep_Struct(t *testing.T) {
	step := ProcedureStep{
		Input:    "query",
		Output:   "result",
		ToolName: "search",
		Success:  true,
	}
	if step.ToolName != "search" || !step.Success {
		t.Error("ProcedureStep fields not set correctly")
	}
}

func TestLearnedProcedure_Struct(t *testing.T) {
	proc := LearnedProcedure{
		Name:         "search-fetch-parse",
		Description:  "A three-step procedure",
		ToolSequence: []string{"search", "fetch", "parse"},
		SuccessRatio: 0.85,
		Steps: []ProcedureStep{
			{ToolName: "search", Success: true},
			{ToolName: "fetch", Success: true},
			{ToolName: "parse", Success: true},
		},
	}
	if len(proc.Steps) != 3 {
		t.Errorf("expected 3 steps, got %d", len(proc.Steps))
	}
	if proc.SuccessRatio != 0.85 {
		t.Errorf("expected ratio 0.85, got %f", proc.SuccessRatio)
	}
}

func TestDetectProcedure_EmptyHistory(t *testing.T) {
	le := NewLearningExtractor()
	result := le.DetectProcedure(nil)
	if result != nil {
		t.Error("expected nil for empty history")
	}
}

func TestDetectProcedure_TooShort(t *testing.T) {
	le := NewLearningExtractor()
	history := []ProcedureStep{
		{ToolName: "a", Success: true},
		{ToolName: "b", Success: true},
	}
	result := le.DetectProcedure(history)
	if result != nil {
		t.Error("expected nil for history shorter than minSeqLength")
	}
}

func TestDetectProcedure_FindsRecurring(t *testing.T) {
	le := NewLearningExtractor()
	// Create a history with a recurring 3-step pattern appearing 3 times.
	history := []ProcedureStep{
		{ToolName: "search", Success: true},
		{ToolName: "fetch", Success: true},
		{ToolName: "parse", Success: true},
		{ToolName: "search", Success: true},
		{ToolName: "fetch", Success: true},
		{ToolName: "parse", Success: true},
		{ToolName: "search", Success: true},
		{ToolName: "fetch", Success: true},
		{ToolName: "parse", Success: true},
	}
	result := le.DetectProcedure(history)
	if result == nil {
		t.Fatal("expected a detected procedure")
	}
	if len(result.ToolSequence) < 3 {
		t.Errorf("expected at least 3-step sequence, got %d", len(result.ToolSequence))
	}
	if result.SuccessRatio < 0.7 {
		t.Errorf("expected success ratio >= 0.7, got %f", result.SuccessRatio)
	}
}

func TestDetectProcedure_FiltersSingleToolRepetition(t *testing.T) {
	le := NewLearningExtractor()
	// All same tool — should be filtered as noise.
	history := make([]ProcedureStep, 20)
	for i := range history {
		history[i] = ProcedureStep{ToolName: "ping", Success: true}
	}
	result := le.DetectProcedure(history)
	if result != nil {
		t.Error("expected nil for single-tool repetition noise")
	}
}

// The 200-entry cap in DetectProcedure is a PERFORMANCE bound ("prevent quadratic blowup"), and it
// is not observable in the function's output: the winner is selected by window LENGTH then success
// ratio, never by recency or frequency, so capping the input does not change which pattern is
// returned. The old name -- TestDetectProcedure_CapsAt200 -- claimed a behavioural guarantee the
// code does not provide, and no assertion could have made it true.
//
// Three fixtures were tried before that was clear, and each passed with the cap deleted. What is
// left is the claim the test can actually carry: a long, mostly-failed history must still yield the
// successful recurring pattern, with nothing from the noise in it.
//
// Recorded while doing this: candidates are ranked from a Go MAP, so two patterns of equal length
// and equal ratio tie-break on map iteration order and the learned procedure differs between runs.
// Filed as KOP-121 (#355); it is a defect in the extractor, not in this test.
func TestDetectProcedure_FindsTheRecurringPatternInALongNoisyHistory(t *testing.T) {
	le := NewLearningExtractor()

	// 200 failed noise entries, then a clean 50-entry repetition. The noise is unsuccessful, so a
	// working extractor must ignore it however much of it there is.
	history := make([]ProcedureStep, 250)
	for i := range history {
		history[i] = ProcedureStep{ToolName: "noise", Success: false}
	}
	pattern := []string{"alpha", "beta", "gamma"}
	for i := 200; i < 250; i++ {
		history[i] = ProcedureStep{ToolName: pattern[i%3], Success: true}
	}

	proc := le.DetectProcedure(history)
	if proc == nil {
		t.Fatal("no procedure detected in a history whose tail is a clean 50-fold repetition")
	}
	if len(proc.Steps) == 0 {
		t.Fatal("the detected procedure has no steps")
	}
	for _, step := range proc.Steps {
		if step.ToolName == "noise" {
			t.Errorf("the detected procedure contains a FAILED noise step, so the success filter is not holding: %+v", proc.Steps)
		}
	}
	if proc.SuccessRatio <= 0 {
		t.Errorf("SuccessRatio = %v on an all-successful pattern", proc.SuccessRatio)
	}
}

func TestDetectProcedure_LowSuccessRatio(t *testing.T) {
	le := NewLearningExtractor()
	// Create a pattern that appears but with mostly failures.
	history := []ProcedureStep{
		{ToolName: "a", Success: false},
		{ToolName: "b", Success: false},
		{ToolName: "c", Success: true},
		{ToolName: "a", Success: false},
		{ToolName: "b", Success: false},
		{ToolName: "c", Success: false},
	}
	result := le.DetectProcedure(history)
	if result != nil {
		t.Error("expected nil for low success ratio pattern")
	}
}

func TestIsSingleToolRepetition(t *testing.T) {
	if !isSingleToolRepetition(nil) {
		t.Error("empty should be single tool repetition")
	}
	if !isSingleToolRepetition([]ProcedureStep{{ToolName: "a"}, {ToolName: "a"}}) {
		t.Error("same tool should be repetition")
	}
	if isSingleToolRepetition([]ProcedureStep{{ToolName: "a"}, {ToolName: "b"}}) {
		t.Error("different tools should not be repetition")
	}
}

// THE DEFECT (KOP-121 (#355)). Candidates were ranked by ranging over a Go MAP, so two patterns of equal
// length and equal success ratio tie-broke on randomised iteration order: DetectProcedure returned a
// different procedure between runs on IDENTICAL input.
//
// That matters because the result does not stay in memory. PersistLearnedSkill writes it and
// ReinforceLearning reinforces it, so a coin flip becomes durable state and the agent's learned
// behaviour depends on which way it landed.
//
// The tie is the COMMON case, not an edge one: any agent that has repeated several workflows
// successfully has more than one candidate at ratio 1.0.
func TestDetectProcedure_IsDeterministicUnderTies(t *testing.T) {
	le := NewLearningExtractor()

	// Two 3-step patterns, each repeated the same number of times, all successful: equal
	// occurrences, equal length, equal ratio. Only a final discriminator can separate them.
	alpha := []string{"alpha", "beta", "gamma"}
	delta := []string{"delta", "epsilon", "zeta"}
	var history []ProcedureStep
	for i := 0; i < 30; i++ {
		history = append(history, ProcedureStep{ToolName: alpha[i%3], Success: true})
	}
	for i := 0; i < 30; i++ {
		history = append(history, ProcedureStep{ToolName: delta[i%3], Success: true})
	}

	first := le.DetectProcedure(history)
	if first == nil {
		t.Fatal("no procedure detected in a history of two clean repetitions")
	}
	for i := 0; i < 50; i++ {
		got := le.DetectProcedure(history)
		if got == nil {
			t.Fatalf("run %d detected nothing where run 0 detected %q", i, first.Name)
		}
		if got.Name != first.Name {
			t.Fatalf("run %d returned %q where run 0 returned %q: the learned procedure depends on Go map "+
				"iteration order, and it is PERSISTED and reinforced, so the coin flip becomes durable state",
				i, got.Name, first.Name)
		}
	}
}

// Ranking must lead with OCCURRENCES. A 3-step sequence seen fifty times is a stronger procedure
// than a 6-step one seen twice; length-first ranked them the other way round, which is unlikely to
// be anyone's notion of "learned".
func TestDetectProcedure_PrefersTheMoreFrequentProcedure(t *testing.T) {
	le := NewLearningExtractor()

	frequent := []string{"open", "read", "close"}
	var history []ProcedureStep
	for i := 0; i < 60; i++ { // 20 repetitions
		history = append(history, ProcedureStep{ToolName: frequent[i%3], Success: true})
	}
	// A longer sequence, seen only twice.
	rare := []string{"a", "b", "c", "d", "e", "f"}
	for r := 0; r < 2; r++ {
		for _, name := range rare {
			history = append(history, ProcedureStep{ToolName: name, Success: true})
		}
	}

	proc := le.DetectProcedure(history)
	if proc == nil {
		t.Fatal("no procedure detected")
	}
	for _, step := range proc.Steps {
		for _, rareName := range rare {
			if step.ToolName == rareName {
				t.Fatalf("the twice-seen 6-step sequence outranked a 20-times-seen 3-step one: %v", proc.ToolSequence)
			}
		}
	}
}

// betterProcedure must be a TOTAL order: for any two DISTINCT candidates exactly one outranks the
// other. That is what makes DetectProcedure's result independent of visit order.
//
// It is tested directly because the loop cannot show it. The sorted iteration and this comparator
// are redundant -- each alone yields a deterministic result -- so a mutation of either leaves
// DetectProcedure deterministic, and only a unit test on the comparator can pin its completeness.
func TestBetterProcedure_IsATotalOrder(t *testing.T) {
	type cand struct {
		occ   int
		steps int
		ratio float64
		key   string
	}
	cands := []cand{
		{occ: 10, steps: 3, ratio: 1.0, key: "alpha"},
		{occ: 10, steps: 3, ratio: 1.0, key: "delta"}, // full tie except the key
		{occ: 10, steps: 3, ratio: 0.8, key: "alpha"},
		{occ: 10, steps: 6, ratio: 1.0, key: "alpha"},
		{occ: 20, steps: 3, ratio: 1.0, key: "alpha"},
	}
	incumbent := func(c cand) *LearnedProcedure {
		return &LearnedProcedure{
			Steps:        make([]ProcedureStep, c.steps),
			SuccessRatio: c.ratio,
			occurrences:  c.occ,
			key:          c.key,
		}
	}

	for i, a := range cands {
		if betterProcedure(a.occ, a.steps, a.ratio, a.key, incumbent(a)) {
			t.Errorf("candidate %d outranks ITSELF: the comparison is not irreflexive", i)
		}
		for j, b := range cands {
			if i == j {
				continue
			}
			aWins := betterProcedure(a.occ, a.steps, a.ratio, a.key, incumbent(b))
			bWins := betterProcedure(b.occ, b.steps, b.ratio, b.key, incumbent(a))
			if aWins == bWins {
				t.Errorf("candidates %d and %d are INSEPARABLE (both=%v): with no discriminator left, "+
					"the winner falls back to whichever was visited first, and the learned procedure "+
					"becomes a function of iteration order", i, j, aWins)
			}
		}
	}
}

// Occurrences lead the ranking, asserted on the comparator so it cannot be satisfied by a fixture
// where the weaker candidate was filtered out before ranking.
func TestBetterProcedure_OccurrencesOutrankLength(t *testing.T) {
	longRare := &LearnedProcedure{Steps: make([]ProcedureStep, 6), SuccessRatio: 1.0, occurrences: 2, key: "rare"}

	if !betterProcedure(20, 3, 1.0, "frequent", longRare) {
		t.Error("a 3-step procedure seen 20 times lost to a 6-step one seen twice: length-first ranking " +
			"is unlikely to be anyone's notion of a learned procedure")
	}
}
