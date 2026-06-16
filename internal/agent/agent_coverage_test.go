package agent

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"roboticus/internal/llm"
	"roboticus/testutil"
)

func TestContextBuilder_Compact(t *testing.T) {
	cb := NewContextBuilder(DefaultContextConfig())

	msg := llm.Message{Role: "user", Content: "Hello, how are you?"}

	// Verbatim.
	if got := cb.compact(msg, StageVerbatim); got != msg.Content {
		t.Errorf("Verbatim: got %q, want %q", got, msg.Content)
	}

	// SelectiveTrim: short filler should be dropped.
	fillerMsg := llm.Message{Role: "user", Content: "ok"}
	if got := cb.compact(fillerMsg, StageSelectiveTrim); got != "" {
		t.Errorf("SelectiveTrim on filler should return empty, got %q", got)
	}

	// SelectiveTrim: system messages are never dropped.
	sysMsg := llm.Message{Role: "system", Content: "ok"}
	if got := cb.compact(sysMsg, StageSelectiveTrim); got != "ok" {
		t.Errorf("SelectiveTrim should preserve system messages, got %q", got)
	}

	// SemanticCompress: short messages pass through.
	shortMsg := llm.Message{Role: "user", Content: "short"}
	if got := cb.compact(shortMsg, StageSemanticCompress); got != "short" {
		t.Errorf("SemanticCompress on short msg should return as-is, got %q", got)
	}

	// SemanticCompress: long messages get compressed.
	longContent := ""
	for i := 0; i < 30; i++ {
		longContent += "This is a sentence with some content. "
	}
	longMsg := llm.Message{Role: "user", Content: longContent}
	got := cb.compact(longMsg, StageSemanticCompress)
	if len(got) >= len(longContent) {
		t.Errorf("SemanticCompress should reduce length")
	}

	// TopicExtract.
	topicMsg := llm.Message{Role: "user", Content: "First sentence here. Then more stuff follows."}
	got = cb.compact(topicMsg, StageTopicExtract)
	if got != "First sentence here." {
		t.Errorf("TopicExtract got %q, want first sentence", got)
	}

	// TopicExtract preserves system messages.
	sysTopic := llm.Message{Role: "system", Content: "System prompt text."}
	if got := cb.compact(sysTopic, StageTopicExtract); got != "System prompt text." {
		t.Errorf("TopicExtract should preserve system, got %q", got)
	}

	// Skeleton.
	skelMsg := llm.Message{Role: "user", Content: "any content"}
	if got := cb.compact(skelMsg, StageSkeleton); got != "[user message]" {
		t.Errorf("Skeleton got %q, want '[user message]'", got)
	}

	// Skeleton preserves system.
	if got := cb.compact(sysMsg, StageSkeleton); got != "ok" {
		t.Errorf("Skeleton should preserve system, got %q", got)
	}
}

func TestEstimateTokens(t *testing.T) {
	cb := NewContextBuilder(DefaultContextConfig())
	tokens := cb.estimateTokens("hello world!") // 12 chars / 4 = 3
	if tokens != 3 {
		t.Errorf("estimateTokens = %d, want 3", tokens)
	}

	// Zero CharsPerToken should fall back to 4.
	cb2 := NewContextBuilder(ContextConfig{CharsPerToken: 0})
	tokens = cb2.estimateTokens("hello world!") // 12/4 = 3
	if tokens != 3 {
		t.Errorf("estimateTokens with 0 CharsPerToken = %d, want 3", tokens)
	}
}

// ---------------------------------------------------------------------------
// Apps: Install from file (0%)
// ---------------------------------------------------------------------------

