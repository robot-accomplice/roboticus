package routes

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"roboticus/internal/testutil"
)

// The retire endpoint used to DELETE every subagent created more than 30 days ago, including one
// that ran yesterday. It must keep the active one, disable (not delete) the idle one, and report
// the last use it decided on.
func TestRetireUnusedSubagents_KeepsActiveOldAgentAndDisablesIdleOne(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	for _, stmt := range []string{
		`INSERT INTO sub_agents (id, name, model, role, created_at) VALUES ('a1', 'active', 'm', 'subagent', datetime('now','-31 days'))`,
		`INSERT INTO sub_agents (id, name, model, role, created_at) VALUES ('i1', 'idle', 'm', 'subagent', datetime('now','-31 days'))`,
		`INSERT INTO sessions (id, agent_id, scope_key, updated_at) VALUES ('s1', 'active', 'k', strftime('%s', 'now', '-1 days') * 1000)`,
	} {
		if _, err := store.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}

	rec := httptest.NewRecorder()
	SubagentRetirementCandidates(store).ServeHTTP(rec, httptest.NewRequest("GET", "/api/subagents/retirement-candidates", nil))
	var preview struct {
		Candidates []map[string]any `json:"candidates"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &preview); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("candidates: code=%d err=%v body=%s", rec.Code, err, rec.Body.String())
	}
	if len(preview.Candidates) != 1 || preview.Candidates[0]["name"] != "idle" || preview.Candidates[0]["last_used_at"] == nil {
		t.Fatalf("candidates = %v, want only idle with last_used_at", preview.Candidates)
	}

	rec = httptest.NewRecorder()
	RetireUnusedSubagents(store).ServeHTTP(rec, httptest.NewRequest("POST", "/api/subagents/retire-unused", nil))
	var out struct {
		Retired int `json:"retired"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || rec.Code != http.StatusOK || out.Retired != 1 {
		t.Fatalf("retire: code=%d retired=%d err=%v body=%s", rec.Code, out.Retired, err, rec.Body.String())
	}

	var activeEnabled, idleEnabled, rows int
	_ = store.QueryRowContext(ctx, `SELECT enabled FROM sub_agents WHERE name = 'active'`).Scan(&activeEnabled)
	_ = store.QueryRowContext(ctx, `SELECT enabled FROM sub_agents WHERE name = 'idle'`).Scan(&idleEnabled)
	_ = store.QueryRowContext(ctx, `SELECT COUNT(*) FROM sub_agents`).Scan(&rows)
	if activeEnabled != 1 || idleEnabled != 0 || rows != 2 {
		t.Fatalf("active enabled=%d idle enabled=%d rows=%d; want 1, 0, 2", activeEnabled, idleEnabled, rows)
	}
}
