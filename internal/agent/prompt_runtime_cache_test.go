package agent

import (
	"strings"
	"testing"
)

// The runtime-metadata block is the last dynamic-tail section and its ONLY per-turn-
// varying content is the local-time line. llama.cpp reuses the KV cache up to the first
// changed token, so the volatile "Local time:" line MUST sit at the very end of the
// block — otherwise the whole ~2100-char (session-stable) tool-operations prose below it
// re-prefills every turn. This test pins that ordering: local time comes AFTER the stable
// prose, so a per-turn tick invalidates only the trailing line, not the cacheable bulk.
// (Recorded-state RCA: the "## Runtime Context" section was the sole dynamic-tail block
// whose hash moved cross-turn, capping local-model KV reuse at ~78%.)
func TestRuntimeMetadataBlock_LocalTimeIsLast(t *testing.T) {
	block := buildRuntimeMetadataBlock(PromptConfig{
		Model:     "Qwen2.5-7B",
		Workspace: "/tmp/ws",
		Version:   "1.4.2",
		ToolNames: []string{"read_file", "bash"},
	})
	timeIdx := strings.Index(block, "Local time:")
	proseIdx := strings.Index(block, "### Tool Operations")
	if timeIdx < 0 || proseIdx < 0 {
		t.Fatalf("block missing expected sections (timeIdx=%d proseIdx=%d)", timeIdx, proseIdx)
	}
	if timeIdx < proseIdx {
		t.Errorf("volatile 'Local time:' (idx %d) must come AFTER the stable '### Tool Operations' prose (idx %d) so a per-turn tick doesn't re-prefill the cacheable bulk", timeIdx, proseIdx)
	}
	// And it must be in the trailing slice of the block (the very-last content).
	if timeIdx < len(block)-120 {
		t.Errorf("'Local time:' should be within the last ~120 chars of the block (got idx %d of %d) — the most-volatile content sits at the very end", timeIdx, len(block))
	}
}
