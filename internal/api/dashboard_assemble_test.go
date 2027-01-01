package api

import (
	"regexp"
	"strings"
	"testing"
	"testing/fstest"

	"roboticus/internal/themestate"
)

// The browser must get one self-contained page: a marker left in the served HTML would ship a
// hole where the CSS or JS should be.
func TestDashboard_AssembledPageHasNoMarkers(t *testing.T) {
	for _, p := range dashboardParts {
		if strings.Contains(dashboardHTML, p.marker) {
			t.Errorf("served dashboard still contains marker %q", p.marker)
		}
	}
	for _, m := range []string{dashboardThemesCSSMarker, dashboardThemesJSONMarker, dashboardDefaultThemeMarker} {
		if strings.Contains(dashboardHTML, m) {
			t.Errorf("served dashboard still contains marker %q", m)
		}
	}
	if !strings.Contains(dashboardHTML, "<style>\n:root, [data-theme=\""+themestate.DefaultThemeID+"\"] {") {
		t.Error("the builtin palettes are not at the top of the <style> block")
	}
}

// cssOnly is a one-part list for the fake pages below.
var cssOnly = []dashboardPart{{"/*@css*/\n", "dashboard/dashboard.css"}}

// The part replaces the marker line exactly, so the served bytes match the pre-split page.
func TestAssembleDashboard_ReplacesMarkerLineExactly(t *testing.T) {
	fsys := fstest.MapFS{
		"dashboard/index.html":    {Data: []byte("<style>\n/*@css*/\n</style>\n")},
		"dashboard/dashboard.css": {Data: []byte("  a { b: c; }\n")},
	}
	if got, want := assembleDashboard(fsys, cssOnly), "<style>\n  a { b: c; }\n</style>\n"; got != want {
		t.Fatalf("assembleDashboard() = %q, want %q", got, want)
	}
}

// A missing or doubled marker is a build defect. It must stop the process at init, not serve a
// page without styles or with them twice.
func TestAssembleDashboard_PanicsOnBadMarkerCount(t *testing.T) {
	for name, index := range map[string]string{
		"missing": "<style>\n</style>\n",
		"twice":   "/*@css*/\n/*@css*/\n",
	} {
		t.Run(name, func(t *testing.T) {
			fsys := fstest.MapFS{
				"dashboard/index.html":    {Data: []byte(index)},
				"dashboard/dashboard.css": {Data: []byte("x\n")},
			}
			defer func() {
				if recover() == nil {
					t.Fatal("assembleDashboard did not panic")
				}
			}()
			assembleDashboard(fsys, cssOnly)
		})
	}
}

// The builtin palettes have one source, the Go theme catalog. dashboard.css and the page script
// each carried their own copy with different colours, and the themes topic then overwrote the
// page palette with the Go one a moment after load.
func TestDashboard_BuiltinPalettesHaveOneSource(t *testing.T) {
	css := mustReadDashboardFile(dashboardFS, "dashboard/dashboard.css")
	// Animation keyframes (the psychedelic accent cycle) may move a token; palettes may not.
	static := regexp.MustCompile(`@keyframes[^{]*\{(?:[^{}]*\{[^{}]*\})*[^{}]*\}`).ReplaceAllString(css, "")
	for _, token := range []string{"--bg:", "--accent:", "--text:", "--muted:"} {
		if strings.Contains(static, token) {
			t.Errorf("dashboard.css sets theme token %s; it comes from themestate", token)
		}
	}
	page := assembleDashboard(dashboardFS, dashboardParts) // index.html with its page files, before the theme catalog goes in
	if strings.Contains(page, "'--accent':") {
		t.Error("the page script carries its own builtin palette; it comes from themestate")
	}
}
