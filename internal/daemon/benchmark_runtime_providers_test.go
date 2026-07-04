package daemon

import (
	"testing"

	"roboticus/internal/llm"
)

// pruneUnreachableBundledChat must drop ONLY the bundled-chat provider when the
// sidecar is unreachable, leaving configured/cloud providers intact so a
// daemon-down `models exercise` of other providers still works (and a bundled-host
// exercise fails honest with a warning, not a raw mid-warmup connection-refused).
func TestPruneUnreachableBundledChat(t *testing.T) {
	bundled := llm.Provider{Name: llm.SidecarChatProviderName}
	cloud := llm.Provider{Name: "openrouter"}

	// Unreachable: bundled dropped, cloud kept.
	got := pruneUnreachableBundledChat([]llm.Provider{cloud, bundled}, func() bool { return false })
	if len(got) != 1 || got[0].Name != "openrouter" {
		t.Fatalf("unreachable: got %#v, want only openrouter", names(got))
	}

	// Reachable: both kept.
	got = pruneUnreachableBundledChat([]llm.Provider{cloud, bundled}, func() bool { return true })
	if len(got) != 2 {
		t.Fatalf("reachable: got %v, want both providers", names(got))
	}

	// No bundled provider: probe must not even be consulted (would panic if called).
	got = pruneUnreachableBundledChat([]llm.Provider{cloud}, func() bool {
		t.Fatal("reachability probe must not run when no bundled provider is present")
		return false
	})
	if len(got) != 1 || got[0].Name != "openrouter" {
		t.Fatalf("no-bundled: got %v, want openrouter unchanged", names(got))
	}
}

func names(ps []llm.Provider) []string {
	out := make([]string, len(ps))
	for i, p := range ps {
		out[i] = p.Name
	}
	return out
}
