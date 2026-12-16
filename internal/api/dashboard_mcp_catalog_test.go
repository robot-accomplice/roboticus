package api

import (
	"strings"
	"testing"
)

// The MCP catalog comes from remote registries, so every field of an entry is untrusted. The
// names of the environment keys an entry needs go into innerHTML like its name and description,
// so they must be escaped too: a registry could publish a key name that is markup.
func TestDashboard_MCPCatalogEscapesRequiredKeyNames(t *testing.T) {
	src := dashboardSource(t)
	if !strings.Contains(src, "Requires: ' + esc(envKeys.join(', '))") {
		t.Error("the MCP catalog card must escape the required key names")
	}
	if strings.Contains(src, "+ envKeys.join(") {
		t.Error("the MCP catalog card puts raw key names into the page")
	}
}
