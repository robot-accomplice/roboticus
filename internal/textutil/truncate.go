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

import "unicode/utf8"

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
