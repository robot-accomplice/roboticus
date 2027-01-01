package api

import (
	"strings"
	"testing"

	"roboticus/internal/themestate"
)

// A theme setting that the page never reads does nothing, with no error anywhere. Three did
// that for months: --crt-scanline (the CSS read --crt-scanline-opacity, which no theme set),
// --text-glow, and the noise/scanlines/glow textures (the page draws only body and surface).

func allThemes() []themestate.ThemeManifest {
	return append(themestate.BuiltinThemes(), themestate.CatalogThemes()...)
}

func TestDashboard_EveryThemeVariableIsRead(t *testing.T) {
	page := assembleDashboard(dashboardFS, dashboardParts)
	for _, th := range allThemes() {
		for name := range th.Variables {
			// Read in CSS as var(--x) or var(--x, fallback); read in script by its quoted name.
			if strings.Contains(page, "var("+name+")") || strings.Contains(page, "var("+name+",") ||
				strings.Contains(page, "'"+name+"'") {
				continue
			}
			t.Errorf("theme %s sets %s, but the page never reads it", th.ID, name)
		}
	}
}

func TestDashboard_EveryThemeTextureIsDrawn(t *testing.T) {
	page := assembleDashboard(dashboardFS, dashboardParts)
	for _, th := range allThemes() {
		for slot := range th.Textures {
			if !strings.Contains(page, "textures."+slot) {
				t.Errorf("theme %s has a %q texture, but the page draws no such texture", th.ID, slot)
			}
		}
	}
}

// A colour from one palette written into the page shows in every theme. When the default
// became light, 130 such literals (the old violet accent, its navy panels, white overlays
// and an --accent-rgb that no theme ever set) would have drawn dark patches and violet tints
// on a light page. Translucent palette colours must be color-mix() of a theme variable.
// Hex values stay legal: the page uses them as fallbacks (`|| '#c180ff'`) and as fixed
// category colours.
func TestDashboard_NoPaletteColourOutsideTheThemes(t *testing.T) {
	page := assembleDashboard(dashboardFS, dashboardParts) // the source, before theme CSS is injected
	for _, lit := range []string{
		"193,128,255", "253,111,133", "125,233,255", "222,229,255", "155,170,214",
		"6,14,32", "8,19,41", "12,25,52", "255,255,255", "--accent-rgb",
	} {
		if strings.Contains(strings.ReplaceAll(page, " ", ""), lit) {
			t.Errorf("the page hard-codes %s: use color-mix(in srgb, var(--token) N%%, transparent)", lit)
		}
	}
}
