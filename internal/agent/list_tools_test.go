package agent

import "testing"

// buildListToolsHook exposes the FULL registry as name+description catalog entries so a
// tool compacted out of the passive injected catalog is still discoverable on demand,
// with an optional case-insensitive filter on name or description.
func TestBuildListToolsHook(t *testing.T) {
	reg := NewToolRegistry()
	reg.Register(&testTool{}) // Name() == "echo"
	hook := buildListToolsHook(reg)

	found := false
	for _, e := range hook("") {
		if e.Name == "echo" {
			found = true
		}
	}
	if !found {
		t.Fatal("the hook must list every registered tool (the echo tool was missing)")
	}
	if got := hook("ECHO"); len(got) == 0 {
		t.Fatal("the filter must be case-insensitive and match the echo tool")
	}
	if got := hook("no_such_tool_xyz"); len(got) != 0 {
		t.Fatalf("a non-matching query must return no entries; got %v", got)
	}
}
