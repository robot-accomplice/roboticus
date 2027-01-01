package pipeline

import (
	"context"
	"testing"

	"roboticus/internal/db"

	"roboticus/internal/testutil"
)

// TestObserverDispatch_SendsToObservers verifies that post-turn ingest
// dispatches turn summaries to observer subagents.
func TestObserverDispatch_SendsToObservers(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()

	// Create a session and an observer subagent.
	_, _ = store.ExecContext(ctx,
		`INSERT INTO sessions (id, agent_id, scope_key) VALUES ('obs-sess', 'default', 'test:obs')`)
	_, _ = store.ExecContext(ctx,
		`INSERT INTO sub_agents (id, name, model, role, enabled)
		 VALUES ('obs-1', 'observer-1', 'test', 'observer', 1)`)

	pipe := New(PipelineDeps{
		Store:    store,
		Executor: &stubExecutor{response: "observed"},
		BGWorker: testutil.BGWorker(t, 4),
	})

	sess := NewSession("obs-sess", "default", "TestBot")
	sess.AddUserMessage("test message")

	// Dispatch to observers.
	pipe.postTurn().DispatchToObservers(ctx, "obs-sess", "turn-1", "user says hello", "bot says hi", "")

	// Verify episodic memory was created with owner_id = observer.
	var count int
	row := store.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM episodic_memory WHERE owner_id = 'obs-1' AND classification = 'observation'`)
	if err := row.Scan(&count); err != nil {
		t.Fatalf("query: %v", err)
	}
	if count == 0 {
		t.Error("observer subagent did not receive turn observation")
	}

	// Verify last_used_at was updated.
	var lastUsed *string
	row = store.QueryRowContext(ctx, `SELECT last_used_at FROM sub_agents WHERE id = 'obs-1'`)
	_ = row.Scan(&lastUsed)
	if lastUsed == nil {
		t.Error("observer last_used_at should be updated")
	}
}

// TestObserverDispatch_NoObservers is a no-op when no observers exist.
func TestObserverDispatch_NoObservers(t *testing.T) {
	store := testutil.TempStore(t)
	pipe := New(PipelineDeps{
		Store:    store,
		BGWorker: testutil.BGWorker(t, 2),
	})

	// With no observers registered, nothing may be written. The failure worth catching is the
	// opposite of a panic: an unattributed observation row, owned by nobody, that later recall
	// surfaces as an observer's finding.
	pipe.postTurn().DispatchToObservers(context.Background(), "no-sess", "t-1", "hello", "world", "")
	if n := episodicObservationCount(t, store); n != 0 {
		t.Errorf("dispatch with NO observers wrote %d observation row(s), want 0", n)
	}

	// And with one registered, the observation must land -- otherwise the assertion above passes
	// for a dispatchToObservers that does nothing at all.
	if _, err := store.ExecContext(context.Background(),
		`INSERT INTO sub_agents (id, name, role, enabled) VALUES ('obs-1', 'watcher', 'observer', 1)`); err != nil {
		t.Fatalf("seed observer: %v", err)
	}
	pipe.postTurn().DispatchToObservers(context.Background(), "sess", "t-2", "hello", "world", "")
	if n := episodicObservationCount(t, store); n != 1 {
		t.Errorf("dispatch with ONE observer wrote %d observation row(s), want 1: observers receive nothing, so the no-observer check above proves nothing", n)
	}
}

// episodicObservationCount counts observer-attributed episodic rows: the observable product of
// dispatchToObservers.
func episodicObservationCount(t *testing.T, store *db.Store) int {
	t.Helper()
	var n int
	if err := store.QueryRowContext(context.Background(),
		`SELECT COUNT(*) FROM episodic_memory WHERE classification = 'observation'`).Scan(&n); err != nil {
		t.Fatalf("count episodic observations: %v", err)
	}
	return n
}
