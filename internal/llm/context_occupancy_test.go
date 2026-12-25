package llm

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// TestOccupancyParticipants_EnforcesContractAndSourcePaths is the KOP-184 build
// gate: every registered context-occupancy participant must declare all required
// contract fields, have a unique ID, target a valid ContextKind, and reference an
// existing source file in the repository.
func TestOccupancyParticipants_EnforcesContractAndSourcePaths(t *testing.T) {
	participants := OccupancyParticipants()
	if len(participants) == 0 {
		t.Fatal("OccupancyParticipants must not be empty")
	}
	seen := make(map[string]bool, len(participants))
	repoRoot := filepath.Join("..", "..")
	for _, p := range participants {
		if err := ValidateOccupancyParticipant(p); err != nil {
			t.Errorf("invalid occupancy participant %q: %v", p.ID, err)
		}
		if seen[p.ID] {
			t.Errorf("duplicate occupancy participant ID %q", p.ID)
		}
		seen[p.ID] = true
		fullPath := filepath.Join(repoRoot, filepath.FromSlash(p.SourcePath))
		if _, err := os.Stat(fullPath); err != nil {
			t.Errorf("participant %q references missing source file %q: %v", p.ID, p.SourcePath, err)
		}
	}
}

func TestValidateOccupancyParticipant_RejectsIncompleteDeclarations(t *testing.T) {
	valid := OccupancyParticipants()[0]
	badCases := []struct {
		name string
		edit func(*OccupancyParticipant)
	}{
		{"missing ID", func(p *OccupancyParticipant) { p.ID = "" }},
		{"invalid stage", func(p *OccupancyParticipant) { p.Stage = "unknown" }},
		{"missing bound", func(p *OccupancyParticipant) { p.Bound = "" }},
		{"missing supersession key", func(p *OccupancyParticipant) { p.SupersessionKey = "" }},
		{"missing breadcrumb", func(p *OccupancyParticipant) { p.Breadcrumb = "" }},
		{"unknown category", func(p *OccupancyParticipant) { p.Category = "bogus_kind" }},
		{"invalid reconstructibility", func(p *OccupancyParticipant) { p.Reconstructibility = "maybe" }},
	}
	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			p := valid
			tc.edit(&p)
			if err := ValidateOccupancyParticipant(p); err == nil {
				t.Fatalf("expected validation error for %s, got nil", tc.name)
			}
		})
	}
}

// TestContextLedger_FailsLoudWhenUninitializedAndTracksReclaimedTokens verifies
// KOP-184's fail-loud ledger invariant: an empty/uninitialized ledger must never
// read as "no pressure", and participant mutations update UsedTokens/UnusedTokens.
func TestContextLedger_FailsLoudWhenUninitializedAndTracksReclaimedTokens(t *testing.T) {
	var nilLedger *ContextLedger
	if _, err := nilLedger.RemainingTokens(); !errors.Is(err, ErrUninitializedContextLedger) {
		t.Fatalf("nil ledger RemainingTokens err = %v, want ErrUninitializedContextLedger", err)
	}
	emptyLedger := NewContextLedger(ContextFootprint{})
	if _, err := emptyLedger.RemainingTokens(); !errors.Is(err, ErrUninitializedContextLedger) {
		t.Fatalf("zero-budget ledger RemainingTokens err = %v, want ErrUninitializedContextLedger", err)
	}

	ledger := NewContextLedger(ContextFootprint{
		TokenBudget: 16000,
		UsedTokens:  12000,
		Categories:  map[string]int{ContextKindHistory: 8000},
	})
	if err := ledger.Record("superseded_read_page_compaction", OccupancyStageRetention, ContextKindHistory, 8000, 3000); err != nil {
		t.Fatalf("Record: %v", err)
	}
	rem, err := ledger.RemainingTokens()
	if err != nil {
		t.Fatalf("RemainingTokens: %v", err)
	}
	if rem != 9000 || ledger.Footprint.UsedTokens != 7000 || ledger.Footprint.UnusedTokens != 9000 {
		t.Fatalf("unexpected ledger state after reclaim: rem=%d used=%d unused=%d", rem, ledger.Footprint.UsedTokens, ledger.Footprint.UnusedTokens)
	}
	if len(ledger.Entries) != 1 || ledger.Entries[0].Reclaimed != 5000 {
		t.Fatalf("expected 1 ledger entry with Reclaimed=5000, got %+v", ledger.Entries)
	}
}
