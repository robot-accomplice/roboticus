package channel

import (
	"strings"
	"testing"
)

// Telegram DOES render bullets: a "- "/"* " list marker must become a "•" glyph, not
// fall through to inline conversion which escaped the leading dash to a literal "\-"
// (the operator's 3x-reported /status stray-dash bug). A bold "*" (no trailing space)
// must NOT be mistaken for a list marker.
func TestTelegramConvertLine_RendersBullets(t *testing.T) {
	if got := telegramConvertLine("- a fact"); got != "• a fact" {
		t.Errorf(`"- a fact" must render as a bullet; got %q`, got)
	}
	if got := telegramConvertLine("* another"); got != "• another" {
		t.Errorf(`"* another" must render as a bullet; got %q`, got)
	}
	if got := telegramConvertLine("- x"); strings.Contains(got, `\-`) {
		t.Errorf("the list marker must not survive as an escaped literal dash; got %q", got)
	}
	if got := telegramConvertLine("**bold**"); strings.HasPrefix(got, "• ") {
		t.Errorf("a bold marker must not be mistaken for a bullet; got %q", got)
	}
}
