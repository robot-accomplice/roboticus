package daemon

import (
	"reflect"
	"testing"

	"roboticus/internal/agent"
	"roboticus/internal/core"
)

func personaSurfaceRegistry(names ...string) *agent.ToolRegistry {
	reg := agent.NewToolRegistry()
	for _, n := range names {
		reg.Register(stubTool{name: n, description: n + " does a thing"})
	}
	return reg
}

func defNames(r *prunerAdapter) []string {
	var out []string
	for _, d := range r.PersonaSurfaceDefs() {
		out = append(out, d.Function.Name)
	}
	return out
}

// The manifest tool scope is the persona's own statement of what it works with, so it
// wins over the OS.toml [toolset] groups. The surface is ordered by the static tier, and
// the same scope narrows the catalog band, so both halves of the prefix agree.
func TestResolvePersonaSurface_ManifestScopeWinsOverGroups(t *testing.T) {
	reg := personaSurfaceRegistry("bash", "send_email", "web_search")
	osCfg := core.DefaultOsConfig()
	osCfg.Toolset.Groups = []string{"communications"}

	s := resolvePersonaSurface(map[string]int{"web_search": 2, "send_email": 1, "ghost_tool": 1}, osCfg, reg)

	if s.source != personaSurfaceFromManifest {
		t.Fatalf("source = %q, want %q", s.source, personaSurfaceFromManifest)
	}
	if want := []string{"send_email", "web_search"}; !reflect.DeepEqual(s.names, want) {
		t.Fatalf("names = %v, want %v (tier 1 before tier 2; bash is out of scope)", s.names, want)
	}
	if s.scope == nil {
		t.Fatal("the scope must reach the tool search config, or the catalog band keeps the whole registry")
	}
	// A scoped name the registry lacks (an MCP server not yet connected) must be named at
	// boot, not dropped in silence: a short surface must not look like a deliberate one.
	if want := []string{"ghost_tool"}; !reflect.DeepEqual(s.unregistered, want) {
		t.Fatalf("unregistered = %v, want %v", s.unregistered, want)
	}
}

// The scoped tools are pinned on the native surface in the scope's order, so the model
// can call them without request_tools hydration. The registry keeps every tool.
func TestPersonaSurfaceDefs_PinsScopedToolsInTierOrder(t *testing.T) {
	reg := personaSurfaceRegistry("bash", "send_email", "web_search")
	s := resolvePersonaSurface(map[string]int{"web_search": 1, "send_email": 2}, core.DefaultOsConfig(), reg)

	got := defNames(&prunerAdapter{tools: reg, personaToolNames: s.names})

	if want := []string{"web_search", "send_email"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("pinned surface = %v, want %v", got, want)
	}
	if reg.Get("bash") == nil {
		t.Fatal("the scope must narrow the surface, never unregister a tool")
	}
}

// A persona with no scope declared behaves exactly as before: the OS.toml groups decide
// the freeze, and the catalog band is not narrowed.
func TestResolvePersonaSurface_NoScopeKeepsTodaysBehaviour(t *testing.T) {
	reg := personaSurfaceRegistry("bash", "send_email", "web_search")
	osCfg := core.DefaultOsConfig()
	osCfg.Toolset.Groups = []string{"communications", "no_such_group"}

	s := resolvePersonaSurface(nil, osCfg, reg)

	wantNames, wantUnknown := resolvePersonaToolSurface(osCfg, reg)
	if !reflect.DeepEqual(s.names, wantNames) || !reflect.DeepEqual(s.unknownGroups, wantUnknown) {
		t.Fatalf("no scope must reproduce the groups surface: got %v/%v, want %v/%v", s.names, s.unknownGroups, wantNames, wantUnknown)
	}
	if s.scope != nil {
		t.Fatalf("no scope declared must leave the catalog band unscoped, got %v", s.scope)
	}
	if s.source != personaSurfaceFromGroups {
		t.Fatalf("source = %q, want %q", s.source, personaSurfaceFromGroups)
	}

	if none := resolvePersonaSurface(nil, core.DefaultOsConfig(), reg); none.source != "" || len(none.names) != 0 {
		t.Fatalf("no scope and no groups is no freeze, got source=%q names=%v", none.source, none.names)
	}
}
