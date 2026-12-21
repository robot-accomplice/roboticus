package api

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// TestDashboardSettingsTooltips_NoDuplicateKeys guards KOP-164: duplicate keys in
// window.fieldTooltips silently drop the earlier tooltip (e.g. Providers timeout_seconds
// rendering the Approvals description).
func TestDashboardSettingsTooltips_NoDuplicateKeys(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("dashboard", "pages", "settings.js"))
	if err != nil {
		t.Fatalf("read settings.js: %v", err)
	}
	src := string(raw)
	start := strings.Index(src, "window.fieldTooltips = {")
	if start < 0 {
		t.Fatal("window.fieldTooltips declaration not found in settings.js")
	}
	end := strings.Index(src[start:], "\n          };")
	if end < 0 {
		t.Fatal("window.fieldTooltips closing brace not found in settings.js")
	}
	block := src[start : start+end]

	keyRe := regexp.MustCompile(`(?m)^\s*'([^']+)'\s*:`)
	seen := map[string]int{}
	for _, m := range keyRe.FindAllStringSubmatch(block, -1) {
		k := m[1]
		seen[k]++
		if seen[k] > 1 {
			t.Errorf("duplicate tooltip key %q in window.fieldTooltips", k)
		}
	}
	for _, want := range []string{"memory.embedding_model", "mcp.url", "approvals.timeout_seconds", "timeout_seconds", "url", "embedding_model"} {
		if seen[want] != 1 {
			t.Errorf("expected tooltip key %q once, found %d", want, seen[want])
		}
	}
}

// TestDashboardTimestampRegex_AnchorsBothAlternatives guards KOP-164: the UTC suffix check
// must anchor [zZ] to end-of-string as well as [+-]HH:MM.
func TestDashboardTimestampRegex_AnchorsBothAlternatives(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("dashboard", "index.html"))
	if err != nil {
		t.Fatalf("read index.html: %v", err)
	}
	src := string(raw)
	if strings.Contains(src, `/[zZ]|[+-]\d\d:\d\d$/`) {
		t.Fatal("index.html contains ungrouped /[zZ]|[+-]\\d\\d:\\d\\d$/ alternation bug")
	}
	if !strings.Contains(src, `/([zZ]|[+-]\d\d:\d\d)$/`) {
		t.Fatal("index.html missing grouped /([zZ]|[+-]\\d\\d:\\d\\d)$/ timestamp suffix regex")
	}
}

// TestDashboardAccessibility_SidebarHelpIsKeyboardAccessible guards KOP-165:
// the sidebar Help role="button" link must be keyboard-focusable and respond to Enter/Space.
func TestDashboardAccessibility_SidebarHelpIsKeyboardAccessible(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("dashboard", "index.html"))
	if err != nil {
		t.Fatalf("read index.html: %v", err)
	}
	src := string(raw)
	if !strings.Contains(src, `id="sidebar-help-open" role="button" tabindex="0"`) {
		t.Fatal("sidebar-help-open must include tabindex=\"0\" for keyboard focus")
	}
	if !strings.Contains(src, `sbOpen.addEventListener('keydown'`) {
		t.Fatal("sidebar-help-open must bind a keydown handler for Enter/Space activation")
	}
}
