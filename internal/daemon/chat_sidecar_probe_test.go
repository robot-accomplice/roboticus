package daemon

import (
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
