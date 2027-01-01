package pipeline

import (
	"strings"
	"testing"

	"roboticus/internal/llm"
	"roboticus/internal/pipeline/classify"
)

// leansOn builds a lean function that answers true for the listed turns and
// records every turn it was asked about, so a test can assert the embed budget
// and not just the answer.
func leansOn(asked *[]string, live ...string) liveWebLean {
	set := make(map[string]bool, len(live))
	for _, s := range live {
		set[s] = true
	}
	return func(turn string) bool {
		*asked = append(*asked, turn)
		return set[turn]
	}
}

func userTurns(contents ...string) []llm.Message {
	out := make([]llm.Message, 0, len(contents)*2)
	for _, c := range contents {
		out = append(out, llm.Message{Role: "user", Content: c})
		out = append(out, llm.Message{Role: "assistant", Content: "ack"})
	}
	return out
}

func TestResolvePriorLiveWebTurn_StopsAtTheNearestLiveWebTurn(t *testing.T) {
	msgs := userTurns(
		"what is the current weather in Geneva?",
		"summarize what we agreed",
		"and tomorrow?",
	)
	var asked []string
	got := resolvePriorLiveWebTurn(leansOn(&asked, "what is the current weather in Geneva?"), "and tomorrow?", msgs)
	if got != "what is the current weather in Geneva?" {
		t.Fatalf("expected the nearest live-web turn, got %q", got)
	}
	// The walk must stop at the hit. Asking about turns older than the hit would
	// spend embed calls on text that cannot change the answer.
	if len(asked) != 2 {
		t.Fatalf("expected 2 lean checks (the non-web turn, then the hit), got %d: %v", len(asked), asked)
	}
}

func TestResolvePriorLiveWebTurn_SkipsTheCurrentTurnOnlyOnce(t *testing.T) {
	// The same text asked twice: the earlier instance is a legitimate prior turn.
	// Skipping every copy would lose inheritance for a repeated question.
	repeated := "what is the current weather in Geneva?"
	msgs := userTurns(repeated, repeated)
	var asked []string
	if got := resolvePriorLiveWebTurn(leansOn(&asked, repeated), repeated, msgs); got != repeated {
		t.Fatalf("expected the earlier instance of the repeated turn, got %q", got)
	}
}

func TestResolvePriorLiveWebTurn_StopsAtTheLookbackCap(t *testing.T) {
	// One live-web turn sits just beyond the cap. The PR states a worst case of
	// maxPriorLiveWebLookback embed calls per turn; without this test the cap is
	// a comment, not a bound.
	old := "what is the current weather in Geneva?"
	contents := []string{old}
	for i := 0; i < maxPriorLiveWebLookback; i++ {
		contents = append(contents, "filler turn "+string(rune('a'+i)))
	}
	msgs := append(userTurns(contents...), llm.Message{Role: "user", Content: "and tomorrow?"})

	var asked []string
	if got := resolvePriorLiveWebTurn(leansOn(&asked, old), "and tomorrow?", msgs); got != "" {
		t.Fatalf("a live-web turn beyond the lookback cap must not be inherited, got %q", got)
	}
	if len(asked) != maxPriorLiveWebLookback {
		t.Fatalf("expected at most %d lean checks, got %d: %v", maxPriorLiveWebLookback, len(asked), asked)
	}
}

func TestResolvePriorLiveWebTurn_AsksAboutRepeatedTextOnce(t *testing.T) {
	// A repeated question must not be embedded once per occurrence: the lookback
	// budget is there to bound embed calls, not message count.
	repeated := "summarize what we agreed"
	msgs := userTurns(repeated, repeated, repeated)
	var asked []string
	resolvePriorLiveWebTurn(leansOn(&asked), "and tomorrow?", msgs)
	if len(asked) != 1 {
		t.Fatalf("expected duplicate turn text to be checked once, got %d: %v", len(asked), asked)
	}
}

