package listen

import "testing"

func TestMatchWake_PhrasePresentReturnsStrippedRemainder(t *testing.T) {
	remainder, matched := MatchWake("Hey Robot what is the weather", "hey robot")
	if !matched {
		t.Fatal("wake phrase at the start must match")
	}
	if remainder != "what is the weather" {
		t.Fatalf("remainder must have the phrase stripped: got %q", remainder)
	}
}

func TestMatchWake_PhraseAbsentDoesNotMatch(t *testing.T) {
	remainder, matched := MatchWake("what is the weather", "hey robot")
	if matched {
		t.Fatal("a transcript without the wake phrase must not match")
	}
	if remainder != "" {
		t.Fatalf("a miss must return no remainder: got %q", remainder)
	}
}

func TestMatchWake_CaseAndPunctuationInsensitive(t *testing.T) {
	remainder, matched := MatchWake("Hey, Robot! open the door", "hey robot")
	if !matched {
		t.Fatal("matching must ignore case and punctuation")
	}
	if remainder != "open the door" {
		t.Fatalf("remainder wrong after punctuation-insensitive match: got %q", remainder)
	}
}

func TestMatchWake_PhraseNotAtStartDoesNotMatch(t *testing.T) {
	// Exact-PHRASE, anchored at the utterance start: the wake word triggers a
	// turn, it is not a mid-sentence keyword search.
	_, matched := MatchWake("please hey robot help", "hey robot")
	if matched {
		t.Fatal("the wake phrase must anchor at the start, not match mid-utterance")
	}
}

func TestMatchWake_PhraseOnlyReturnsEmptyRemainder(t *testing.T) {
	remainder, matched := MatchWake("Hey Robot.", "hey robot")
	if !matched {
		t.Fatal("the bare wake phrase must match")
	}
	if remainder != "" {
		t.Fatalf("a bare wake phrase must leave no remainder: got %q", remainder)
	}
}

func TestMatchWake_PartialTokenIsNotAMatch(t *testing.T) {
	// "robotics" starts with "robot" but is a different word: an exact phrase
	// match is on whole tokens, not a prefix of a longer word.
	_, matched := MatchWake("Hey Robotics team", "hey robot")
	if matched {
		t.Fatal("a longer word that merely starts with the phrase must not match")
	}
}

func TestMatchWakeAny_LeadingGreetingAndAliases(t *testing.T) {
	rem, ok := MatchWakeAny("Hey Duncan, what time is it?", "Duncan", nil)
	if !ok || rem != "what time is it" {
		t.Fatalf("leading greeting failed: ok=%v rem=%q", ok, rem)
	}
	rem, ok = MatchWakeAny("Okay Duncan", "Duncan", nil)
	if !ok || rem != "" {
		t.Fatalf("bare leading greeting failed: ok=%v rem=%q", ok, rem)
	}
	rem, ok = MatchWakeAny("Dunkin check the weather", "Duncan", []string{"dunkin"})
	if !ok || rem != "check the weather" {
		t.Fatalf("alias match failed: ok=%v rem=%q", ok, rem)
	}
	if _, ok := MatchWakeAny("please Duncan help", "Duncan", nil); ok {
		t.Fatal("non-greeting prefix must not match")
	}
}
