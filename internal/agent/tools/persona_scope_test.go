package tools

import (
	"context"
	"reflect"
	"testing"
)

func scopeDesc(name string, src ToolSource) *ToolDescriptor {
	return &ToolDescriptor{Name: name, Description: name + " does a thing", Source: src}
}

func catalogNames(entries []ToolCatalogEntry) []string {
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		out = append(out, e.Name)
	}
	return out
}

// A persona's catalog band holds ONLY the tools its manifest scopes, ordered by the
// manifest tier first, then (Source, Name). The tier is the persona author's static
// statement of relevance; it must outrank provenance and name, or a tier-1 MCP tool
// would sit below a tier-2 built-in.
func TestStableToolCatalog_ScopeKeepsOnlyScopedToolsInTierSourceNameOrder(t *testing.T) {
	descs := []*ToolDescriptor{
		scopeDesc("web_search", ToolSourceBuiltIn),
		scopeDesc("send_email", ToolSourceBuiltIn),
		scopeDesc("crm_lookup", ToolSourceMCP),
		scopeDesc("bash", ToolSourceBuiltIn),
		scopeDesc("plugin_notes", ToolSourcePlugin),
	}
	scope := PersonaToolScope{"crm_lookup": 1, "send_email": 1, "web_search": 2, "plugin_notes": 2}

	got := catalogNames(StableToolCatalog(descs, scope))

	want := []string{"send_email", "crm_lookup", "web_search", "plugin_notes"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("scoped catalog = %v, want %v (bash is out of scope; tier before source before name)", got, want)
	}
}

// The scoped band must be byte-identical whatever order the registry hands the
// descriptors over in, and whatever out-of-scope tool registers later (an MCP server
// connecting mid-session). Either change would otherwise move the prompt prefix and
// clear the llama.cpp KV cache.
func TestStableToolCatalog_ScopedBandIsByteStable(t *testing.T) {
	scope := PersonaToolScope{"send_email": 1, "web_search": 2}
	first := StableToolCatalog([]*ToolDescriptor{
		scopeDesc("web_search", ToolSourceBuiltIn),
		scopeDesc("send_email", ToolSourceBuiltIn),
	}, scope)
	second := StableToolCatalog([]*ToolDescriptor{
		scopeDesc("late_mcp_tool", ToolSourceMCP),
		scopeDesc("send_email", ToolSourceBuiltIn),
		scopeDesc("aaa_builtin", ToolSourceBuiltIn),
		scopeDesc("web_search", ToolSourceBuiltIn),
	}, scope)

	if renderEntries(first) != renderEntries(second) {
		t.Fatalf("scoped band moved:\n%q\n%q", renderEntries(first), renderEntries(second))
	}
}

// No scope declared is today's behaviour: the whole registry in (Source, Name) order.
func TestStableToolCatalog_NilScopeKeepsWholeRegistry(t *testing.T) {
	descs := []*ToolDescriptor{
		scopeDesc("zeta", ToolSourceMCP),
		scopeDesc("beta", ToolSourceBuiltIn),
		scopeDesc("alpha", ToolSourcePlugin),
	}
	got := catalogNames(StableToolCatalog(descs, nil))
	want := []string{"beta", "alpha", "zeta"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("unscoped catalog = %v, want %v", got, want)
	}
}

// The pinned native surface and the catalog band must agree on order, or the two
// halves of the persona prefix would disagree about which tool comes first.
func TestPersonaToolScope_OrderedNamesMatchesCatalogAndSkipsUnregistered(t *testing.T) {
	descs := []*ToolDescriptor{
		scopeDesc("web_search", ToolSourceBuiltIn),
		scopeDesc("crm_lookup", ToolSourceMCP),
		scopeDesc("send_email", ToolSourceBuiltIn),
	}
	scope := PersonaToolScope{"crm_lookup": 1, "send_email": 1, "web_search": 2, "not_registered": 1}

	got := scope.OrderedNames(descs)

	want := catalogNames(StableToolCatalog(descs, scope))
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("OrderedNames = %v, catalog order = %v", got, want)
	}
	if !reflect.DeepEqual(got, []string{"send_email", "crm_lookup", "web_search"}) {
		t.Fatalf("OrderedNames = %v", got)
	}
}

// The scope narrows the model SURFACE, not the registry: after a scoped selection
// every tool is still registered and callable by name.
func TestSelectToolDefsWithCatalog_ScopeNarrowsCatalogNotRegistry(t *testing.T) {
	reg := NewRegistry()
	for _, n := range []string{"bash", "send_email", "web_search"} {
		reg.Register(rankFakeTool{name: n, desc: n})
	}
	cfg := ToolSearchConfig{CatalogScope: PersonaToolScope{"send_email": 1}}

	_, catalog, stats := SelectToolDefsWithCatalog(context.Background(), reg, nil, "", cfg)

	if got := catalogNames(catalog); !reflect.DeepEqual(got, []string{"send_email"}) {
		t.Fatalf("catalog = %v, want only send_email", got)
	}
	if !stats.CatalogScoped || stats.CatalogSize != 1 {
		t.Fatalf("stats must record the applied scope for RCA, got scoped=%v size=%d", stats.CatalogScoped, stats.CatalogSize)
	}
	for _, n := range []string{"bash", "send_email", "web_search"} {
		if reg.Get(n) == nil {
			t.Fatalf("%s was removed from the registry; the scope must not unregister tools", n)
		}
	}
}

func renderEntries(entries []ToolCatalogEntry) string {
	out := ""
	for _, e := range entries {
		out += "- " + e.Name + ": " + e.Description + "\n"
	}
	return out
}
