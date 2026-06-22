package db

import (
	"context"
	"testing"
)

// seedTurnDiagnostic inserts a turn_diagnostics row with a known
// request_messages_json capture so the read queries can be exercised.
func seedTurnDiagnostic(t *testing.T, store *Store, id, turnID, sessionID, createdAt, promptJSON string) {
	t.Helper()
	_, err := store.ExecContext(context.Background(),
		`INSERT INTO turn_diagnostics (id, turn_id, session_id, request_messages_json, created_at)
		 VALUES (?, ?, ?, ?, ?)`, id, turnID, sessionID, promptJSON, createdAt)
	if err != nil {
		t.Fatalf("seed turn_diagnostics: %v", err)
	}
}

func TestGetTurnAssembledPrompt(t *testing.T) {
	store := openTestStore(t)
	rq := NewRouteQueries(store)

	want := `{"messages":[{"role":"system","content":"you are","total_bytes":7},` +
		`{"role":"user","content":"hi","total_bytes":2}],"total_messages":2}`
	seedTurnDiagnostic(t, store, "td-1", "turn-A", "sess-1", "2026-06-18T00:00:00Z", want)

	var got string
	if err := rq.GetTurnAssembledPrompt(context.Background(), "turn-A").Scan(&got); err != nil {
		t.Fatalf("GetTurnAssembledPrompt: %v", err)
	}
	if got != want {
		t.Fatalf("request_messages_json mismatch:\n got = %q\nwant = %q", got, want)
	}
}

func TestListSessionAssembledPrompts_MostRecentFirst(t *testing.T) {
	store := openTestStore(t)
	rq := NewRouteQueries(store)

	// Three turns in the same session, inserted out of chronological order so the
	// test proves the query orders by created_at DESC rather than insert order.
	seedTurnDiagnostic(t, store, "td-old", "turn-old", "sess-X", "2026-06-18T00:00:01Z", `{"messages":[{"role":"user","content":"old"}],"total_messages":1}`)
	seedTurnDiagnostic(t, store, "td-new", "turn-new", "sess-X", "2026-06-18T00:00:03Z", `{"messages":[{"role":"user","content":"new"}],"total_messages":1}`)
	seedTurnDiagnostic(t, store, "td-mid", "turn-mid", "sess-X", "2026-06-18T00:00:02Z", `{"messages":[{"role":"user","content":"mid"}],"total_messages":1}`)
	// A different session must not leak into the result.
	seedTurnDiagnostic(t, store, "td-other", "turn-other", "sess-Y", "2026-06-18T00:00:09Z", `{"messages":[{"role":"user","content":"other"}],"total_messages":1}`)

	rows, err := rq.ListSessionAssembledPrompts(context.Background(), "sess-X", 2)
	if err != nil {
		t.Fatalf("ListSessionAssembledPrompts: %v", err)
	}
	defer func() { _ = rows.Close() }()

	var gotTurnIDs []string
	for rows.Next() {
		var turnID, createdAt, promptJSON string
		if err := rows.Scan(&turnID, &createdAt, &promptJSON); err != nil {
			t.Fatalf("scan: %v", err)
		}
		gotTurnIDs = append(gotTurnIDs, turnID)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("rows.Err: %v", err)
	}

	// limit=2 → only the two most recent turns of sess-X, newest first.
	want := []string{"turn-new", "turn-mid"}
	if len(gotTurnIDs) != len(want) {
		t.Fatalf("got %d rows %v, want %d %v", len(gotTurnIDs), gotTurnIDs, len(want), want)
	}
	for i := range want {
		if gotTurnIDs[i] != want[i] {
			t.Fatalf("row %d = %q, want %q (full=%v)", i, gotTurnIDs[i], want[i], gotTurnIDs)
		}
	}
}
