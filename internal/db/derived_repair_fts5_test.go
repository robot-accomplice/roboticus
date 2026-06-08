package db

import (
	"slices"
	"testing"
)

// fts5 corruption is reported by quick_check as lines naming an fts5 shadow
// table / "fts5:" engine error that the rootpage/index patterns cannot resolve.
// Those must be treated as repairable (memory_fts rebuilds from source) instead
// of bailing to needs_manual_action.
func TestAssessQuickCheck_FTS5CorruptionIsRepairable(t *testing.T) {
	s := openTestStore(t)

	cases := [][]string{
		{`*** in database main ***`, `fts5: corruption found reading blob 1099511627777 from table "memory_fts"`},
		{`fts5: checksum mismatch for table "memory_fts"`},
		{`row 5 missing from index memory_fts_idx`},
	}
	for _, lines := range cases {
		a, err := s.assessQuickCheckReport(lines, map[int]string{})
		if err != nil {
			t.Fatalf("assess %v: %v", lines, err)
		}
		if !a.Repairable {
			t.Fatalf("fts5 corruption must be repairable; lines=%v objects=%v", lines, a.Objects)
		}
		if !slices.Contains(a.Objects, "memory_fts") {
			t.Fatalf("expected memory_fts in repairable objects, got %v", a.Objects)
		}
	}
}

func TestAssessQuickCheck_UnrelatedCorruptionIsNotRepairable(t *testing.T) {
	s := openTestStore(t)
	// A failure that names neither fts5 nor a derived structure must NOT be
	// auto-rebuilt (would risk masking authoritative-data corruption).
	a, err := s.assessQuickCheckReport([]string{`*** in database main ***`, `database disk image is malformed`}, map[int]string{})
	if err != nil {
		t.Fatalf("assess: %v", err)
	}
	if a.Repairable {
		t.Fatalf("unrelated corruption must not be repairable; objects=%v", a.Objects)
	}
}
