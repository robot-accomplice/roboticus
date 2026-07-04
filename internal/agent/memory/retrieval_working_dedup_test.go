package memory

import (
	"strings"
	"testing"
)

func cand(content string) workingMemoryCandidate {
	return workingMemoryCandidate{content: content}
}

// The recorded storm: repetitive greetings accumulated as many near-identical
// working_memory rows; surfacing all of them fed a self-reinforcing verbatim-repetition
// loop ("please shut up"). assembleDedupedRecall must surface a duplicated memory ONCE
// while preserving every distinct memory and never dropping stored data.
func TestAssembleDedupedRecall(t *testing.T) {
	const big = 100000

	t.Run("identical greetings collapse to one bullet", func(t *testing.T) {
		var cands []workingMemoryCandidate
		for i := 0; i < 8; i++ {
			cands = append(cands, cand("Quiet confidence — v1.3.8 running smooth, no crashes."))
		}
		out, used := assembleDedupedRecall(cands, big)
		if n := strings.Count(out, "\n"); n != 1 {
			t.Errorf("8 identical greetings must surface as 1 bullet, got %d lines: %q", n, out)
		}
		if used == 0 {
			t.Error("a non-empty candidate must count toward used")
		}
	})

	t.Run("case/whitespace variants of one greeting dedup", func(t *testing.T) {
		cands := []workingMemoryCandidate{
			cand("Quiet confidence, all good"),
			cand("  quiet   confidence,  ALL good  "),
			cand("QUIET CONFIDENCE, ALL GOOD"),
		}
		out, _ := assembleDedupedRecall(cands, big)
		if n := strings.Count(out, "\n"); n != 1 {
			t.Errorf("trivial variants must dedup to 1 bullet, got %d: %q", n, out)
		}
	})

	t.Run("distinct memories are all preserved", func(t *testing.T) {
		cands := []workingMemoryCandidate{
			cand("operator prefers Geneva weather"),
			cand("the wallet address is 0xABC"),
			cand("the daily report runs at 8am"),
		}
		out, _ := assembleDedupedRecall(cands, big)
		if n := strings.Count(out, "\n"); n != 3 {
			t.Errorf("distinct memories must all survive, got %d bullets: %q", n, out)
		}
	})

	t.Run("empty/whitespace-only content is skipped", func(t *testing.T) {
		out, used := assembleDedupedRecall([]workingMemoryCandidate{cand("   "), cand("")}, big)
		if out != "" || used != 0 {
			t.Errorf("blank content must not surface; got %q used=%d", out, used)
		}
	})

	t.Run("budget stops assembly", func(t *testing.T) {
		cands := []workingMemoryCandidate{cand("aaaa"), cand("bbbb"), cand("cccc")}
		out, used := assembleDedupedRecall(cands, 5) // only the first 4-char item fits
		if strings.Count(out, "\n") != 1 || used != 4 {
			t.Errorf("budget must cap assembly; got %q used=%d", out, used)
		}
	})
}
