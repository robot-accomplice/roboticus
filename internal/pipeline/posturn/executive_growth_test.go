package posturn

import "testing"

func TestExtractAssumptions_PicksUpExplicitMarkers(t *testing.T) {
	response := "I'll assume that production uses postgres 15. Presumably, the ledger service is available. Assuming we have admin access, the upgrade is straightforward."
	got := extractAssumptions(response)
	if len(got) != 3 {
		t.Fatalf("expected 3 assumptions, got %d: %+v", len(got), got)
	}
}

func TestExtractAssumptions_IgnoresFalsePositives(t *testing.T) {
	response := "Reassuming the prior session is a bad idea."
	got := extractAssumptions(response)
	if len(got) != 0 {
		t.Fatalf("expected no assumptions (word-boundary false positive), got %+v", got)
	}
}

func TestExtractAssumptions_Deduplicates(t *testing.T) {
	response := "I'll assume the service is up. I will assume the service is up."
	got := extractAssumptions(response)
	if len(got) != 1 {
		t.Fatalf("expected deduplicated assumptions, got %+v", got)
	}
}
