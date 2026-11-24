package tools

import (
	"context"
	"testing"
)

// TestSelectToolDefsWithCatalog_NativeCallableCatalogThin pins the
// native/catalog split at the SelectToolDefsWithCatalog entrypoint:
//   - native defs have non-nil Function.Parameters (full schema)
//   - AlwaysInclude-pinned tools appear in the native defs
//   - the catalog covers the WHOLE registry, native band included
//   - catalog entries have non-empty Name
//
// ec=nil means no query embedding; ranking falls back to
// AlwaysInclude-only + zero-score order. That's fine — the test checks
// the shape and schema presence, not specific score-based ordering.
func TestSelectToolDefsWithCatalog_NativeCallableCatalogThin(t *testing.T) {
	// Register pinned tools + enough extras to produce a non-empty catalog band.
	// Use zero-dependency builtins only (no db.Store, no vault path required).
	// get_runtime_context is in the DefaultToolSearchConfig always-native floor;
	// we register enough additional tools to exceed the native cap (TopK) so the
	// catalog band is non-empty.
	reg := NewRegistry()
	reg.Register(&RuntimeContextTool{})
	reg.Register(&ObsidianWriteTool{})
	reg.Register(&EchoTool{})
	reg.Register(&ReadFileTool{})
	reg.Register(&WriteFileTool{})
	reg.Register(&EditFileTool{})
	reg.Register(&ListDirectoryTool{})
	reg.Register(&SearchFilesTool{})
	reg.Register(&GlobFilesTool{})
	reg.Register(&BashTool{})

	cfg := DefaultToolSearchConfig()
	// Restrict AlwaysInclude to only tools we actually registered,
	// so pinning is predictable and the test doesn't rely on the full
	// default list (most of which require db.Store or other deps).
	cfg.AlwaysInclude = []string{"get_runtime_context", "obsidian_write"}

	defs, catalog, _ := SelectToolDefsWithCatalog(context.Background(), reg, nil, "search for files", cfg)

	// Every native def must have a non-nil Parameters (full schema injected).
	for _, d := range defs {
		if d.Function.Parameters == nil {
			t.Errorf("native def %q has nil Parameters; want full schema", d.Function.Name)
		}
	}

	// AlwaysInclude pins must appear in the native defs.
	defNames := make(map[string]struct{}, len(defs))
	for _, d := range defs {
		defNames[d.Function.Name] = struct{}{}
	}
	for _, pinName := range cfg.AlwaysInclude {
		if _, ok := defNames[pinName]; !ok {
			t.Errorf("AlwaysInclude pin %q not found in native defs; got %v", pinName, defNames)
		}
	}

	// The catalog is the WHOLE registry, not the remainder after the native band, so a
	// native tool appears in BOTH bands and that overlap is correct (8599ef28). The old
	// band was the complement of the per-turn native selection, so its membership changed
	// inversely with that selection every turn and llama.cpp could never keep the prefix.
	// A duplicate row costs tokens and nothing else. Do not reinstate a subtraction here.
	catalogNames := make(map[string]struct{}, len(catalog))
	for _, entry := range catalog {
		catalogNames[entry.Name] = struct{}{}
	}
	for name := range defNames {
		if _, ok := catalogNames[name]; !ok {
			t.Errorf("native def %q is missing from the catalog; the catalog must list every registered tool", name)
		}
	}

	// Every catalog entry must have a non-empty Name.
	for _, entry := range catalog {
		if entry.Name == "" {
			t.Error("catalog entry has empty Name")
		}
	}

	// The catalog is a pure function of the registry: one entry for each registered tool.
	totalRegistered := len(reg.List())
	if len(catalog) != totalRegistered {
		t.Errorf("catalog holds %d entries; want %d (one for each registered tool)", len(catalog), totalRegistered)
	}
}
