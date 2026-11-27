package api

import (
	"strings"
	"testing"
	"testing/fstest"
)

// The browser must get one self-contained page: a marker left in the served HTML would ship a
// hole where the CSS or JS should be.
func TestDashboard_AssembledPageHasNoMarkers(t *testing.T) {
	for _, p := range dashboardParts {
		if strings.Contains(dashboardHTML, p.marker) {
			t.Errorf("served dashboard still contains marker %q", p.marker)
		}
	}
	if !strings.Contains(dashboardHTML, "<style>\n    :root, [data-theme=\"ai-purple\"] {") {
		t.Error("dashboard.css is not inside the <style> block")
	}
}

// The part replaces the marker line exactly, so the served bytes match the pre-split page.
func TestAssembleDashboard_ReplacesMarkerLineExactly(t *testing.T) {
	fsys := fstest.MapFS{
		"dashboard/index.html":    {Data: []byte("<style>\n/*@css*/\n</style>\n")},
		"dashboard/dashboard.css": {Data: []byte("  a { b: c; }\n")},
	}
	if got, want := assembleDashboard(fsys), "<style>\n  a { b: c; }\n</style>\n"; got != want {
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
			assembleDashboard(fsys)
		})
	}
}
