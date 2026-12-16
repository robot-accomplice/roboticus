package api

import (
	"strings"
	"testing"

	"kopos/internal/themestate"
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
