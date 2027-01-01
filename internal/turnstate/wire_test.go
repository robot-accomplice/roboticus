package turnstate

import (
	"context"
	"path/filepath"
	"testing"

	"roboticus/internal/db"
	"roboticus/internal/testutil/jsonshape"
)

// The turn detail read models feed the dashboard turn inspector and the
// turn.detail WebSocket reply. Both read these keys by name, so the typed
// structs must marshal to the same JSON shape the maps did (KOP-445). The
// golden files were captured from the map-based code before the change.

func wireStore(t *testing.T) *db.Store {
	t.Helper()
	store, err := db.Open(filepath.Join(t.TempDir(), "turns.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := store.ExecContext(context.Background(), q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	exec(`INSERT INTO sessions (id, agent_id) VALUES ('s1', 'a1')`)
	// t-full: snapshot, trace footprint, tool call with every optional field,
	// tips over both thresholds, model selection with every optional field.
	exec(`INSERT INTO turns (id, session_id, tokens_in, tokens_out, cost, model) VALUES ('t-full', 's1', 5000, 3000, 0.5, 'm1')`)
	exec(`INSERT INTO context_snapshots (turn_id, complexity_level, token_budget, system_prompt_tokens, memory_tokens, history_tokens, history_depth, model)
	      VALUES ('t-full', 'L2', 1000, 100, 50, 25, 3, 'm1')`)
	exec(`INSERT INTO pipeline_traces (id, turn_id, stages_json) VALUES ('p1', 't-full', ?)`,
		`[{"metadata":{"inference.context_footprint.categories":{"system":100,"current_user":20},`+
			`"inference.context_footprint.token_budget":1000,`+
			`"inference.context_footprint.details":{"system":[{"kind":"k","role":"r","name":"n","tokens":5,"preview":"p"}]},`+
			`"inference.routing.selected_tools":["web"]}}]`)
	exec(`INSERT INTO tool_calls (id, turn_id, tool_name, input, output, skill_name, status, duration_ms) VALUES ('c1', 't-full', 'web', '{}', 'ok', 'sk', 'success', 12)`)
	exec(`INSERT INTO tool_calls (id, turn_id, tool_name, input, status) VALUES ('c2', 't-full', 'web', '{}', 'error')`)
	exec(`INSERT INTO model_selection_events (id, turn_id, session_id, agent_id, channel, selected_model, strategy, primary_model, override_model, complexity, user_excerpt, candidates_json, attribution)
	      VALUES ('ms1', 't-full', 's1', 'a1', 'api', 'm1', 'auto', 'm0', 'm2', 'L2', 'hi', '[{"model":"m1","score":0.9}]', 'router')`)
	// t-legacy: snapshot without a pipeline trace, so the footprint is legacy.
	exec(`INSERT INTO turns (id, session_id, tokens_in, tokens_out, cost, model) VALUES ('t-legacy', 's1', 10, 10, 0, 'm1')`)
	exec(`INSERT INTO context_snapshots (turn_id, complexity_level, token_budget, model) VALUES ('t-legacy', 'L0', 500, 'm1')`)
	// t-trace: pipeline trace without a snapshot.
	exec(`INSERT INTO turns (id, session_id, model) VALUES ('t-trace', 's1', 'm1')`)
	exec(`INSERT INTO pipeline_traces (id, turn_id, stages_json) VALUES ('p2', 't-trace', ?)`,
		`[{"metadata":{"inference.context_footprint.categories":{"system":10}}}]`)
	// t-bare: a turn with nothing else.
	exec(`INSERT INTO turns (id, session_id, model) VALUES ('t-bare', 's1', 'm1')`)
	exec(`INSERT INTO model_selection_events (id, turn_id, session_id, agent_id, channel, selected_model, strategy, primary_model, user_excerpt, candidates_json)
	      VALUES ('ms2', 't-bare', 's1', 'a1', 'api', 'm1', 'auto', 'm0', 'hi', 'not json')`)
	return store
}

func TestWireShape(t *testing.T) {
	ctx := context.Background()
	store := wireStore(t)
	must := func(v any, err error) any {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	jsonshape.Golden(t, "detail_full", must(Detail(ctx, store, "t-full")))
	jsonshape.Golden(t, "detail_trace", must(Detail(ctx, store, "t-trace")))
	jsonshape.Golden(t, "detail_bare", must(Detail(ctx, store, "t-bare")))
	jsonshape.Golden(t, "context_full", must(Context(ctx, store, "t-full")))
	jsonshape.Golden(t, "context_legacy", must(Context(ctx, store, "t-legacy")))
	jsonshape.Golden(t, "context_trace", must(Context(ctx, store, "t-trace")))
	jsonshape.Golden(t, "tools_full", must(Tools(ctx, store, "t-full")))
	jsonshape.Golden(t, "tools_none", must(Tools(ctx, store, "t-bare")))
	jsonshape.Golden(t, "tips_full", must(Tips(ctx, store, "t-full")))
	jsonshape.Golden(t, "tips_none", must(Tips(ctx, store, "t-bare")))
	jsonshape.Golden(t, "model_selection_full", must(ModelSelection(ctx, store, "t-full")))
	jsonshape.Golden(t, "model_selection_bare", must(ModelSelection(ctx, store, "t-bare")))
}
