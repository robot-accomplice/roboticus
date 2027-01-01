package compaction

import (
	"fmt"
	"hash/fnv"

	"roboticus/internal/llm"
)

// MessageFingerprint is a stable content-derived identity for a message, used to
// anchor a compaction digest's coverage boundary across the producer (memory
// package, which records the boundary) and the consumer (agent package, which
// verifies it). llm.Message carries no id, so the fingerprint hashes the fields that
// make a conversation turn distinct — role, content, and tool identity — which is
// enough to detect that the live window has slid since the digest was produced.
// Both sides MUST use this single implementation so the fingerprints can never drift.
func MessageFingerprint(m llm.Message) string {
	h := fnv.New64a()
	_, _ = h.Write([]byte(m.Role))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(m.Content))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(m.ToolCallID))
	return fmt.Sprintf("%016x", h.Sum64())
}
