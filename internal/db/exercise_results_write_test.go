package db

import (
	"context"
	"testing"
)

// InsertExerciseResults must persist EVERY row of a batch in ONE transaction (the
// writer-lock-contention fix): all rows readable afterward, none dropped; an empty batch
// is a no-op. Encodes the batching contract -- fewer lock acquisitions, identical data.
func TestInsertExerciseResults_BatchPersistsAllRows(t *testing.T) {
	store := testTempStore(t)
	ctx := context.Background()

	const n = 21 // > one batch chunk, to exercise multi-row transaction behavior
	rows := make([]ExerciseResultRow, 0, n)
	for i := 0; i < n; i++ {
		rows = append(rows, ExerciseResultRow{
			ID:          NewID(),
			RunID:       "run-batch",
			Model:       "m-batch",
			IntentClass: "EXECUTION",
			Complexity:  "C1",
			Prompt:      "p",
			Content:     "c",
			Quality:     0.5,
			Passed:      true,
		})
	}
	if err := InsertExerciseResults(ctx, store, rows); err != nil {
		t.Fatalf("InsertExerciseResults: %v", err)
	}
	var got int
	if err := store.QueryRowContext(ctx, `SELECT COUNT(*) FROM exercise_results WHERE model = ?`, "m-batch").Scan(&got); err != nil {
		t.Fatalf("count exercise_results: %v", err)
	}
	if got != n {
		t.Fatalf("expected all %d batched rows persisted, got %d", n, got)
	}

	// Empty batch is a no-op (no error).
	if err := InsertExerciseResults(ctx, store, nil); err != nil {
		t.Fatalf("empty batch: %v", err)
	}
}
