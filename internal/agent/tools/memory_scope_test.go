package tools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"roboticus/internal/agent/memory"
	"roboticus/internal/db"
	"roboticus/internal/testutil"
)

// An executive assistant's `principal` scope is a hard privacy boundary. recall_memory and the
// injected memory index are model-facing retrieval paths, so a principal:a filter on the call
// context must keep principal:b rows and UNSCOPED rows out of both.

const (
	toolMarkA    = "toolmarkalpha"
	toolMarkB    = "toolmarkbeta"
	toolMarkNone = "toolmarknone"
	toolQuery    = "wombat"
)

var toolPrincipalA = db.Scope{Kind: "principal", ID: "a"}

func toolFilterCtx() context.Context {
	return memory.WithScopes(context.Background(),
		memory.ScopeConstraint{Scope: toolPrincipalA, Mode: memory.ScopeFilter})
}

// seedToolScopes inserts one row per class in every table recall reads, and indexes the episodic
// ones. class "a" is tagged principal:a, "b" principal:b, "" is left unscoped.
func seedToolScopes(t *testing.T, store *db.Store) {
	t.Helper()
	ctx := context.Background()
	repo := db.NewMemoryScopeRepository(store)
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := store.ExecContext(ctx, q, args...); err != nil {
			t.Fatalf("seed: %v\n%s", err, q)
		}
	}
	tag := func(layer, id, class string) {
		t.Helper()
		if class == "" {
			return
		}
		if err := repo.TagMemoryScope(ctx, layer, id, db.Scope{Kind: "principal", ID: class}); err != nil {
			t.Fatalf("tag %s/%s: %v", layer, id, err)
		}
	}
	for _, c := range [][2]string{{"a", toolMarkA}, {"b", toolMarkB}, {"", toolMarkNone}} {
		cls, mark := c[0], c[1]
		ep := "ep-" + mark
		exec(`INSERT INTO episodic_memory (id, classification, content, importance, memory_state)
		      VALUES (?, 'project', ?, 5, 'active')`, ep, toolQuery+" episode "+mark)
		tag("episodic_memory", ep, cls)
		exec(`INSERT INTO memory_index (id, source_table, source_id, summary, category, confidence)
		      VALUES (?, 'episodic_memory', ?, ?, '', 0.9)`, "idx-"+ep, ep, toolQuery+" episode "+mark)

		kf := "kf-" + mark
		exec(`INSERT INTO knowledge_facts (id, subject, relation, object) VALUES (?, ?, 'knows', ?)`,
			kf, toolQuery+mark, "thing")
		tag("knowledge_facts", kf, cls)

		rel := "rel-" + mark
		exec(`INSERT INTO relationship_memory (id, entity_id, entity_name, trust_score, interaction_summary, interaction_count)
		      VALUES (?, ?, ?, 0.7, 'summary', 1)`, rel, rel, toolQuery+" entity "+mark)
		tag("relationship_memory", rel, cls)

		proc := "proc-" + mark
		exec(`INSERT INTO procedural_memory (id, name, steps, success_count, failure_count) VALUES (?, ?, '', 5, 1)`,
			proc, toolQuery+"_tool_"+mark)
		tag("procedural_memory", proc, cls)
	}
}

func assertToolOnlyA(t *testing.T, path, got string) {
	t.Helper()
	if !strings.Contains(got, toolMarkA) {
		t.Errorf("%s: principal:a row missing from %q", path, got)
	}
	for _, leak := range []string{toolMarkB, toolMarkNone} {
		if strings.Contains(got, leak) {
			t.Errorf("%s: LEAK of %s across the principal boundary: %q", path, leak, got)
		}
	}
}

func TestRecallMemory_TopicSearch_ScopeFilter_NeverCrossesPrincipal(t *testing.T) {
	store := testutil.TempStore(t)
	seedToolScopes(t, store)
	out, err := NewMemoryRecallTool(store).Execute(toolFilterCtx(), `{"query": "`+toolQuery+`", "limit": 25}`, nil)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	// Episodic comes through the FTS leg; knowledge, relationship and procedural through LIKE.
	assertToolOnlyA(t, "recall_memory topic", out.Output)
}

