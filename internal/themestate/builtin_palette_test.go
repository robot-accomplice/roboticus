package themestate

import (
	"math"
	"strconv"
	"strings"
	"testing"
)

// relativeLuminance follows WCAG 2.x for a #rrggbb colour.
func relativeLuminance(t *testing.T, hex string) float64 {
	t.Helper()
	hex = strings.TrimPrefix(hex, "#")
	if len(hex) != 6 {
		t.Fatalf("colour %q is not #rrggbb", hex)
	}
	var lin [3]float64
	for i := range lin {
		v, err := strconv.ParseUint(hex[2*i:2*i+2], 16, 8)
		if err != nil {
			t.Fatal(err)
		}
		c := float64(v) / 255
		if c <= 0.03928 {
			lin[i] = c / 12.92
		} else {
			lin[i] = math.Pow((c+0.055)/1.055, 2.4)
		}
	}
	return 0.2126*lin[0] + 0.7152*lin[1] + 0.0722*lin[2]
}

func contrast(t *testing.T, a, b string) float64 {
	la, lb := relativeLuminance(t, a), relativeLuminance(t, b)
	return (math.Max(la, lb) + 0.05) / (math.Min(la, lb) + 0.05)
}

// Muted text sits on cards (--surface-2) all over the dashboard. Below WCAG AA (4.5:1) it is
// hard to read; CRT Orange and CRT Green shipped at 3.5 and 4.4.
func TestBuiltinThemes_MutedTextMeetsWCAGAA(t *testing.T) {
	for _, th := range BuiltinThemes() {
		for _, fg := range []string{"--text", "--muted"} {
			if c := contrast(t, th.Variables[fg], th.Variables["--surface-2"]); c < 4.5 {
				t.Errorf("%s: %s on --surface-2 is %.2f:1, want >= 4.5", th.ID, fg, c)
			}
		}
	}
}

// The page draws every builtin theme from these variables alone, so each one must set the
// full token set the first (default) theme sets; a missing token would show the default's colour.
func TestBuiltinThemes_SetEveryToken(t *testing.T) {
	themes := BuiltinThemes()
	for _, th := range themes[1:] {
		for k := range themes[0].Variables {
			if _, ok := th.Variables[k]; !ok {
				t.Errorf("%s does not set %s", th.ID, k)
			}
		}
	}
}

// The dashboard reads font_scope from the themes topic. Without it a display face (Bungee
// Shade) became the body font and running text was unreadable.
func TestCatalogEntry_CarriesFontScope(t *testing.T) {
	for _, th := range BuiltinThemes() {
		if th.FontScope == "" {
			continue
		}
		if got := catalogEntry(th, true)["font_scope"]; got != th.FontScope {
			t.Errorf("%s: themes topic font_scope = %v, want %q", th.ID, got, th.FontScope)
		}
	}
}
