package agent

import (
	"context"
	"testing"
)

// buildListToolsHook exposes the FULL registry so a tool compacted out of the passive
// injected catalog is still discoverable on demand. Without an embedder it cannot rank,
// so every query returns the full catalog: a word filter is what hid slack_post_message
// on loyd (2026-11-18).
func TestBuildListToolsHook(t *testing.T) {
	reg := NewToolRegistry()
	reg.Register(&testTool{}) // Name() == "echo"
	hook := buildListToolsHook(context.Background(), reg, nil)

	for _, q := range []string{"", "ECHO", "no_such_tool_xyz"} {
		got, ranked := hook(q)
		if ranked {
			t.Fatalf("%q: no embedder must not claim a ranking", q)
		}
		if len(got) != 1 || got[0].Name != "echo" {
			t.Fatalf("%q: no embedder must return the full catalog; got %v", q, got)
		}
	}
}
