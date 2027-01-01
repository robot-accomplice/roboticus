package pipeline

import (
	"context"
	"testing"

	"roboticus/internal/testutil"
)

// A tool the model hydrated with request_tools, or called, in an earlier turn of
// the same session must stay on the surface in the next turn. The per-turn
// tool policy rebuilds the surface from the ranker every turn, so without this
// the operator's follow-up ("approved! send it") arrives on a surface that no
// longer holds send_email, and the model must re-request it or fail
// (loyd 2026-11-18, session d832...: request_tools {"names":["send_email"]} in
// three consecutive turns).
func TestLoadSessionRestoresCarriedToolsFromPriorTurns(t *testing.T) {
	store := testutil.TempStore(t)
	pipe := New(PipelineDeps{Store: store})
	ctx := context.Background()

	sessionID := "carry-session"
	if _, err := store.ExecContext(ctx, `INSERT INTO sessions (id, agent_id, status) VALUES (?, 'duncan', 'active')`, sessionID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ExecContext(ctx, `INSERT INTO turns (id, session_id) VALUES ('t1', ?)`, sessionID); err != nil {
		t.Fatal(err)
	}
	insert := func(id, tool, input, status string) {
		t.Helper()
		if _, err := store.ExecContext(ctx,
			`INSERT INTO tool_calls (id, turn_id, tool_name, input, output, status) VALUES (?, 't1', ?, ?, '', ?)`,
			id, tool, input, status,
		); err != nil {
			t.Fatal(err)
		}
	}
	insert("c1", "request_tools", `{"names":["send_email","search_mail"]}`, "success")
	// A failed call still shows the tool belongs to this conversation.
	insert("c2", "slack_post_message", `{"channel":"x","text":"y"}`, "error")

	sess, err := pipe.loadSession(ctx, Input{SessionID: sessionID, AgentID: "duncan", AgentName: "Duncan"})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, n := range sess.CarriedToolNames() {
		got[n] = true
	}
	for _, want := range []string{"send_email", "search_mail", "slack_post_message"} {
		if !got[want] {
			t.Errorf("carried tools = %v, want %s", sess.CarriedToolNames(), want)
		}
	}
	// request_tools is on the mandatory floor; carrying it adds nothing.
	if got["request_tools"] {
		t.Errorf("carried tools = %v, must not carry request_tools itself", sess.CarriedToolNames())
	}
}

// A session in another conversation must not leak its tools into this one.
func TestLoadSessionCarriedToolsAreSessionScoped(t *testing.T) {
	store := testutil.TempStore(t)
	pipe := New(PipelineDeps{Store: store})
	ctx := context.Background()
	for _, id := range []string{"a", "b"} {
		if _, err := store.ExecContext(ctx, `INSERT INTO sessions (id, agent_id, status, scope_key) VALUES (?, 'duncan', 'active', ?)`, id, "scope-"+id); err != nil {
			t.Fatal(err)
		}
		if _, err := store.ExecContext(ctx, `INSERT INTO turns (id, session_id) VALUES (?, ?)`, "turn-"+id, id); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.ExecContext(ctx,
		`INSERT INTO tool_calls (id, turn_id, tool_name, input, output, status) VALUES ('c1', 'turn-a', 'send_email', '{}', '', 'success')`,
	); err != nil {
		t.Fatal(err)
	}
	sess, err := pipe.loadSession(ctx, Input{SessionID: "b", AgentID: "duncan", AgentName: "Duncan"})
	if err != nil {
		t.Fatal(err)
	}
	if n := sess.CarriedToolNames(); len(n) != 0 {
		t.Fatalf("session b carried %v from session a", n)
	}
}

// One request_tools call can load many tools at once. The carry-over bound must
// hold per name, not per row, or a single call could pin an unbounded surface
// and crowd the ranker out of every later turn.
func TestLoadSessionCarriedToolsAreBoundedPerName(t *testing.T) {
	store := testutil.TempStore(t)
	pipe := New(PipelineDeps{Store: store})
	ctx := context.Background()
	if _, err := store.ExecContext(ctx, `INSERT INTO sessions (id, agent_id, status) VALUES ('s', 'duncan', 'active')`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ExecContext(ctx, `INSERT INTO turns (id, session_id) VALUES ('t1', 's')`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ExecContext(ctx,
		`INSERT INTO tool_calls (id, turn_id, tool_name, input, output, status) VALUES ('c1', 't1', 'request_tools', ?, '', 'success')`,
		`{"names":["a","b","c","d","e","f","g","h","i","j","k","l"]}`,
	); err != nil {
		t.Fatal(err)
	}
	sess, err := pipe.loadSession(ctx, Input{SessionID: "s", AgentID: "duncan", AgentName: "Duncan"})
	if err != nil {
		t.Fatal(err)
	}
	if n := len(sess.CarriedToolNames()); n != maxCarriedTools {
		t.Fatalf("carried %d tools from one 12-name call, want the bound %d", n, maxCarriedTools)
	}
}
