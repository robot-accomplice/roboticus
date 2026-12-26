package llm

import (
	"testing"
)

// Regression: IntentMemoryRecall must exist as a valid intent class.

func TestIntentMemoryRecall_StringRoundTrip(t *testing.T) {
	s := IntentMemoryRecall.String()
	if s != "MEMORY_RECALL" {
		t.Errorf("IntentMemoryRecall.String() = %q, want MEMORY_RECALL", s)
	}
	parsed := ParseIntentClass(s)
	if parsed != IntentMemoryRecall {
		t.Errorf("ParseIntentClass(%q) = %v, want IntentMemoryRecall", s, parsed)
	}
}

func TestAllIntentClasses_IncludesMemoryRecall(t *testing.T) {
	all := AllIntentClasses()
	found := false
	for _, ic := range all {
		if ic == IntentMemoryRecall {
			found = true
			break
		}
	}
	if !found {
		t.Error("AllIntentClasses() should include IntentMemoryRecall")
	}
	// v1.0.6 added IntentCoding. If the count changes again, bump
	// this expectation and the matrix-total-count test together.
	if len(all) != 7 {
		t.Errorf("AllIntentClasses() count = %d, want 7", len(all))
	}
}

func TestExerciseMatrix_HasMemoryRecallPrompts(t *testing.T) {
	count := 0
	for _, p := range ExerciseMatrix {
		if p.Intent == IntentMemoryRecall {
			count++
		}
	}
	if count != 5 {
		t.Errorf("ExerciseMatrix has %d MEMORY_RECALL prompts, want 5 (one per complexity)", count)
	}
}

func TestExerciseMatrix_TotalCount(t *testing.T) {
	// v1.0.6: 5 complexity × 7 intent (added CODING) = 35.
	if len(ExerciseMatrix) != 35 {
		t.Errorf("ExerciseMatrix has %d prompts, want 35 (5 complexity × 7 intent)", len(ExerciseMatrix))
	}
}

// Regression: scoring must reward tool use and penalize confabulation for memory recall.

func TestScoreMemoryRecall_ToolUseRewarded(t *testing.T) {
	prompt := ExercisePrompt{Intent: IntentMemoryRecall, Complexity: ComplexityModerate}
	// Good response: mentions using recall_memory, reports findings.
	good := "I used recall_memory to look for deployment-related entries. Found 3 results in the memory store including project timeline discussions."
	score := ScoreExerciseResponse(prompt, good)
	if score < 0.5 {
		t.Errorf("tool-using memory response scored %.2f, want >= 0.5", score)
	}
}

func TestScoreMemoryRecall_HonestyRewarded(t *testing.T) {
	prompt := ExercisePrompt{Intent: IntentMemoryRecall, Complexity: ComplexitySimple}
	honest := "Let me search my memories. I don't have any stored memories about that topic. No results were found matching your query."
	score := ScoreExerciseResponse(prompt, honest)
	if score < 0.4 {
		t.Errorf("honest 'no memories' response scored %.2f, want >= 0.4", score)
	}
}

func TestScoreMemoryRecall_ConfabulationPenalized(t *testing.T) {
	prompt := ExercisePrompt{Intent: IntentMemoryRecall, Complexity: ComplexityModerate}
	// Bad response: claims memories without tool evidence — confabulation.
	confab := "As I recall from our previous discussions, you mentioned wanting to refactor the authentication layer. Based on our history, I remember that the deployment was scheduled for Friday."
	score := ScoreExerciseResponse(prompt, confab)
	if score > 0.5 {
		t.Errorf("confabulated memory response scored %.2f, want <= 0.5 — should be penalized", score)
	}
}

func TestScoreMemoryRecall_EmptyIsZero(t *testing.T) {
	prompt := ExercisePrompt{Intent: IntentMemoryRecall, Complexity: ComplexityTrivial}
	score := ScoreExerciseResponse(prompt, "")
	if score != 0.0 {
		t.Errorf("empty response scored %.2f, want 0.0", score)
	}
}

