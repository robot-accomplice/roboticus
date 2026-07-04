package agent

import (
	"strings"
	"testing"
)

// C4 (ABORT resource-auditor): buildToolUseBlock is in the BYTE-STABLE prompt prefix, so its
// "real shell access" wording must not depend on the per-turn PRUNED tool selection. It keys on
// whether bash is AVAILABLE to the agent (selected OR hydratable from the catalog band), so the
// block is byte-identical across turns where bash moves between the selected set and the catalog
// (which happens when tool_search.top_k changes) — otherwise the stable prefix busts the KV cache.
func TestBuildToolUseBlock_ShellWordingIsSelectionStable(t *testing.T) {
	selected := buildToolUseBlock(PromptConfig{
		ToolNames:        []string{"bash", "recall_memory"},
		CatalogToolNames: []string{"http_fetch"},
	})
	catalog := buildToolUseBlock(PromptConfig{
		ToolNames:        []string{"recall_memory"},
		CatalogToolNames: []string{"bash", "http_fetch"},
	})
	if selected != catalog {
		t.Errorf("tool-use block must be byte-identical whether bash is selected or in the catalog band (KV-cache stability); diverged:\n--- selected ---\n%s\n--- catalog ---\n%s", selected, catalog)
	}
	if !strings.Contains(selected, "real shell access") {
		t.Error("an agent with bash available must get the shell-access wording")
	}
	noBash := buildToolUseBlock(PromptConfig{
		ToolNames:        []string{"recall_memory"},
		CatalogToolNames: []string{"http_fetch"},
	})
	if strings.Contains(noBash, "real shell access") {
		t.Error("an agent without bash must not claim shell access")
	}
}
