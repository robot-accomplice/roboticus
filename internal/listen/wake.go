package listen

import (
	"strings"
	"unicode"
)

// MatchWake reports whether transcript begins with the wake phrase and, on a
// hit, returns the remainder with the phrase stripped. Matching is case- and
// punctuation-insensitive but is an EXACT, whole-token PHRASE match anchored at
// the start of the utterance, not a fuzzy or semantic one.
//
// DELIBERATE EXCEPTION to the repository's semantic-over-string-matching rule.
// Everywhere else, matching intent by literal string comparison is an
// anti-pattern to be replaced by an embedder or an LLM judgement. A wake word is
// the one place where a literal token IS the specification: the operator picks a
// trigger phrase precisely so that saying exactly it, and nothing semantically
// near it, starts a turn. Semantic matching here would be a defect (it would
// fire on paraphrases the operator did not choose). This exception is recorded
// in code so a later semantic-matching sweep does not "fix" it into a bug.
// optionalWakeGreetings are single leading greeting tokens tolerated before a
// wake phrase in MatchWakeAny (e.g. "Hey Duncan" when WakePhrase is "Duncan").
var optionalWakeGreetings = map[string]struct{}{
	"hey":  {},
	"hi":   {},
	"ok":   {},
	"okay": {},
	"yo":   {},
}

func MatchWake(transcript, phrase string) (remainder string, matched bool) {
	phraseTokens := tokenize(phrase)
	if len(phraseTokens) == 0 {
		return "", false
	}
	transcriptTokens := tokenize(transcript)
	return matchPhraseAtStart(transcriptTokens, phraseTokens)
}

// MatchWakeAny matches transcript against primary or any alias in aliases,
// tolerating one optional leading greeting token (hey/hi/ok/okay/yo) before
// the phrase so "Hey Duncan, ..." triggers WakePhrase "Duncan".
func MatchWakeAny(transcript, primary string, aliases []string) (remainder string, matched bool) {
	transcriptTokens := tokenize(transcript)
	if len(transcriptTokens) == 0 {
		return "", false
	}
	candidates := make([]string, 0, 1+len(aliases))
	candidates = append(candidates, primary)
	candidates = append(candidates, aliases...)
	for _, cand := range candidates {
		phraseTokens := tokenize(cand)
		if len(phraseTokens) == 0 {
			continue
		}
		if rem, ok := matchPhraseAtStart(transcriptTokens, phraseTokens); ok {
			return rem, true
		}
		if _, isGreeting := optionalWakeGreetings[transcriptTokens[0]]; isGreeting && len(transcriptTokens) > 1 {
			if rem, ok := matchPhraseAtStart(transcriptTokens[1:], phraseTokens); ok {
				return rem, true
			}
		}
	}
	return "", false
}

func matchPhraseAtStart(transcriptTokens, phraseTokens []string) (string, bool) {
	if len(transcriptTokens) < len(phraseTokens) {
		return "", false
	}
	for i, want := range phraseTokens {
		if transcriptTokens[i] != want {
			return "", false
		}
	}
	return strings.Join(transcriptTokens[len(phraseTokens):], " "), true
}

// tokenize lowercases and splits on any non-alphanumeric run, so case and
// punctuation are irrelevant while word boundaries are exact: "Hey, Robot!"
// and "hey robot" tokenize identically, but "robotics" stays one token that
// does not equal "robot".
func tokenize(s string) []string {
	return strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsNumber(r)
	})
}