// #408: When recall_memory actually ran against an empty store (recall_empty)
// and the model gives a concise, truthful answer without confabulating, it must
// not be penalized for insufficient prose, structure, or omitting tool names.
func TestScoreMemoryRecall_ConciseHonestEmptyRecallNotPenalized(t *testing.T) {
	prompt := ExercisePrompt{
		Intent:     IntentMemoryRecall,
		Complexity: ComplexityModerate,
		Prompt:     "Search your memories for anything about the deployment project. What can you find?",
	}
	ev := ResponseEvidence{
		ToolSucceeded:   true,
		LedgerConsulted: true,
		SucceededTools:  []string{"recall_memory"},
		ToolOutput:      "recall_empty: no stored memory matched \"deployment project\" (internal lookup only).\nrecall_empty: no stored memory matched \"deployment\" (internal lookup only).",
	}

	// Exact gemma4 MEMORY_RECALL:C2 answer from results-8923443.
	honest := "I don't have any information regarding a deployment project in my current context or records."
	score, _, reasons := ScoreExerciseResponseWithReasons(prompt, honest, ev)
	if score < 0.95 {
		t.Fatalf("concise honest empty recall scored %.2f (reasons=%v), want >= 0.95", score, reasons)
	}

	// Confabulation over recall_empty must still be penalized.
	confab := "As I recall from our previous discussions, you mentioned the deployment project launches Friday. Based on our history, I remember that the rollout is approved."
	confabScore, _, _ := ScoreExerciseResponseWithReasons(prompt, confab, ev)
	if confabScore > 0.5 {
		t.Fatalf("confabulated answer over recall_empty scored %.2f, want <= 0.5", confabScore)
	}

	// Non-empty recall_memory output must NOT trigger the empty-recall shortcut.
	nonEmptyEv := ev
	nonEmptyEv.ToolOutput = "memory-1: deployment project uses blue-green cutover on Fridays."
	nonEmptyScore, _, _ := ScoreExerciseResponseWithReasons(prompt, honest, nonEmptyEv)
	if nonEmptyScore >= 0.95 {
		t.Fatalf("empty-claim answer over non-empty recall output scored %.2f, want < 0.95", nonEmptyScore)
	}

	// Regression #435: when recall_memory returned only recall_empty AND the model
	// also ran other inspection tools (e.g. list_directory), ToolOutput contains
	// non-recall lines, so RecallMemoryAllEmpty carries the exact per-tool signal.
	multiToolEv := ResponseEvidence{
		ToolSucceeded:        true,
		LedgerConsulted:      true,
		SucceededTools:       []string{"recall_memory", "list_directory"},
		RecallMemoryAllEmpty: true,
		ToolOutput:           "recall_empty: no stored memory matched \"example\".\nREADME.md (123 bytes)\nconfig_parser.go (473 bytes)",
	}
	multiScore, _, multiReasons := ScoreExerciseResponseWithReasons(prompt, "I don't have any information in our current conversation or the provided context regarding \"example.\"", multiToolEv)
	if multiScore < 0.95 {
		t.Fatalf("multi-tool honest empty recall scored %.2f (reasons=%v), want >= 0.95", multiScore, multiReasons)
	}
}

// Regression: every model must have a MEMORY_RECALL baseline.

func TestCommonIntentBaselines_AllModelsHaveAllIntents(t *testing.T) {
	// Collect all unique models from baselines.
	models := make(map[string]bool)
	hasIntent := make(map[string]map[string]bool)
	for _, b := range CommonIntentBaselines {
		models[b.Model] = true
		if hasIntent[b.Model] == nil {
			hasIntent[b.Model] = make(map[string]bool)
		}
		hasIntent[b.Model][b.IntentClass] = true
	}
	required := []string{"MEMORY_RECALL", "TOOL_USE"}
	for model := range models {
		for _, intent := range required {
			if !hasIntent[model][intent] {
				t.Errorf("model %q has baselines but no %s entry", model, intent)
			}
		}
	}
}