func TestRecallMemory_ByID_ScopeFilter_RefusesOutOfScopeRows(t *testing.T) {
	store := testutil.TempStore(t)
	seedToolScopes(t, store)
	tool := NewMemoryRecallTool(store)
	for _, id := range []string{"ep-" + toolMarkB, "ep-" + toolMarkNone, "idx-ep-" + toolMarkB, "kf-" + toolMarkB, "rel-" + toolMarkNone, "proc-" + toolMarkB} {
		out, err := tool.Execute(toolFilterCtx(), `{"memory_id": "`+id+`"}`, nil)
		if err != nil {
			t.Fatalf("execute %s: %v", id, err)
		}
		// The miss message echoes the requested id, so test for row CONTENT (every seeded row carries toolQuery).
		if strings.Contains(out.Output, toolQuery) || !strings.Contains(out.Output, emptyRecallSignal) {
			t.Errorf("recall by id %s leaked an out-of-scope row: %q", id, out.Output)
		}
	}
	out, err := tool.Execute(toolFilterCtx(), `{"memory_id": "ep-`+toolMarkA+`"}`, nil)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if !strings.Contains(out.Output, toolMarkA) {
		t.Errorf("in-scope row must still resolve by id, got %q", out.Output)
	}
}

func TestBuildMemoryIndex_ScopeFilter_NeverCrossesPrincipal(t *testing.T) {
	store := testutil.TempStore(t)
	seedToolScopes(t, store)
	// With a query: summary-match, FTS-join and tier-priority fill all run.
	assertToolOnlyA(t, "memory index (query)", BuildMemoryIndex(toolFilterCtx(), store, 30, toolQuery))
	// Without a query: tier-priority fill alone.
	assertToolOnlyA(t, "memory index (no query)", BuildMemoryIndex(toolFilterCtx(), store, 30))
}

func TestRecallMemory_NoConstraintsReturnsEveryRow(t *testing.T) {
	store := testutil.TempStore(t)
	seedToolScopes(t, store)
	out, err := NewMemoryRecallTool(store).Execute(context.Background(), `{"query": "`+toolQuery+`", "limit": 25}`, nil)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	for _, m := range []string{toolMarkA, toolMarkB, toolMarkNone} {
		if !strings.Contains(out.Output, m) {
			t.Errorf("no constraints must leave recall unchanged; %s missing from %q", m, out.Output)
		}
	}
}

// graph_query walks knowledge_facts, so a principal:a filter must remove principal:b edges and
// unscoped edges BEFORE the graph is built: a path may not be bridged through a row the principal
// may not see.
func TestGraphQueryTool_ScopeFilter_NeverBridgesThroughOutOfScopeFacts(t *testing.T) {
	store := testutil.TempStore(t)
	seedGraph(t, store, [][4]string{
		{"gf1", "Billing", "depends_on", "Ledger"},
		{"gf2", "Ledger", "depends_on", "Postgres"},
		{"gf3", "Postgres", "depends_on", "Disk"},
	})
	repo := db.NewMemoryScopeRepository(store)
	if err := repo.TagMemoryScope(context.Background(), "knowledge_facts", "gf1", toolPrincipalA); err != nil {
		t.Fatal(err)
	}
	if err := repo.TagMemoryScope(context.Background(), "knowledge_facts", "gf2", db.Scope{Kind: "principal", ID: "b"}); err != nil {
		t.Fatal(err)
	} // gf3 stays unscoped.

	res, err := NewGraphQueryTool(store).Execute(toolFilterCtx(),
		`{"operation": "path", "from": "Billing", "to": "Disk", "max_depth": 6}`, &Context{})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	var out graphPathResult
	if err := json.Unmarshal([]byte(res.Output), &out); err != nil {
		t.Fatalf("unmarshal: %v\n%s", err, res.Output)
	}
	if out.Found {
		t.Errorf("path bridged through out-of-scope facts: %s", res.Output)
	}
	if out.Graph.EdgesLoaded != 1 {
		t.Errorf("only the principal:a edge may load, got %d edges", out.Graph.EdgesLoaded)
	}
}
