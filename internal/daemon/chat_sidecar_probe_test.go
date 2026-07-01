package daemon

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"roboticus/internal/llm"
)

// The GPU serve-probe window must SCALE with the GGUF size: a large model (recorded
// strixfeind: a ~51GB GGUF) legitimately needs longer than the fixed 90s to load, and
// the old constant window spuriously dropped it to CPU. The window is only the timeout
// backstop (a working GPU short-circuits when it serves), so scaling it is pure upside.
func TestChatGPUProbeWindowFor_ScalesWithModelSize(t *testing.T) {
	if got := chatGPUProbeWindowFor(llm.GGUFSpec{Size: 0}); got != chatGPUProbeBaseWindow {
		t.Fatalf("unknown size must use the base window %v; got %v", chatGPUProbeBaseWindow, got)
	}
	big := chatGPUProbeWindowFor(llm.GGUFSpec{Size: 51 << 30})
	if big <= 90*time.Second {
		t.Fatalf("a 51 GiB model must get a window past the old fixed 90s (the CPU-fallback bug); got %v", big)
	}
	small := chatGPUProbeWindowFor(llm.GGUFSpec{Size: 4 << 30})
	if big <= small {
		t.Fatalf("a larger model must get a longer window; 51GiB=%v 4GiB=%v", big, small)
	}
}

// The recorded strixfeind CPU-fallback was an operator override that pinned a
// large local GGUF but omitted `size` — so spec.Size==0 and the window stayed at
// the base 90s despite a 51GB model. ggufSetSizeOnDisk backfills the size from
// disk, and MUST sum every shard of a split GGUF: stat'ing only the first shard
// would under-count by ~half and leave the window too short. These tests encode
// that a full shard set is summed, an incomplete set is not half-counted, and a
// missing file yields 0 (caller keeps the base window).
func TestGGUFSetSizeOnDisk(t *testing.T) {
	dir := t.TempDir()
	writeFile := func(name string, n int) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, make([]byte, n), 0o644); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
		return p
	}

	t.Run("single-file GGUF returns its own size", func(t *testing.T) {
		p := writeFile("solo.gguf", 1234)
		if got := ggufSetSizeOnDisk(p); got != 1234 {
			t.Errorf("single file size = %d, want 1234", got)
		}
	})

	t.Run("sharded GGUF sums every shard", func(t *testing.T) {
		writeFile("glm-00001-of-00002.gguf", 700)
		s2 := writeFile("glm-00002-of-00002.gguf", 300)
		// Called with the FIRST shard's path (as spec.File pins it); the sum of
		// the whole set is what matters, not the shard the caller happened to name.
		first := filepath.Join(filepath.Dir(s2), "glm-00001-of-00002.gguf")
		if got := ggufSetSizeOnDisk(first); got != 1000 {
			t.Errorf("sharded set size = %d, want 1000 (700+300)", got)
		}
	})

	t.Run("incomplete shard set is not half-counted", func(t *testing.T) {
		p := writeFile("partial-00001-of-00003.gguf", 500) // shards 2 and 3 absent
		if got := ggufSetSizeOnDisk(p); got != 0 {
			t.Errorf("incomplete set must return 0 (keep base window), got %d", got)
		}
	})

	t.Run("missing file returns 0", func(t *testing.T) {
		if got := ggufSetSizeOnDisk(filepath.Join(dir, "absent.gguf")); got != 0 {
			t.Errorf("missing file must return 0, got %d", got)
		}
	})
}
