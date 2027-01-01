package pipeline

import (
	"context"
	"strings"
	"testing"

	"roboticus/internal/pipeline/directturn"
	"roboticus/internal/testutil"
)

// A web source that returned a permanent failure (e.g. HTTP 404, which the fetch
// tool records as a SUCCESSFUL call whose body carries the status line) in
// earlier turns must be rehydrated as a prior-failed source so the per-turn loop
// stops re-attempting it. Transient (5xx) and clean (200) sources must not be.
func TestLoadSessionRestoresRecentPermanentlyFailedWebSources(t *testing.T) {
	store := testutil.TempStore(t)
	pipe := New(PipelineDeps{Store: store})
	ctx := context.Background()

	sessionID := "failed-source-session"
	turnID := "failed-source-turn"
	if _, err := store.ExecContext(ctx, `INSERT INTO sessions (id, agent_id, status) VALUES (?, 'duncan', 'active')`, sessionID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ExecContext(ctx, `INSERT INTO turns (id, session_id) VALUES (?, ?)`, turnID, sessionID); err != nil {
		t.Fatal(err)
	}

	const deadURL = "https://www.meteoswiss.admin.ch/springfield.html"
	insert := func(id, tool, input, output, status string) {
		t.Helper()
		if _, err := store.ExecContext(ctx,
			`INSERT INTO tool_calls (id, turn_id, tool_name, input, output, status) VALUES (?, ?, ?, ?, ?, ?)`,
			id, turnID, tool, input, output, status,
		); err != nil {
			t.Fatal(err)
		}
	}
	// Two permanent 404s on the same dead URL → count 2.
	insert("c1", "http_fetch", directturn.MustJSON(map[string]string{"url": deadURL}),
		"Source URL: "+deadURL+"\nHTTP 404 Not Found\n\n<html>not found</html>", "success")
	insert("c2", "http_fetch", directturn.MustJSON(map[string]string{"url": deadURL}),
		"Source URL: "+deadURL+"\nHTTP 404 Not Found\n\n<html>not found</html>", "success")
	// A clean 200 must not be recorded as failed.
	insert("c3", "http_fetch", directturn.MustJSON(map[string]string{"url": "https://example.com/ok"}),
		"Source URL: https://example.com/ok\nHTTP 200 OK\n\nhi", "success")
	// A transient 503 must not be recorded (retry may succeed).
	insert("c4", "http_fetch", directturn.MustJSON(map[string]string{"url": "https://example.com/flaky"}),
		"Source URL: https://example.com/flaky\nHTTP 503 Service Unavailable", "success")

	sess, err := pipe.loadSession(ctx, Input{SessionID: sessionID, AgentID: "duncan", AgentName: "Duncan"})
	if err != nil {
		t.Fatal(err)
	}

	prior := sess.PriorFailedSources()
	if prior[deadURL] != 2 {
		t.Fatalf("prior failed sources = %v, want %s -> 2", prior, deadURL)
	}
	if _, ok := prior["https://example.com/ok"]; ok {
		t.Error("a clean 200 source must not be recorded as failed")
	}
	if _, ok := prior["https://example.com/flaky"]; ok {
		t.Error("a transient 503 source must not be recorded as failed")
	}
	if !strings.Contains(sess.PriorFailedSourcesSummary(), deadURL) {
		t.Fatalf("summary = %q, want it to name the dead URL", sess.PriorFailedSourcesSummary())
	}
}