func TestAppManager_InstallFromFile(t *testing.T) {
	dir := t.TempDir()
	manifestContent := `[package]
name = "test-app"
version = "1.0.0"
description = "A test application"
author = "tester"

[profile]
agent_name = "TestAgent"

[requirements]
recommended_model = "gpt-4"
`
	manifestPath := filepath.Join(dir, "manifest.toml")
	_ = os.WriteFile(manifestPath, []byte(manifestContent), 0o644)

	am := NewAppManager(t.TempDir())
	app, err := am.Install(manifestPath)
	if err != nil {
		t.Fatalf("Install error: %v", err)
	}
	if app.Manifest.Package.Name != "test-app" {
		t.Errorf("app name = %q", app.Manifest.Package.Name)
	}
	if !app.Enabled {
		t.Error("installed app should be enabled")
	}

	// Duplicate install should fail.
	_, err = am.Install(manifestPath)
	if err == nil {
		t.Error("duplicate install should error")
	}
}

func TestAppManager_InstallBadFile(t *testing.T) {
	am := NewAppManager(t.TempDir())

	// Nonexistent file.
	_, err := am.Install("/nonexistent/manifest.toml")
	if err == nil {
		t.Error("should error on nonexistent file")
	}

	// Invalid TOML.
	dir := t.TempDir()
	badPath := filepath.Join(dir, "bad.toml")
	_ = os.WriteFile(badPath, []byte("not valid toml [[["), 0o644)
	_, err = am.Install(badPath)
	if err == nil {
		t.Error("should error on bad TOML")
	}

	// Missing package name.
	emptyPath := filepath.Join(dir, "empty.toml")
	_ = os.WriteFile(emptyPath, []byte("[package]\nversion = \"1.0\""), 0o644)
	_, err = am.Install(emptyPath)
	if err == nil {
		t.Error("should error on missing package name")
	}
}

// ---------------------------------------------------------------------------
// AbuseTracker: evictOldest (0%)
// ---------------------------------------------------------------------------

func TestAbuseTracker_EvictOldest(t *testing.T) {
	store := testutil.TempStore(t)
	tracker := NewAbuseTracker(AbuseTrackerConfig{
		Enabled:             true,
		WindowMinutes:       5,
		SlowdownThreshold:   0.5,
		QuarantineThreshold: 0.8,
		MaxTrackedActors:    2, // small limit to trigger eviction
	}, store)
	ctx := context.Background()

	// Fill to capacity.
	_, _ = tracker.RecordSignal(ctx, AbuseSignal{ActorID: "actor1", SignalType: SignalRateBurst, Severity: 0.3})
	_, _ = tracker.RecordSignal(ctx, AbuseSignal{ActorID: "actor2", SignalType: SignalRateBurst, Severity: 0.3})
	// Adding a third should trigger eviction of the oldest.
	_, _ = tracker.RecordSignal(ctx, AbuseSignal{ActorID: "actor3", SignalType: SignalRateBurst, Severity: 0.3})

	// actor3 should still be tracked.
	score3 := tracker.GetActorScore("actor3")
	if score3 == 0 {
		t.Error("actor3 should have a score after recording signal")
	}
}

// ---------------------------------------------------------------------------
// foldHomoglyph (40% coverage — cover more branches)
// ---------------------------------------------------------------------------

func TestFoldHomoglyph(t *testing.T) {
	cases := []struct {
		input rune
		want  rune
	}{
		{'а', 'a'}, // Cyrillic а
		{'е', 'e'}, // Cyrillic е
		{'о', 'o'}, // Cyrillic о
		{'р', 'p'}, // Cyrillic р
		{'с', 'c'}, // Cyrillic с
		{'у', 'y'}, // Cyrillic у
		{'х', 'x'}, // Cyrillic х
		{'А', 'A'}, // Cyrillic А
		{'В', 'B'}, // Cyrillic В
		{'Е', 'E'}, // Cyrillic Е
		{'К', 'K'}, // Cyrillic К
		{'М', 'M'}, // Cyrillic М
		{'Н', 'H'}, // Cyrillic Н
		{'О', 'O'}, // Cyrillic О
		{'z', 'z'}, // Latin (passthrough)
	}
	for _, tc := range cases {
		got := foldHomoglyph(tc.input)
		if got != tc.want {
			t.Errorf("foldHomoglyph(%U) = %c, want %c", tc.input, got, tc.want)
		}
	}
}

