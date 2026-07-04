package llm

import (
	"os"
	"path/filepath"
	"testing"

	"roboticus/internal/core"
)

// OrphanedGGUFs must reclaim only weights NOT in active use, and MUST NEVER
// return the active embedder or the enabled chat host model — deleting its
// result can never remove an in-use model. Encodes WHY: GC is destructive, so a
// pinned/active weight surfacing here would be a data-loss defect.
func TestOrphanedGGUFs_NeverReturnsActiveWeights(t *testing.T) {
	dir := t.TempDir()
	embedDir := filepath.Join(dir, "embedder")
	if err := os.MkdirAll(embedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	chat := "Qwen2.5-7B-Instruct-Q4_K_M.gguf"
	orphan := "phi4-mini-old.gguf"
	for _, f := range []string{BundledNomicGGUF.File, chat, orphan, "notes.txt"} {
		if err := os.WriteFile(filepath.Join(embedDir, f), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	cfg := &core.Config{}
	cfg.Database.Path = filepath.Join(dir, "state.db") // InstanceDir -> dir
	cfg.Models.LocalChatHost.Enable = true
	cfg.Models.LocalChatHost.GGUF.File = chat

	got, err := OrphanedGGUFs(cfg)
	if err != nil {
		t.Fatalf("OrphanedGGUFs: %v", err)
	}
	if len(got) != 1 || got[0].Name != orphan {
		names := make([]string, len(got))
		for i, g := range got {
			names[i] = g.Name
		}
		t.Fatalf("orphans = %v, want only %q (active embedder + chat + non-gguf excluded)", names, orphan)
	}

	// With the chat host DISABLED, its weight becomes reclaimable, but the
	// embedder pin must still never be an orphan.
	cfg.Models.LocalChatHost.Enable = false
	got, err = OrphanedGGUFs(cfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range got {
		if g.Name == BundledNomicGGUF.File {
			t.Fatalf("the active embedder weight %q must never be GC-eligible", g.Name)
		}
	}
	if len(got) != 2 {
		t.Fatalf("disabled chat host: orphans = %d, want 2 (old phi + now-unreferenced chat)", len(got))
	}
}
