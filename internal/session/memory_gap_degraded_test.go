package session

import "testing"

// TestDeriveMemoryGapKind_RecognizesDegradedNotice: the rendered-text compat bridge
// must map the degraded notice back to MemoryGapIndexDegraded. WHY: a caller that only
// set rendered memory context (not the typed artifact) must still surface the
// not-proof-of-absence signal — downgrading it to no_evidence would license the
// confident false "no memory" denial the RCA (CC-3) traced to a gutted FTS index.
func TestDeriveMemoryGapKind_RecognizesDegradedNotice(t *testing.T) {
	mem := "[Gaps]\n- " + MemoryIndexDegradedNotice + "\n"
	kind, tiers := deriveMemoryGapKind(mem)
	if kind != MemoryGapIndexDegraded {
		t.Fatalf("gap kind = %q, want %q", kind, MemoryGapIndexDegraded)
	}
	if len(tiers) != 4 {
		t.Fatalf("degraded gap should mark all four tiers missing, got %v", tiers)
	}
}
