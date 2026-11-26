package db

import (
	"context"
	"testing"
	"time"
)

// TestRetention_EpochCutoffKeepsYoungIntegerRows pins the cutoff the age prune uses while
// KOP-434 moves time columns from TEXT to INTEGER epoch milliseconds.
//
// WHY THIS MATTERS: SQLite orders every INTEGER before every TEXT. The prune used to bind one
// text cutoff ("2006-01-02 15:04:05"). Against a converted INTEGER column, `col < 'text'` is
// true for EVERY row, so the first converted table would lose all its rows, young ones too, on
// the next hygiene pass. During the migration a table can hold both forms (rows written before
// and after the conversion), so the prune must compare each row with the cutoff of its own type.
func TestRetention_EpochCutoffKeepsYoungIntegerRows(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	if _, err := store.ExecContext(ctx,
		`CREATE TABLE epoch_cutoff_probe (id TEXT PRIMARY KEY, created_at INTEGER)`); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC)
	aged := now.AddDate(0, 0, -40)
	young := now.AddDate(0, 0, -5)
	for id, v := range map[string]any{
		"int-aged":   EpochMs(aged),
		"int-young":  EpochMs(young),
		"text-aged":  aged.Format(dbTimeLayout),
		"text-young": young.Format(dbTimeLayout),
	} {
		if _, err := store.ExecContext(ctx,
			`INSERT INTO epoch_cutoff_probe (id, created_at) VALUES (?, ?)`, id, v); err != nil {
			t.Fatal(err)
		}
	}

	n, err := store.pruneByRetentionRule(ctx, retentionRule{
		Tables: []string{"epoch_cutoff_probe"}, CutoffColumn: "created_at", RetentionDays: 30,
	}, 0, now)
	if err != nil {
		t.Fatalf("prune: %v", err)
	}
	if n != 2 {
		t.Errorf("pruned %d rows, want 2 (one aged row of each type)", n)
	}
	assertExactSurvivors(t, store, ctx, "epoch_cutoff_probe",
		[]string{"int-young", "text-young"},
		[]string{"int-aged", "text-aged"})
}
