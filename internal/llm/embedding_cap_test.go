package llm

import (
	"strings"
	"testing"
	"unicode/utf8"
)

// TestCapLocalEmbedInputs pins the F4 fix: oversize local-embedder inputs are
// truncated to the context budget (rune-safe, logged) instead of 500'ing into a
// silent n-gram degrade; short inputs are untouched.
func TestCapLocalEmbedInputs(t *testing.T) {
	short := "search_document: a short memory entry"
	long := "search_document: " + strings.Repeat("x", localEmbedMaxInputChars+500)

	out := capLocalEmbedInputs([]string{short, long})

	if out[0] != short {
		t.Errorf("short input must be untouched; got %q", out[0])
	}
	if got := len([]rune(out[1])); got != localEmbedMaxInputChars {
		t.Errorf("oversize input must be truncated to %d runes; got %d", localEmbedMaxInputChars, got)
	}

	// Rune-safe: a multibyte char at the boundary must not be split into invalid UTF-8.
	multibyte := strings.Repeat("é", localEmbedMaxInputChars+10) // 'é' = 2 bytes, 1 rune
	got := capLocalEmbedInputs([]string{multibyte})[0]
	if len([]rune(got)) != localEmbedMaxInputChars {
		t.Errorf("rune-safe truncation expected %d runes; got %d", localEmbedMaxInputChars, len([]rune(got)))
	}
	if !utf8.ValidString(got) {
		t.Error("truncation produced invalid UTF-8")
	}
}
