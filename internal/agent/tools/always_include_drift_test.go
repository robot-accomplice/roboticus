package tools

import (
	"reflect"
	"sort"
	"testing"

	"roboticus/internal/core"
)

// TestToolSearchAlwaysIncludeReconciled prevents the v1.0.8 audit's
// "AlwaysInclude pin drift" regression. Tool admission relies on TWO
// sources of truth for the operational always-include set:
//
//  1. agenttools.DefaultToolSearchConfig() — the in-package fallback used
//     by tests, ad-hoc tooling, and the pipeline's defensive defaults.
//  2. core.DefaultConfig().ToolSearch.AlwaysInclude — the production
//     defaults baked into roboticus.toml startup.
//
// When these drift, an operationally important tool (e.g. obsidian_write)
// can be pinned in one path and silently dropped in the other depending on
// which construction route assembled the config — exactly the failure mode
// that motivated the audit. This test pins the contract: the two lists
// must contain the same set of names.
func TestToolSearchAlwaysIncludeReconciled(t *testing.T) {
	pkg := DefaultToolSearchConfig().AlwaysInclude
	cfg := core.DefaultConfig().ToolSearch.AlwaysInclude

	pkgSorted := append([]string(nil), pkg...)
	cfgSorted := append([]string(nil), cfg...)
	sort.Strings(pkgSorted)
	sort.Strings(cfgSorted)

	if !reflect.DeepEqual(pkgSorted, cfgSorted) {
		t.Fatalf("AlwaysInclude drift detected\n  agenttools.DefaultToolSearchConfig(): %v\n  core.DefaultConfig().ToolSearch:      %v", pkgSorted, cfgSorted)
	}
	// The lean 3-tool base (responsiveness trim): request_tools (pull), recall_memory
	// (memory), get_tool_list (discovery). get_memory_stats/introspect/get_runtime_context
	// moved to the catalog (pullable on demand), so they are intentionally NOT pinned here.
	for _, want := range []string{"request_tools", "recall_memory", "get_tool_list", SearchCapabilitiesName} {
		found := false
		for _, n := range pkgSorted {
			if n == want {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("expected %q in AlwaysInclude defaults; lost during reconciliation", want)
		}
	}
}

// TestMandatoryToolFloorNamesAreValid pins that the hard tool-surface floor names
// are real registered tools (present in the reconciled AlwaysInclude defaults), so
// the daemon's DefFor(name) resolves them. If a floor name drifts from a real tool,
// DefFor returns empty and the floor silently fails in prod — the exact unrecoverable
// starvation the floor exists to prevent.
func TestMandatoryToolFloorNamesAreValid(t *testing.T) {
	include := DefaultToolSearchConfig().AlwaysInclude
	for _, floor := range MandatoryToolFloor() {
		found := false
		for _, n := range include {
			if n == floor {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("mandatory floor tool %q is not a known tool name (not in AlwaysInclude defaults); DefFor would return empty and the floor would silently fail in prod", floor)
		}
	}
}