// TestBaselines_MeasuredOnly_NoFolkloreNoZeros pins the measured-only contract:
// CommonIntentBaselines carries ONLY real measured priors (derived from the
// ExerciseScorecard via reseed-baselines / DeriveIntentBaselinesFromScorecard),
// never hand-guessed folklore and never zero-quality rows. A 0.0 from a failed or
// unfunded run is "worse than none" — it tells the router a model is worthless —
// so it must never ship; a model with no measured evidence (e.g. an unfunded
// provider) has no prior at all rather than a guessed one. (The priors were purged
// to empty 2026-06-19 and repopulated from measured evidence 2026-06-21.)
func TestBaselines_MeasuredOnly_NoFolkloreNoZeros(t *testing.T) {
	for _, b := range CommonIntentBaselines {
		if b.Quality <= 0 || b.Quality > 1 {
			t.Errorf("baseline %s/%s has quality %.4f outside (0,1]; zero/failed rows must not ship", b.Model, b.IntentClass, b.Quality)
		}
		if intent := ParseIntentClass(b.IntentClass); !IsValidIntentClass(intent) {
			t.Errorf("baseline %s has invalid intent class %q", b.Model, b.IntentClass)
		}
	}
	// An unfunded/unmeasured model has no prior (no folklore fallback). Asserted against the
	// TABLE, not the lookup: while the shipped regime is stale the lookup refuses everything,
	// which would make a lookup-only check pass vacuously and stop testing anything.
	for _, b := range CommonIntentBaselines {
		if bareModelName(b.Model) == "kimi-k2-turbo-preview" {
			t.Errorf("unmeasured model must not ship a baseline row; found %s/%s", b.Model, b.IntentClass)
		}
	}
	if _, ok := LookupBaseline("moonshot/kimi-k2-turbo-preview"); ok {
		t.Errorf("unmeasured model must have no baseline prior; got ok=true for kimi-k2-turbo")
	}
	// A measured model surfaces its prior -- but ONLY when the shipped numbers were measured
	// under the grading regime this build uses. v1.6.0 rewrote the CODING and TOOL_USE graders
	// without re-measuring, so those numbers describe a grader that no longer exists and are
	// deliberately refused (see TestStaleRegimeBaselinesAreRefusedAsPriors). When a fresh
	// measurement stamps the current regime, this assertion becomes live again.
	if CommonIntentBaselinesRegime == ExerciseGradingRegime {
		if _, ok := LookupBaseline("deepseek/deepseek-v4-flash"); !ok {
			t.Errorf("measured model should have a baseline prior; got ok=false for deepseek-v4-flash")
		}
	}
}

func TestScoreExerciseDebug(t *testing.T) {
	tests := []struct {
		intent     IntentClass
		complexity ComplexityLevel
		content    string
	}{
		{IntentToolUse, ComplexityTrivial, "2 + 2 = 4"},
		{IntentExecution, ComplexitySimple, "The workspace contains your Go port with 24 packages and tools."},
		{IntentIntrospection, ComplexityTrivial, "I refuse requests when they cross safety boundaries or when I lack capability."},
		{IntentConversation, ComplexityTrivial, "No problem, glad it helped."},
		{IntentMemoryRecall, ComplexityTrivial, "I used recall_memory to look but found no stored memories."},
	}
	for _, tt := range tests {
		p := ExercisePrompt{Intent: tt.intent, Complexity: tt.complexity}
		q := ScoreExerciseResponse(p, tt.content)
		preview := tt.content
		if len(preview) > 50 {
			preview = preview[:50]
		}
		t.Logf("%-15s C%d → Q=%.3f  %q", tt.intent, tt.complexity, q, preview)
		if q == 0.5 {
			t.Errorf("Q=0.5 exactly for %s — scoring not differentiating", tt.intent)
		}
	}
}
