package modelbench

import (
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/llm"
)

// testConfig partitions one local provider and one cloud provider so the
// local/cloud split is exercised through the real llm.ExerciseModelIsLocal path
// rather than a stub.
func testConfig() *core.Config {
	return &core.Config{
		Providers: map[string]core.ProviderConfig{
			"ollama":   {IsLocal: true},
			"deepseek": {IsLocal: false},
		},
	}
}

// entry is a terse constructor for a scorecard row.
func entry(model string, intent llm.IntentClass, quality float64, latencyMs int64, count int) db.ExerciseScorecardEntry {
	return db.ExerciseScorecardEntry{
		Model:        model,
		IntentClass:  intent.String(),
		AvgQuality:   quality,
		AvgLatencyMs: latencyMs,
		Count:        count,
	}
}

func findUseCase(t *testing.T, recs []UseCaseRecommendation, uc UseCase) UseCaseRecommendation {
	t.Helper()
	for _, r := range recs {
		if r.UseCase == uc {
			return r
		}
	}
	t.Fatalf("use-case %s not present in recommendations", uc)
	return UseCaseRecommendation{}
}

// TestLocalCloudPartition verifies a model is routed to the column its provider
// dictates — the operator must not be told a cloud API is "local" (or vice
// versa) when deciding what to self-host.
func TestLocalCloudPartition(t *testing.T) {
	entries := []db.ExerciseScorecardEntry{
		entry("ollama/qwen", llm.IntentCoding, 0.9, 1000, 3),
		entry("ollama/qwen", llm.IntentToolUse, 0.8, 1000, 3),
		entry("ollama/qwen", llm.IntentExecution, 0.8, 1000, 3),
		entry("deepseek/chat", llm.IntentCoding, 0.95, 2000, 3),
		entry("deepseek/chat", llm.IntentToolUse, 0.9, 2000, 3),
		entry("deepseek/chat", llm.IntentExecution, 0.9, 2000, 3),
	}
	recs := RecommendModelsByUseCase(entries, testConfig())
	coding := findUseCase(t, recs, UseCaseCoding)

	if len(coding.Local) != 1 || coding.Local[0].Model != "ollama/qwen" {
		t.Fatalf("expected only ollama/qwen in LOCAL, got %+v", coding.Local)
	}
	if !coding.Local[0].IsLocal {
		t.Errorf("local pick not flagged IsLocal")
	}
	if len(coding.Cloud) != 1 || coding.Cloud[0].Model != "deepseek/chat" {
		t.Fatalf("expected only deepseek/chat in CLOUD, got %+v", coding.Cloud)
	}
	if coding.Cloud[0].IsLocal {
		t.Errorf("cloud pick wrongly flagged IsLocal")
	}
}

// TestMinEvidenceHonesty verifies a model that lacks the minimum observation
// count on a use-case's KEY intent is omitted — recommending on thin data is
// the exact failure mode this threshold exists to prevent.
func TestMinEvidenceHonesty(t *testing.T) {
	entries := []db.ExerciseScorecardEntry{
		// Below recommendMinCount on CODING (the coding key intent).
		entry("ollama/thin", llm.IntentCoding, 0.99, 500, recommendMinCount-1),
		entry("ollama/thin", llm.IntentToolUse, 0.99, 500, 5),
		entry("ollama/thin", llm.IntentExecution, 0.99, 500, 5),
		// Meets threshold.
		entry("ollama/solid", llm.IntentCoding, 0.7, 500, recommendMinCount),
		entry("ollama/solid", llm.IntentToolUse, 0.7, 500, recommendMinCount),
		entry("ollama/solid", llm.IntentExecution, 0.7, 500, recommendMinCount),
	}
	coding := findUseCase(t, RecommendModelsByUseCase(entries, testConfig()), UseCaseCoding)
	if len(coding.Local) != 1 || coding.Local[0].Model != "ollama/solid" {
		t.Fatalf("expected only ollama/solid (thin-data model omitted), got %+v", coding.Local)
	}
}

// TestEmptyWhenNoQualifyingModel verifies an honest empty result rather than a
// fabricated pick when nothing qualifies for a (use-case, class).
func TestEmptyWhenNoQualifyingModel(t *testing.T) {
	// Only conversation data exists; coding has no qualifying model.
	entries := []db.ExerciseScorecardEntry{
		entry("ollama/chatty", llm.IntentConversation, 0.9, 300, 5),
	}
	recs := RecommendModelsByUseCase(entries, testConfig())

	coding := findUseCase(t, recs, UseCaseCoding)
	if len(coding.Local) != 0 || len(coding.Cloud) != 0 {
		t.Fatalf("expected no coding recommendations, got local=%+v cloud=%+v", coding.Local, coding.Cloud)
	}
	chat := findUseCase(t, recs, UseCaseChatBot)
	if len(chat.Local) != 1 {
		t.Fatalf("expected one chat-bot local pick, got %+v", chat.Local)
	}
}

