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

// The selected/catalog union is NOT stable in the field: the catalog band is the bounded
// ranked tail of a per-turn query, so bash can drop out of BOTH bands on some turns —
// recorded in prod 2026-07-17 as ## Tool Use flipping 1920<->1939 chars (exactly the
// ", real shell access," phrase) mid-session, busting the KV prefix. The capability
// phrase must key on the boot-stable REGISTRY, so a per-turn ranking can never move it.
func TestBuildToolUseBlock_ShellWordingIsRegistryStableWhenBandsFlip(t *testing.T) {
	withBashInBands := buildToolUseBlock(PromptConfig{
		RegisteredToolNames: []string{"bash", "recall_memory", "http_fetch"},
		ToolNames:           []string{"recall_memory"},
		CatalogToolNames:    []string{"bash", "http_fetch"},
	})
	bashRankedOut := buildToolUseBlock(PromptConfig{
		RegisteredToolNames: []string{"bash", "recall_memory", "http_fetch"},
		ToolNames:           []string{"recall_memory"},
		CatalogToolNames:    []string{"http_fetch"},
	})
	if withBashInBands != bashRankedOut {
		t.Errorf("tool-use block must be byte-identical when bash drops out of the per-turn bands but stays registered (KV-cache stability); diverged:\n--- in bands ---\n%s\n--- ranked out ---\n%s", withBashInBands, bashRankedOut)
	}
	if !strings.Contains(withBashInBands, "real shell access") {
		t.Error("registered bash must still surface the shell-access phrase")
	}
}

// Callers that never set RegisteredToolNames (capability summaries, older tests) keep the
// selected/catalog fallback so the phrase does not silently vanish for them.
func TestBuildToolUseBlock_FallsBackToBandsWithoutRegistry(t *testing.T) {
	got := buildToolUseBlock(PromptConfig{
		ToolNames: []string{"bash"},
	})
	if !strings.Contains(got, "real shell access") {
		t.Error("bands fallback must still detect bash when RegisteredToolNames is unset")
	}
}

// A frozen surface without request_tools cannot widen (surfaceWidenAllowed). The discovery
// paragraph then orders the model to call search_capabilities and request_tools, which it does not
// have, and costs about 170 tokens of the 16k EA conversation floor. The block must drop the
// discovery orders on such a surface, but keep the recall_memory line that the shaper relies on.
// A surface that can widen keeps today's text, so every other route is unchanged.
func TestBuildToolUseBlock_OmitsDiscoveryWhenSurfaceCannotWiden(t *testing.T) {
	base := PromptConfig{ToolNames: []string{"recall_memory", "email_send"}}
	widenable := buildToolUseBlock(base)
	for _, want := range []string{"search_capabilities", "request_tools", "on-demand discovery", "recall_memory"} {
		if !strings.Contains(widenable, want) {
			t.Errorf("a surface that can widen must keep %q in the Tool Use block", want)
		}
	}

	frozen := base
	frozen.ToolSurfaceCannotWiden = true
	got := buildToolUseBlock(frozen)
	for _, banned := range []string{"search_capabilities", "get_tool_list", "request_tools", "on-demand discovery", "STARTING set"} {
		if strings.Contains(got, banned) {
			t.Errorf("a surface that cannot widen must not tell the model about %q (it has no such tool)", banned)
		}
	}
	if !strings.Contains(got, "`recall_memory`") {
		t.Error("the recall_memory line must stay: the shaper tells the model to call it")
	}
	if len(got) >= len(widenable) {
		t.Errorf("frozen block must be shorter than the widenable block: %d >= %d", len(got), len(widenable))
	}
}
