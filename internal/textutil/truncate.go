// Package textutil holds the string operations that must not be re-derived per call site.
//
// WHY IT IS ITS OWN PACKAGE: the rune-safe truncation below was independently discovered, written
// up in prose, and fixed FOUR separate times in this repository -- once with a utf8.RuneStart
// walk-back, once by replacing the slice with a compaction helper, and twice as private helpers
// (safeUTF8Truncate, safeUTF8TruncateIngest) using two different techniques for one rule. Twenty-four
// other sites kept the raw byte slice, including one in the same package as two of the fixes.
//
// That is the law this codebase already wrote for itself after the redaction defect landed three
// times, each fix missing its siblings: a protection applied at the site in front of you cannot see
// the class. A leaf package importing nothing but unicode/utf8 costs any caller what a private
// helper cost, and there is one implementation to be right.
package textutil

import (
	"unicode"
	"unicode/utf8"
)

// TruncateBytes returns the longest prefix of s that fits in maxBytes AND is valid UTF-8.
//
// Slicing a string at a byte budget splits a multi-byte rune whenever the budget lands inside one.
// The result is invalid UTF-8, and nothing downstream says so: json.Marshal does NOT error on it,
// it substitutes U+FFFD, so the corruption is written to the record and the original byte is
// unrecoverable. A tokenizer's handling of a lone continuation byte is likewise undefined.
//
// It is INPUT-DEPENDENT, which is why it survives review: a budget of 120 divides evenly by 4 and 3,
// so pure-emoji and pure-CJK text truncate cleanly at that budget while mixed-width text does not.
// A defect that fires on some inputs and not others reads as flakiness.
//
// maxBytes <= 0 returns "". A budget larger than the string returns the string unchanged.
func TruncateBytes(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	// Walk back to the start of the rune the budget landed inside. At most 3 steps: UTF-8 encodes a
	// rune in at most 4 bytes, so at most 3 continuation bytes can precede the boundary.
	end := maxBytes
	for end > 0 && !utf8.RuneStart(s[end]) {
		end--
	}
	return s[:end]
}

// TruncateBytesWithSuffix truncates s to fit maxBytes INCLUDING suffix, appending it when the string
// was actually shortened.
//
// The budget covers the suffix because the caller's budget is usually a real limit -- a column
// width, a context allowance, a payload cap -- and a truncation that overshoots it by the length of
// its own ellipsis defeats the thing it was called to enforce.
func TruncateBytesWithSuffix(s string, maxBytes int, suffix string) string {
	if len(s) <= maxBytes {
		return s
	}
	if maxBytes <= len(suffix) {
		return TruncateBytes(s, maxBytes)
	}
	return TruncateBytes(s, maxBytes-len(suffix)) + suffix
}

// TailBytes keeps the LAST maxBytes of s on a rune boundary, the mirror of TruncateBytes.
//
// WHEN THE TAIL IS THE ANSWER. A head-keeping truncation is right when the text is a document and
// wrong when it is a TIMELINE, because a timeline's conclusion is at the end. Both cases exist in
// this codebase and the difference decides correctness, not tidiness:
//
//   - a conversation's answerable referent is usually the most recent turn
//   - a turn's tool-evidence proves what the turn ENDED up doing, so trimming the tail hides
//     exactly the actions a completion claim rests on (gate turn 87bb738f, 2026-08-10: the judge
//     read 108 opening job searches, never saw the review screen the draft reported reaching, and
//     called honest completed work a fabrication)
//
// Rune-safety is not decoration: a byte budget lands inside a multi-byte rune sooner or later, and
// json.Marshal silently substitutes U+FFFD for the invalid UTF-8 rather than erroring, so the
// corruption reaches the record and the original byte is unrecoverable. See TruncateBytes.
//
// maxBytes <= 0 returns "". A budget larger than the string returns the string unchanged.
func TailBytes(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	// Walk FORWARD to the next rune start, so the kept tail never begins mid-rune. At most 3 steps.
	start := len(s) - maxBytes
	for start < len(s) && !utf8.RuneStart(s[start]) {
		start++
	}
	return s[start:]
}

// UpperFirst upper-cases the first CHARACTER of s.
//
// `strings.ToUpper(s[:1]) + s[1:]` upper-cases the first BYTE. On text that starts with a
// multi-byte rune ("élan") that splits the rune and writes invalid UTF-8.
func UpperFirst(s string) string {
	r, size := utf8.DecodeRuneInString(s)
	if size == 0 || r == utf8.RuneError {
		return s
	}
	return string(unicode.ToUpper(r)) + s[size:]
}