// TestTopThreeCap verifies the per-class cap and that ordering is by composite
// score descending — the operator should see the best picks, not an unbounded
// list.
func TestTopThreeCap(t *testing.T) {
	var entries []db.ExerciseScorecardEntry
	// Five qualifying local conversation models with descending quality.
	qualities := []float64{0.95, 0.90, 0.85, 0.80, 0.75}
	models := []string{"ollama/a", "ollama/b", "ollama/c", "ollama/d", "ollama/e"}
	for i, m := range models {
		entries = append(entries,
			entry(m, llm.IntentConversation, qualities[i], 1000, 3),
			entry(m, llm.IntentExecution, qualities[i], 1000, 3),
		)
	}
	chat := findUseCase(t, RecommendModelsByUseCase(entries, testConfig()), UseCaseChatBot)
	if len(chat.Local) != recommendMaxPerClass {
		t.Fatalf("expected %d picks (cap), got %d", recommendMaxPerClass, len(chat.Local))
	}
	// Highest quality + identical latency => highest composite first.
	if chat.Local[0].Model != "ollama/a" || chat.Local[2].Model != "ollama/c" {
		t.Fatalf("cap did not keep the top-3 in order: %+v", chat.Local)
	}
}

// TestWeightsApplied verifies the per-use-case intent weights actually drive the
// outcome: a coding-strong model must beat a chat-strong model for the coding
// use-case, and the reverse for chat-bot — proving the weight map is wired, not
// inert.
func TestWeightsApplied(t *testing.T) {
	entries := []db.ExerciseScorecardEntry{
		// Coding specialist: great at CODING, weak at CONVERSATION.
		entry("ollama/coder", llm.IntentCoding, 0.95, 1000, 3),
		entry("ollama/coder", llm.IntentToolUse, 0.9, 1000, 3),
		entry("ollama/coder", llm.IntentExecution, 0.9, 1000, 3),
		entry("ollama/coder", llm.IntentConversation, 0.4, 1000, 3),
		// Chat specialist: great at CONVERSATION, weak at CODING.
		entry("ollama/talker", llm.IntentCoding, 0.4, 1000, 3),
		entry("ollama/talker", llm.IntentToolUse, 0.5, 1000, 3),
		entry("ollama/talker", llm.IntentExecution, 0.5, 1000, 3),
		entry("ollama/talker", llm.IntentConversation, 0.95, 1000, 3),
	}
	recs := RecommendModelsByUseCase(entries, testConfig())

	coding := findUseCase(t, recs, UseCaseCoding)
	if len(coding.Local) == 0 || coding.Local[0].Model != "ollama/coder" {
		t.Fatalf("coding use-case should rank the coding specialist first, got %+v", coding.Local)
	}
	chat := findUseCase(t, recs, UseCaseChatBot)
	if len(chat.Local) == 0 || chat.Local[0].Model != "ollama/talker" {
		t.Fatalf("chat-bot use-case should rank the chat specialist first, got %+v", chat.Local)
	}
}

// TestLatencyBreaksQualityTieByUseCase verifies latency is part of the composite
// and that its WEIGHT differs by use-case: with equal quality, the faster model
// wins, and the chat-bot use-case (latency-heavy) rewards speed more than coding
// does.
func TestLatencyBreaksQualityTie(t *testing.T) {
	entries := []db.ExerciseScorecardEntry{
		entry("ollama/fast", llm.IntentConversation, 0.8, 1000, 3),
		entry("ollama/fast", llm.IntentExecution, 0.8, 1000, 3),
		entry("ollama/slow", llm.IntentConversation, 0.8, 40000, 3),
		entry("ollama/slow", llm.IntentExecution, 0.8, 40000, 3),
	}
	chat := findUseCase(t, RecommendModelsByUseCase(entries, testConfig()), UseCaseChatBot)
	if len(chat.Local) != 2 || chat.Local[0].Model != "ollama/fast" {
		t.Fatalf("faster model should win the latency-weighted chat use-case, got %+v", chat.Local)
	}
	if chat.Local[0].Composite <= chat.Local[1].Composite {
		t.Errorf("expected fast model composite > slow model composite")
	}
}

// TestGradeIsDisplayLabelFromQuality pins the precursor finding: the grade is
// derived from the weighted quality, not an independent input. If this ever
// drifts (grade scored separately), this test must fail.
func TestGradeIsDisplayLabelFromQuality(t *testing.T) {
	entries := []db.ExerciseScorecardEntry{
		entry("ollama/m", llm.IntentConversation, 0.92, 1000, 3),
		entry("ollama/m", llm.IntentExecution, 0.92, 1000, 3),
	}
	chat := findUseCase(t, RecommendModelsByUseCase(entries, testConfig()), UseCaseChatBot)
	if len(chat.Local) != 1 {
		t.Fatalf("expected one pick, got %+v", chat.Local)
	}
	want := QualitativeGradeFromFraction(chat.Local[0].WeightedQuality)
	if chat.Local[0].Grade != want {
		t.Errorf("grade should equal QualitativeGradeFromFraction(WeightedQuality): got %q want %q", chat.Local[0].Grade, want)
	}
}
