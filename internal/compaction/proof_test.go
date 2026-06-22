package compaction

import (
	"strings"
	"testing"

	"roboticus/internal/llm"
)

// TestProveDetectsMissing confirms the proof correctly partitions preserved vs
// missing load-bearing tokens against a digest, with WHOLE-TOKEN membership
// (so "12" is not falsely "found" inside "120").
func TestProveDetectsMissing(t *testing.T) {
	lb := []string{"160", "12", "docs/x.md"}
	digest := []llm.Message{{Role: "system", Content: "kept 160 and docs/x.md but 120 only"}}
	preserved, missing := prove(lb, digest)
	if len(missing) != 1 || missing[0] != "12" {
		t.Fatalf("expected exactly [12] missing, got preserved=%v missing=%v", preserved, missing)
	}
}

// TestSelfRepairBackstop is the direct exercise of the model-INDEPENDENT
// guarantee's last line of defense. It simulates a digest where a load-bearing
// token was DROPPED (whatever the cause: misclassification, a future bug, a
// summarizer that wrongly received wheat). The proof must detect it and
// repairSpans must recover the VERBATIM source span. This test CAN fail if the
// repair logic regresses — that is the point.
func TestSelfRepairBackstop(t *testing.T) {
	source := []llm.Message{
		{Role: "assistant", Content: "I found 160 markdown files across 12 dirs. Thanks so much."},
	}
	lb := loadBearingTokens(source)
	// A digest that lost "160" and "12" entirely.
	broken := []llm.Message{{Role: "assistant", Content: "Thanks so much."}}

	_, missing := prove(lb, broken)
	if len(missing) == 0 {
		t.Fatal("setup invalid: expected missing tokens in broken digest")
	}
	repairs := repairSpans(missing, source)
	if len(repairs) == 0 {
		t.Fatal("self-repair produced no spans for missing load-bearing tokens")
	}
	// Append repairs and re-prove; every load-bearing token must now be present.
	repaired := append(broken, llm.Message{Role: "system", Content: strings.Join(repairs, " ")})
	_, stillMissing := prove(lb, repaired)
	if len(stillMissing) != 0 {
		t.Fatalf("self-repair failed to restore guarantee, still missing: %v", stillMissing)
	}
	// Repair must be VERBATIM source span context, not a bare token.
	joined := strings.Join(repairs, " ")
	if !strings.Contains(joined, "160 markdown files") {
		t.Fatalf("repair did not re-append verbatim source span, got: %q", joined)
	}
}
