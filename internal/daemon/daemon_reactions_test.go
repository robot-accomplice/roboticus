package daemon

import (
	"context"
	"errors"
	"testing"
	"time"

	"roboticus/internal/core"
)

func TestInferReplyEmotion_ClassifiesOutcomesDeterministically(t *testing.T) {
	if got := InferReplyEmotion("", errors.New("boom")); got != "sad" {
		t.Fatalf("error turn = %q, want sad", got)
	}
	if got := InferReplyEmotion("The build failed with exit code 1.", nil); got != "sad" {
		t.Fatalf("failure reply = %q, want sad", got)
	}
	if got := InferReplyEmotion("Warning: disk is almost full.", nil); got != "worried" {
		t.Fatalf("warning reply = %q, want worried", got)
	}
	if got := InferReplyEmotion("Could you clarify which calendar you meant?", nil); got != "confused" {
		t.Fatalf("clarification reply = %q, want confused", got)
	}
	if got := InferReplyEmotion("All tests pass and zero errors.", nil); got != "proud" {
		t.Fatalf("proud reply = %q, want proud", got)
	}
	if got := InferReplyEmotion("Done! Everything succeeded.", nil); got != "excited" {
		t.Fatalf("celebratory reply = %q, want excited", got)
	}
	if got := InferReplyEmotion("Haha, nice catch.", nil); got != "amused" {
		t.Fatalf("amused reply = %q, want amused", got)
	}
	if got := InferReplyEmotion("Want me to check the logs?", nil); got != "curious" {
		t.Fatalf("question reply = %q, want curious", got)
	}
	if got := InferReplyEmotion("The weather in Abu Dhabi is 26 degrees.", nil); got != "happy" {
		t.Fatalf("normal reply = %q, want happy", got)
	}
}

func TestMicroReact_EnforcesCooldown(t *testing.T) {
	microReactionMu.Lock()
	delete(microReactionLast, "test_cooldown_kind")
	microReactionMu.Unlock()

	d := &Daemon{}
	if !d.microReact(context.Background(), "test_cooldown_kind", "happy", "", time.Minute) {
		t.Fatal("first micro-reaction should fire")
	}
	if d.microReact(context.Background(), "test_cooldown_kind", "happy", "", time.Minute) {
		t.Fatal("second micro-reaction within cooldown must be suppressed")
	}
}

func TestArrivalMicroGreeting_UsesTimeOfDay(t *testing.T) {
	morn := time.Date(2026, 12, 31, 8, 0, 0, 0, time.UTC)
	if got := arrivalMicroGreeting("Jon", morn); got != "Good morning, Jon." {
		t.Fatalf("morning greeting = %q", got)
	}
	aft := time.Date(2026, 12, 31, 14, 0, 0, 0, time.UTC)
	if got := arrivalMicroGreeting("Jon", aft); got != "Welcome back, Jon." {
		t.Fatalf("afternoon greeting = %q", got)
	}
	eve := time.Date(2026, 12, 31, 20, 0, 0, 0, time.UTC)
	if got := arrivalMicroGreeting("Jon", eve); got != "Good evening, Jon." {
		t.Fatalf("evening greeting = %q", got)
	}
}

func TestResolveEyeTheme_AutoMatchesPersonality(t *testing.T) {
	if got := ResolveEyeTheme("serious", nil); got != EyeThemeSerious {
		t.Fatalf("explicit override = %q, want serious", got)
	}
	if got := ResolveEyeTheme("", nil); got != EyeThemeRobotic {
		t.Fatalf("default theme = %q, want robotic", got)
	}
	duncan := &core.OsConfig{}
	duncan.Voice.Humor = "dry"
	duncan.Voice.Verbosity = "concise"
	if got := ResolveEyeTheme("", duncan); got != EyeThemeRobotic {
		t.Fatalf("default persona = %q, want robotic", got)
	}
	formal := &core.OsConfig{}
	formal.Voice.Formality = "formal"
	if got := ResolveEyeTheme("", formal); got != EyeThemeSerious {
		t.Fatalf("formal persona = %q, want serious", got)
	}
	friendly := &core.OsConfig{}
	friendly.Voice.PromptText = "Be playful and cheerful like Rocky."
	if got := ResolveEyeTheme("", friendly); got != EyeThemeFriendly {
		t.Fatalf("playful persona = %q, want friendly", got)
	}
}
