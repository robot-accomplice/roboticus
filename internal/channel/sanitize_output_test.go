package channel

import (
	"strings"
	"testing"
	"unicode/utf8"
)

// TestStripControlChars proves WHY this scrub exists: weak models can emit raw
// C0/C1/DEL control bytes that corrupt downstream channel serialization. The
// scrub must remove every such control char while preserving legitimate
// whitespace and all printable/Unicode/emoji content byte-for-byte. Each case
// below is intentionally chosen so the test fails if the sanitizer ever stops
// stripping a specific control char or starts mangling preserved content.
func TestStripControlChars(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		// (a) embedded control chars are removed.
		{"strip U+0001 SOH", "ab\x01cd", "abcd"},
		{"strip U+0007 BEL", "ab\x07cd", "abcd"},
		{"strip U+001F US", "ab\x1fcd", "abcd"},
		{"strip U+007F DEL", "ab\x7fcd", "abcd"},
		{"strip U+0000 NUL", "ab\x00cd", "abcd"},
		{"strip U+000B VT", "ab\x0bcd", "abcd"},
		{"strip U+000C FF", "ab\x0ccd", "abcd"},
		{"strip C1 U+0080", "ab\u0080cd", "abcd"},
		{"strip C1 U+009F", "ab\u009fcd", "abcd"},
		{"strip mixed run", "\x01a\x07b\x1fc\x7fde", "abcde"},

		// (b) legitimate whitespace survives.
		{"keep tab", "a\tb", "a\tb"},
		{"keep newline", "a\nb", "a\nb"},
		{"keep carriage return", "a\rb", "a\rb"},
		{"keep all three whitespace", "a\t\n\rb", "a\t\n\rb"},

		// (c) Unicode + emoji survive unchanged.
		{"keep unicode", "café résumé naïve", "café résumé naïve"},
		{"keep emoji", "ship it 🚀✅🤖", "ship it 🚀✅🤖"},
		{"keep cjk", "日本語のテキスト", "日本語のテキスト"},
		{"emoji adjacent to stripped control", "x\x01🚀y", "x🚀y"},

		// (d) clean ASCII is byte-for-byte identical.
		{"clean ascii", "Hello, world! 123", "Hello, world! 123"},
		{"empty string", "", ""},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := stripControlChars(tc.in)
			if got != tc.want {
				t.Fatalf("stripControlChars(%q) = %q, want %q", tc.in, got, tc.want)
			}
			if !utf8.ValidString(got) {
				t.Fatalf("stripControlChars(%q) produced invalid UTF-8: %q", tc.in, got)
			}
		})
	}
}

// TestStripControlChars_NoControlRemains is the exhaustive guard: after the
// scrub, no stripped control rune may remain in the output. This fails if the
// sanitizer's rune range ever regresses.
func TestStripControlChars_NoControlRemains(t *testing.T) {
	var sb strings.Builder
	for r := rune(0); r <= 0x9F; r++ {
		sb.WriteRune('a')
		sb.WriteRune(r)
	}
	out := stripControlChars(sb.String())
	for _, r := range out {
		if isStrippedControl(r) {
			t.Fatalf("output still contains stripped control U+%04X", r)
		}
	}
	// \t \n \r must have survived.
	for _, keep := range []rune{'\t', '\n', '\r'} {
		if !strings.ContainsRune(out, keep) {
			t.Fatalf("preserved whitespace U+%04X was incorrectly stripped", keep)
		}
	}
}

// TestPreprocessStripsControlChars proves the scrub is wired into the central
// preprocess() seam that every Formatter.Format() invokes first, so all
// channels inherit it. WebFormatter is the closest to a passthrough, so it best
// isolates the control-char removal from platform-specific markdown transforms.
func TestPreprocessStripsControlChars(t *testing.T) {
	in := "answer\x07 with\x01 control\x1f bytes\x7f"
	got := (&WebFormatter{}).Format(in)
	if strings.ContainsFunc(got, isStrippedControl) {
		t.Fatalf("WebFormatter.Format left control chars in output: %q", got)
	}
	if got != "answer with control bytes" {
		t.Fatalf("WebFormatter.Format(%q) = %q, want %q", in, got, "answer with control bytes")
	}
}
