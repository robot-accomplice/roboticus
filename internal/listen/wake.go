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
func MatchWake(transcript, phrase string) (remainder string, matched bool) {
	phraseTokens := tokenize(phrase)
	if len(phraseTokens) == 0 {
		return "", false
	}
	transcriptTokens := tokenize(transcript)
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
