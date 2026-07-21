package agent

import (
	"strings"
	"testing"
)

// sectionsJoined runs the dynamic-section builder and returns the concatenation, for substring checks.
func sectionsJoined(cfg PromptConfig) string {
	return strings.Join(buildDynamicTargetedSections(cfg), "\n")
}

// TestWebActuation_NativePrimaryFallbackSteering proves the native-primary / MCP-fallback directive is
// emitted ONLY when an MCP browser provider (e.g. the Playwright MCP) shares the surface with the
// native browser tools — the exact condition that caused the prod run to reach for Playwright first
// and overflow. With no MCP browser tool present, the base Web Actuation guidance stands alone.
func TestWebActuation_NativePrimaryFallbackSteering(t *testing.T) {
	withMCP := sectionsJoined(PromptConfig{
		ToolNames: []string{"browser_read_page", "browser_click", "mcp__playwright__browser_snapshot"},
	})
	if !strings.Contains(withMCP, "## Web Actuation") {
		t.Fatal("Web Actuation section must be present when browser_read_page is on the surface")
	}
	if !strings.Contains(withMCP, "FALLBACK") || !strings.Contains(withMCP, "PRIMARY") {
		t.Fatalf("native-primary / MCP-fallback steering must appear when an MCP browser tool is present:\n%s", withMCP)
	}

	nativeOnly := sectionsJoined(PromptConfig{
		ToolNames: []string{"browser_read_page", "browser_click", "browser_type"},
	})
	if !strings.Contains(nativeOnly, "## Web Actuation") {
		t.Fatal("Web Actuation section must still be present with native-only tools")
	}
	if strings.Contains(nativeOnly, "FALLBACK") {
		t.Fatalf("fallback steering must NOT appear when no MCP browser tool shadows the native ones:\n%s", nativeOnly)
	}
}

// TestPromptHasMCPBrowserTool covers the detector: an MCP browser tool is recognized, a native browser
// tool and an unrelated MCP tool are not.
func TestPromptHasMCPBrowserTool(t *testing.T) {
	if !promptHasMCPBrowserTool([]string{"browser_read_page", "mcp__playwright__browser_click"}) {
		t.Fatal("must detect an MCP browser tool")
	}
	if promptHasMCPBrowserTool([]string{"browser_read_page", "browser_click", "mcp__vault__read_file"}) {
		t.Fatal("must NOT flag native browser tools or a non-browser MCP tool")
	}
}
