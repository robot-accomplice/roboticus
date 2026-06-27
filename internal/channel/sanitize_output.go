package channel

import "strings"

// stripControlChars removes non-printable control characters from outbound
// content so they never reach a channel's serialization/transport layer.
//
// Weak models (e.g. phi4-mini) sometimes emit raw C0 control bytes in their
// answer text. Those bytes corrupt downstream channel/JSON serialization and
// render as garbage in the user's channel. This is the central, platform-neutral
// scrub: it runs in preprocess(), which every Formatter.Format() invokes first,
// so all channels inherit it.
//
// Stripped: C0 controls U+0000–U+0008, U+000B, U+000C, U+000E–U+001F, U+007F
// (DEL), and C1 controls U+0080–U+009F.
//
// Preserved byte-for-byte: tab (U+0009), newline (U+000A), carriage return
// (U+000D), and all printable ASCII, Unicode, and emoji. Operates on runes, so
// multibyte UTF-8 sequences are never split and the output is valid UTF-8.
func stripControlChars(s string) string {
	if !strings.ContainsFunc(s, isStrippedControl) {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if isStrippedControl(r) {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// isStrippedControl reports whether r is a control character that must be
// removed from outbound content. Legitimate whitespace (\t, \n, \r) is kept.
func isStrippedControl(r rune) bool {
	if r == '\t' || r == '\n' || r == '\r' {
		return false
	}
	return r <= 0x1F || (r >= 0x7F && r <= 0x9F)
}
