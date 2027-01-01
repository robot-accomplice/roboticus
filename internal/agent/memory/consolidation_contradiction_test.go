package memory

import (
	"context"
	"testing"

	"roboticus/internal/llm"
	"roboticus/internal/testutil"
)

func TestPhaseContradictionDetection_YieldsWhenTurnBusyAndSupersedesSameSubject(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()

	// Seed an older and a newer active semantic entry with the same subject and high overlap.
	_, err := store.ExecContext(ctx, `
		INSERT INTO semantic_memory (id, category, key, value, confidence, memory_state, updated_at)
		VALUES
		  ('old-pref', 'fact', 'k1', 'Jonathan prefers coffee at the Geneva office every morning', 0.9, 'active', '2026-12-01 10:00:00'),
		  ('new-pref', 'fact', 'k2', 'Jonathan prefers coffee at the Zurich office every morning', 0.9, 'active', '2026-12-10 10:00:00'),
		  ('other',    'fact', 'k3', 'Deployments target eu-central-1 clusters on Thursdays',      0.9, 'active', '2026-12-11 10:00:00')
	`)
	if err != nil {
		t.Fatalf("seed semantic_memory: %v", err)
	}

	ec := llm.NewEmbeddingClient(nil)

	// When a turn is in flight, contradiction detection yields immediately and modifies nothing.
	busy := &ConsolidationPipeline{
		EmbedClient: ec,
		TurnBusy:    func() bool { return true },
	}
	if n := busy.phaseContradictionDetection(ctx, store); n != 0 {
		t.Fatalf("expected 0 superseded while turn busy, got %d", n)
	}

	// When idle, the newer same-subject entry supersedes the older one, leaving unrelated facts active.
	idle := &ConsolidationPipeline{EmbedClient: ec}
	if n := idle.phaseContradictionDetection(ctx, store); n != 1 {
		t.Fatalf("expected 1 superseded entry, got %d", n)
	}

	var oldState, newState, otherState string
	if err := store.QueryRowContext(ctx, `SELECT memory_state FROM semantic_memory WHERE id = 'old-pref'`).Scan(&oldState); err != nil {
		t.Fatal(err)
	}
	if err := store.QueryRowContext(ctx, `SELECT memory_state FROM semantic_memory WHERE id = 'new-pref'`).Scan(&newState); err != nil {
		t.Fatal(err)
	}
	if err := store.QueryRowContext(ctx, `SELECT memory_state FROM semantic_memory WHERE id = 'other'`).Scan(&otherState); err != nil {
		t.Fatal(err)
	}
	if oldState != "stale" || newState != "active" || otherState != "active" {
		t.Fatalf("unexpected states: old=%s new=%s other=%s", oldState, newState, otherState)
	}
}