func TestResolvePriorLiveWebTurn_TakesAnExplicitURLWithoutEmbedding(t *testing.T) {
	// A literal URL is the unambiguous web signal. Paying an embed call to
	// rediscover it is waste, and the head could still abstain on it.
	withURL := "pull the numbers from https://status.example.com"
	msgs := userTurns(withURL)
	var asked []string
	if got := resolvePriorLiveWebTurn(leansOn(&asked), "and tomorrow?", msgs); got != withURL {
		t.Fatalf("expected the explicit-URL turn, got %q", got)
	}
	if len(asked) != 0 {
		t.Fatalf("an explicit-URL turn must not be embedded, got %v", asked)
	}
}

func TestShouldInheritPriorLiveWeb_GatesBeforeAnyEmbedding(t *testing.T) {
	sess := NewSession("gate", "duncan", "Duncan")
	if shouldInheritPriorLiveWeb("Hello Duncan, how are you?", sess) {
		t.Fatal("a greeting is not a continuation; it must not spend embed calls")
	}
	if !shouldInheritPriorLiveWeb("I think we have our wires crossed. I asked for Meyrin.", sess) {
		t.Fatal("a correction turn must be a continuation candidate")
	}
	sess.SetTurnClassificationMargins(0, classify.TurnTopicShiftThreshold)
	if shouldInheritPriorLiveWeb("I think we have our wires crossed. I asked for Meyrin.", sess) {
		t.Fatal("a recorded topic shift must break inheritance before the walk")
	}
	if shouldInheritPriorLiveWeb("anything", nil) {
		t.Fatal("a nil session must not be walked")
	}

	// KOP-24: Semantic continuity extends inheritance to elliptical follow-ups
	// that carry none of the lexical correction/dataset keywords.
	elliptical := NewSession("elliptical", "duncan", "Duncan")
	if shouldInheritPriorLiveWeb("what about tomorrow?", elliptical) {
		t.Fatal("unclassified elliptical turn must not inherit without continuity signal")
	}
	elliptical.SetTurnLeansPriorContext(true)
	if !shouldInheritPriorLiveWeb("what about tomorrow?", elliptical) {
		t.Fatal("semantic continuity must allow elliptical follow-up to inherit live-web context")
	}
	elliptical.SetTurnClassificationMargins(0, classify.TurnTopicShiftThreshold)
	if shouldInheritPriorLiveWeb("what about tomorrow?", elliptical) {
		t.Fatal("a semantic topic shift must still break inheritance even when continuity is set")
	}
}

func TestEffectiveTurnPolicyContent_AppendsTheResolvedPriorTurn(t *testing.T) {
	sess := NewSession("apply", "duncan", "Duncan")
	content := "and tomorrow?"
	if got := EffectiveTurnPolicyContent(content, sess); got != content {
		t.Fatalf("with no resolved prior turn the content must pass through, got %q", got)
	}
	sess.SetPriorLiveWebTurn("what is the current weather in Geneva?")
	got := EffectiveTurnPolicyContent(content, sess)
	if !strings.Contains(got, priorLiveInfoPolicyNote) || !strings.Contains(got, "weather in Geneva") {
		t.Fatalf("expected the resolved prior turn to be appended, got %q", got)
	}
}

// resolvedPolicyContent runs the decomposition-time resolution that
// stageDecomposition performs, with the embedder head stubbed by leansOn, and
// returns the policy content that follows from it. Policy tests use it so they
// keep asserting inheritance end to end now that EffectiveTurnPolicyContent is
// a plain append over the value the pipeline resolved.
func resolvedPolicyContent(sess *Session, content string, live ...string) string {
	var asked []string
	prior := ""
	if shouldInheritPriorLiveWeb(content, sess) {
		prior = resolvePriorLiveWebTurn(leansOn(&asked, live...), content, sess.Messages())
	}
	sess.SetPriorLiveWebTurn(prior)
	return EffectiveTurnPolicyContent(content, sess)
}