// ---------------------------------------------------------------------------
// stageFromExcess edge cases (context.go)
// ---------------------------------------------------------------------------

func TestStageFromExcess_Boundaries(t *testing.T) {
	// Test exact boundary values.
	if stageFromExcess(1.0) != StageVerbatim {
		t.Error("1.0 should be Verbatim")
	}
	if stageFromExcess(1.01) != StageSelectiveTrim {
		t.Error("1.01 should be SelectiveTrim")
	}
	if stageFromExcess(1.5) != StageSelectiveTrim {
		t.Error("1.5 should be SelectiveTrim")
	}
	if stageFromExcess(1.51) != StageSemanticCompress {
		t.Error("1.51 should be SemanticCompress")
	}
	if stageFromExcess(2.5) != StageSemanticCompress {
		t.Error("2.5 should be SemanticCompress")
	}
	if stageFromExcess(2.51) != StageTopicExtract {
		t.Error("2.51 should be TopicExtract")
	}
	if stageFromExcess(4.01) != StageSkeleton {
		t.Error("4.01 should be Skeleton")
	}
}

// ---------------------------------------------------------------------------
// isSocialFiller additional coverage
// ---------------------------------------------------------------------------

func TestIsSocialFiller_MoreCases(t *testing.T) {
	// Various filler words.
	fillers := []string{"hi", "hey", "thank you", "ok", "okay", "got it", "sure", "yes", "no", "ack", "np"}
	for _, f := range fillers {
		if !isSocialFiller(f) {
			t.Errorf("%q should be filler", f)
		}
	}
	// Non-filler.
	if isSocialFiller("something random") {
		t.Error("non-filler short text should not match")
	}
	// Exactly at length boundary (40 chars).
	long39 := "a]b]c]d]e]f]g]h]i]j]k]l]m]n]o]p]q]r]s" // 39 chars
	if isSocialFiller(long39) {
		t.Error("39-char non-filler string should not match")
	}
}

// ---------------------------------------------------------------------------
// isMemoryOnlyQuery
// ---------------------------------------------------------------------------

func TestIsMemoryOnlyQuery(t *testing.T) {
	positives := []string{
		"what did we discuss yesterday",
		"do you remember the last meeting",
		"last time we talked about refactoring",
		"previously we agreed on the approach",
		"you mentioned earlier that Go is fast",
		"our earlier conversation about testing",
	}
	for _, q := range positives {
		if !isMemoryOnlyQuery(q) {
			t.Errorf("expected memory query: %q", q)
		}
	}

	negatives := []string{
		"how do I deploy",
		"write a test for this",
		"what is Go",
	}
	for _, q := range negatives {
		if isMemoryOnlyQuery(q) {
			t.Errorf("should not be memory query: %q", q)
		}
	}
}

// ---------------------------------------------------------------------------
// countNonSystem
// ---------------------------------------------------------------------------

func TestCountNonSystem(t *testing.T) {
	msgs := []llm.Message{
		{Role: "system", Content: "sys"},
		{Role: "user", Content: "hello"},
		{Role: "assistant", Content: "hi"},
		{Role: "system", Content: "sys2"},
	}
	if got := countNonSystem(msgs); got != 2 {
		t.Errorf("countNonSystem = %d, want 2", got)
	}
	if got := countNonSystem(nil); got != 0 {
		t.Errorf("countNonSystem(nil) = %d, want 0", got)
	}
}

// ---------------------------------------------------------------------------
// Helper
// ---------------------------------------------------------------------------

func strContains(s, substr string) bool {
	return len(s) >= len(substr) && len(substr) > 0 &&
		strHas(s, substr)
}

func strHas(s, sub string) bool {
	for i := 0; i <= len(s)-len(sub); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
