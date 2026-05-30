package tools

import (
	"context"
	"testing"
)

// TestSelectToolDefsWithCatalog_NativeCallableCatalogThin pins the
// native/catalog split at the SelectToolDefsWithCatalog entrypoint:
//   - native defs have non-nil Function.Parameters (full schema)
//   - AlwaysInclude-pinned tools appear in the native defs
//   - no catalog entry name also appears in defs (no duplication)
//   - catalog entries have non-empty Name
//
// ec=nil means no query embedding; ranking falls back to
// AlwaysInclude-only + zero-score order. That's fine — the test checks
// the shape and schema presence, not specific score-based ordering.
func TestSelectToolDefsWithCatalog_NativeCallableCatalogThin(t *testing.T) {
	// Register pinned tools + enough extras to produce a non-empty catalog band.
	// Use zero-dependency builtins only (no db.Store, no vault path required).
	// We pin get_runtime_context and obsidian_write (both in DefaultToolSearchConfig
	// AlwaysInclude), plus enough extras to exceed defaultNativeHead+pinned so the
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

	// No catalog entry name should also appear in the native defs (no duplication).
	for _, entry := range catalog {
		if _, ok := defNames[entry.Name]; ok {
			t.Errorf("catalog entry %q also appears in native defs (overlap)", entry.Name)
		}
	}

	// Every catalog entry must have a non-empty Name.
	for _, entry := range catalog {
		if entry.Name == "" {
			t.Error("catalog entry has empty Name")
		}
	}

	// Sanity: native + catalog together must cover all registered tools.
	totalRegistered := len(reg.List())
	if len(defs)+len(catalog) != totalRegistered {
		t.Errorf("native(%d)+catalog(%d) = %d; want %d (all registered tools)", len(defs), len(catalog), len(defs)+len(catalog), totalRegistered)
	}
}
