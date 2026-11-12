package memory

import (
	"context"
	"sort"
	"strings"
	"testing"

	"kopos/internal/db"
	"kopos/testutil"
)

// The EA role's `principal` scope is a hard privacy boundary: a filter on principal:a must never
// surface a principal:b row or an UNSCOPED row, through any retrieval path. Each test below seeds
// one row per class (a, b, unscoped), runs one path, and fails if a b or unscoped marker appears.

const (
	markA    = "markalpha"
	markB    = "markbeta"
	markNone = "marknone"
	// scopeQuery matches every seeded row lexically, so only the filter can separate them.
	scopeQuery = "quokka"
)

var (
	principalA = db.Scope{Kind: "principal", ID: "a"}
	principalB = db.Scope{Kind: "principal", ID: "b"}
)

func filterCtx(s db.Scope) context.Context {
	return WithScopes(context.Background(), ScopeConstraint{Scope: s, Mode: ScopeFilter})
}

// scopeSeeder inserts rows and tags them. class is "a", "b" or "" (unscoped).
type scopeSeeder struct {
	t     *testing.T
	store *db.Store
}

func (s scopeSeeder) exec(q string, args ...any) {
	s.t.Helper()
	if _, err := s.store.ExecContext(context.Background(), q, args...); err != nil {
		s.t.Fatalf("seed: %v\n%s", err, q)
	}
}

func (s scopeSeeder) tag(layer, id, class string) {
	s.t.Helper()
	var sc db.Scope
	switch class {
	case "a":
		sc = principalA
	case "b":
		sc = principalB
	default:
		return
	}
	if err := db.NewMemoryScopeRepository(s.store).TagMemoryScope(context.Background(), layer, id, sc); err != nil {
		s.t.Fatalf("tag %s/%s: %v", layer, id, err)
	}
}

// classes returns (class, marker) for the three seeded rows.
func classes() [][2]string {
	return [][2]string{{"a", markA}, {"b", markB}, {"", markNone}}
}

// assertOnlyA fails when got lacks the A marker or carries a B or unscoped marker.
func assertOnlyA(t *testing.T, path, got string) {
	t.Helper()
	if !strings.Contains(got, markA) {
		t.Errorf("%s: principal:a row missing from %q", path, got)
	}
	for _, leak := range []string{markB, markNone} {
		if strings.Contains(got, leak) {
			t.Errorf("%s: LEAK of %s across the principal boundary: %q", path, leak, got)
		}
	}
}

func evidenceText(evs []Evidence) string {
	var b strings.Builder
	for _, e := range evs {
		b.WriteString(e.Content)
		b.WriteString("\n")
	}
	return b.String()
}

func newScopeRetriever(t *testing.T) (*Retriever, scopeSeeder) {
	t.Helper()
	store := testutil.TempStore(t)
	return NewRetriever(DefaultRetrievalConfig(), DefaultTierBudget(), store), scopeSeeder{t: t, store: store}
}

// queries covers the search legs (FTS/hybrid) and the browse/recency legs (a query that matches
// nothing), because each leg is a separate SQL statement that needs its own filter.
var scopeQueries = []string{scopeQuery, "zzznomatchzzz", ""}

func TestScopeFilter_SemanticTier_NeverCrossesPrincipal(t *testing.T) {
	mr, s := newScopeRetriever(t)
	for i, c := range classes() {
		id := "sem-" + c[0] + string(rune('0'+i))
		s.exec(`INSERT INTO semantic_memory (id, category, key, value) VALUES (?, 'fact', ?, ?)`,
			id, "k"+c[1], scopeQuery+" "+c[1])
		s.tag("semantic_memory", id, c[0])
	}
	for _, mode := range []RetrievalMode{RetrievalHybrid, RetrievalRecency} {
		for _, q := range scopeQueries {
			got := evidenceText(mr.retrieveSemanticEvidence(filterCtx(principalA), q, nil, mode, 2000))
			if strings.Contains(got, markB) || strings.Contains(got, markNone) {
				t.Errorf("semantic mode=%v query=%q leaked: %q", mode, q, got)
			}
		}
	}
	assertOnlyA(t, "semantic/search", evidenceText(mr.retrieveSemanticEvidence(filterCtx(principalA), scopeQuery, nil, RetrievalHybrid, 2000)))
}

func TestScopeFilter_EpisodicTier_NeverCrossesPrincipal(t *testing.T) {
	mr, s := newScopeRetriever(t)
	// active rows feed legs 1 and 2; promoted rows feed legs 3a and 3b.
	for _, state := range []string{"active", "promoted"} {
		for _, c := range classes() {
			id := "epi-" + state + "-" + c[0] + c[1]
			s.exec(`INSERT INTO episodic_memory (id, classification, content, memory_state) VALUES (?, 'test', ?, ?)`,
				id, scopeQuery+" "+state+" "+c[1], state)
			s.tag("episodic_memory", id, c[0])
		}
	}
	for _, q := range scopeQueries {
		got := mr.retrieveEpisodic(filterCtx(principalA), q, nil, 4000, 10)
		for _, leak := range []string{markB, markNone} {
			if strings.Contains(got, leak) {
				t.Errorf("episodic query=%q leaked %s: %q", q, leak, got)
			}
		}
	}
	assertOnlyA(t, "episodic/search", mr.retrieveEpisodic(filterCtx(principalA), scopeQuery, nil, 4000, 10))
	// The promoted-only recency leg (3b) runs when nothing else matched.
	s.exec(`UPDATE episodic_memory SET memory_state = 'promoted'`)
	got := mr.retrieveEpisodic(filterCtx(principalA), "zzznomatchzzz", nil, 4000, 10)
	if !strings.Contains(got, markA) || strings.Contains(got, markB) || strings.Contains(got, markNone) {
		t.Errorf("episodic promoted recency leg: %q", got)
	}
}

func TestScopeFilter_AmbientRecent_NeverCrossesPrincipal(t *testing.T) {
	mr, s := newScopeRetriever(t)
	for _, c := range classes() {
		id := "amb-" + c[0] + c[1]
		s.exec(`INSERT INTO episodic_memory (id, classification, content) VALUES (?, 'test', ?)`, id, c[1])
		s.tag("episodic_memory", id, c[0])
	}
	assertOnlyA(t, "ambient", mr.retrieveAmbientRecent(filterCtx(principalA), 2))
}

func TestScopeFilter_RelationshipAndGraph_NeverCrossPrincipal(t *testing.T) {
	mr, s := newScopeRetriever(t)
	for _, c := range classes() {
		rid := "rel-" + c[0] + c[1]
		s.exec(`INSERT INTO relationship_memory (id, entity_id, entity_name, interaction_summary) VALUES (?, ?, ?, ?)`,
			rid, "ent-"+c[1], scopeQuery+" "+c[1], scopeQuery+" "+c[1])
		s.tag("relationship_memory", rid, c[0])
		kid := "kf-" + c[0] + c[1]
		s.exec(`INSERT INTO knowledge_facts (id, subject, relation, object) VALUES (?, ?, 'knows', ?)`,
			kid, scopeQuery+c[1], "thing"+c[1])
		s.tag("knowledge_facts", kid, c[0])
	}
	for _, mode := range []RetrievalMode{RetrievalHybrid, RetrievalRecency} {
		for _, q := range scopeQueries {
			got := evidenceText(mr.retrieveRelationshipEvidence(filterCtx(principalA), q, nil, mode, 4000))
			for _, leak := range []string{markB, markNone} {
				if strings.Contains(got, leak) {
					t.Errorf("relationship/graph mode=%v query=%q leaked %s: %q", mode, q, leak, got)
				}
			}
		}
	}
	got := evidenceText(mr.retrieveRelationshipEvidence(filterCtx(principalA), scopeQuery, nil, RetrievalHybrid, 4000))
	if !strings.Contains(got, markA) {
		t.Errorf("relationship/graph: principal:a rows missing: %q", got)
	}
}

func TestScopeFilter_ProceduralTier_NeverCrossesPrincipal(t *testing.T) {
	mr, s := newScopeRetriever(t)
	for _, c := range classes() {
		pid := "proc-" + c[0] + c[1]
		s.exec(`INSERT INTO procedural_memory (id, name, steps, success_count, failure_count) VALUES (?, ?, '', 5, 1)`,
			pid, scopeQuery+"_tool_"+c[1])
		s.tag("procedural_memory", pid, c[0])
		oid := "out-" + c[0] + c[1]
		s.exec(`INSERT INTO semantic_memory (id, category, key, value) VALUES (?, 'procedural_outcome', ?, ?)`,
			oid, "ok"+c[1], scopeQuery+" outcome "+c[1])
		s.tag("semantic_memory", oid, c[0])
	}
	// learned_skills is not one of the six scoped layers, so it cannot carry a scope. Under a
	// filter it must be dropped (fail closed), never surfaced unscoped.
	s.exec(`INSERT INTO learned_skills (id, name, description, steps_json, success_count, priority, memory_state)
	        VALUES ('ls1', ?, 'd', '[]', 5, 1, 'active')`, scopeQuery+"_skill_"+markNone)
	for _, q := range scopeQueries {
		for _, mode := range []RetrievalMode{RetrievalHybrid, RetrievalRecency} {
			got := mr.retrieveProceduralMemory(filterCtx(principalA), q, nil, mode, 4000)
			for _, leak := range []string{markB, markNone} {
				if strings.Contains(got, leak) {
					t.Errorf("procedural mode=%v query=%q leaked %s: %q", mode, q, leak, got)
				}
			}
		}
	}
	assertOnlyA(t, "procedural/search", mr.retrieveProceduralMemory(filterCtx(principalA), scopeQuery, nil, RetrievalHybrid, 4000))
}

func TestScopeFilter_Workflows_NeverCrossPrincipal(t *testing.T) {
	mr, s := newScopeRetriever(t)
	for _, c := range classes() {
		id := "wf-" + c[0] + c[1]
		s.exec(`INSERT INTO procedural_memory (id, name, steps, category, memory_state, confidence)
		        VALUES (?, ?, '[]', 'workflow', 'active', 0.9)`, id, scopeQuery+"_flow_"+c[1])
		s.tag("procedural_memory", id, c[0])
	}
	mm := &Manager{store: mr.store}
	for _, q := range scopeQueries {
		wfs, err := mm.findWorkflowsHybrid(filterCtx(principalA), q, nil, nil, 0.5, 5)
		if err != nil {
			t.Fatal(err)
		}
		for _, wf := range wfs {
			if strings.Contains(wf.Name, markB) || strings.Contains(wf.Name, markNone) {
				t.Errorf("findWorkflowsHybrid query=%q leaked %s", q, wf.Name)
			}
		}
	}
	wfs, err := mm.FindWorkflows(filterCtx(principalA), "", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(wfs) != 1 || !strings.Contains(wfs[0].Name, markA) {
		t.Errorf("FindWorkflows under filter = %+v, want only the principal:a workflow", wfs)
	}
}

func TestScopeFilter_WorkingMemory_NeverCrossesPrincipal(t *testing.T) {
	mr, s := newScopeRetriever(t)
	sess := testutil.SeedSession(t, s.store, "agent1", "api")
	for _, c := range classes() {
		id := "wm-" + c[0] + c[1]
		s.exec(`INSERT INTO working_memory (id, session_id, entry_type, content) VALUES (?, ?, 'note', ?)`,
			id, sess, scopeQuery+" "+c[1])
		s.tag("working_memory", id, c[0])
	}
	assertOnlyA(t, "working", mr.retrieveWorkingMemory(filterCtx(principalA), sess, scopeQuery, 2000))

	// The empty-working-memory fallback injects a session summary from semantic_memory; it must
	// honour the filter too.
	empty := testutil.SeedSession(t, s.store, "agent1", "api2")
	s.exec(`INSERT INTO semantic_memory (id, category, key, value) VALUES ('ss-none', 'session_summary', 'k', ?)`, markNone)
	if got := mr.retrieveWorkingMemory(filterCtx(principalA), empty, scopeQuery, 2000); strings.Contains(got, markNone) {
		t.Errorf("session_summary fallback leaked an unscoped row: %q", got)
	}
}

// fakeIndex returns a fixed result list regardless of the query, to exercise the ANN post-filter.
type fakeIndex struct{ results []db.VectorSearchResult }

func (f fakeIndex) Search([]float32, int) []db.VectorSearchResult { return f.results }
func (fakeIndex) AddEntry(db.VectorEntry)                         {}
func (fakeIndex) IsBuilt() bool                                   { return true }
func (f fakeIndex) EntryCount() int                               { return len(f.results) }

func TestScopeFilter_ANNPath_NeverCrossesPrincipal(t *testing.T) {
	mr, s := newScopeRetriever(t)
	var results []db.VectorSearchResult
	for _, c := range classes() {
		id := "ann-" + c[0] + c[1]
		s.exec(`INSERT INTO episodic_memory (id, classification, content) VALUES (?, 'test', ?)`, id, c[1])
		s.tag("episodic_memory", id, c[0])
		results = append(results, db.VectorSearchResult{SourceTable: "episodic_memory", SourceID: id, ContentPreview: c[1], Similarity: 0.9})
	}
	mr.SetVectorIndex(fakeIndex{results: results})
	got := mr.RetrieveWithANN(filterCtx(principalA), []float32{1}, 10)
	if len(got) != 1 || got[0].ContentPreview != markA {
		t.Errorf("ANN under filter = %+v, want only the principal:a entry", got)
	}
	if all := mr.RetrieveWithANN(context.Background(), []float32{1}, 10); len(all) != 3 {
		t.Errorf("ANN with no constraints must be unchanged, got %d entries", len(all))
	}
}

func TestScopeFilter_EndToEndRetrieve_NeverCrossesPrincipal(t *testing.T) {
	mr, s := newScopeRetriever(t)
	sess := testutil.SeedSession(t, s.store, "agent1", "api")
	for _, c := range classes() {
		sid := "e2e-sem-" + c[0] + c[1]
		s.exec(`INSERT INTO semantic_memory (id, category, key, value) VALUES (?, 'fact', ?, ?)`, sid, "k"+c[1], scopeQuery+" "+c[1])
		s.tag("semantic_memory", sid, c[0])
		eid := "e2e-epi-" + c[0] + c[1]
		s.exec(`INSERT INTO episodic_memory (id, classification, content) VALUES (?, 'test', ?)`, eid, scopeQuery+" "+c[1])
		s.tag("episodic_memory", eid, c[0])
	}
	got, _ := mr.RetrieveWithMetrics(filterCtx(principalA), sess, "what do you know about the "+scopeQuery+"?", 4000)
	assertOnlyA(t, "end-to-end", got)
}

// With no constraints (or an empty WithScopes) retrieval is exactly what it was before E9.
func TestScopeFilter_NoConstraintsLeavesRetrievalUnchanged(t *testing.T) {
	mr, s := newScopeRetriever(t)
	for _, c := range classes() {
		id := "plain-" + c[0] + c[1]
		s.exec(`INSERT INTO semantic_memory (id, category, key, value) VALUES (?, 'fact', ?, ?)`, id, "k"+c[1], scopeQuery+" "+c[1])
		s.tag("semantic_memory", id, c[0])
	}
	// Rows tie on every ranking column, so compare the sorted lines: the order of ties is not part
	// of the contract, the set of rows is.
	sortedLines := func(evs []Evidence) string {
		lines := strings.Split(strings.TrimSpace(evidenceText(evs)), "\n")
		sort.Strings(lines)
		return strings.Join(lines, "\n")
	}
	plain := sortedLines(mr.retrieveSemanticEvidence(context.Background(), scopeQuery, nil, RetrievalHybrid, 2000))
	empty := sortedLines(mr.retrieveSemanticEvidence(WithScopes(context.Background()), scopeQuery, nil, RetrievalHybrid, 2000))
	if plain != empty {
		t.Errorf("WithScopes() with no constraints changed retrieval:\n%q\n%q", plain, empty)
	}
	for _, m := range []string{markA, markB, markNone} {
		if !strings.Contains(plain, m) {
			t.Errorf("unfiltered retrieval must return every row, missing %s: %q", m, plain)
		}
	}
}

// A boost constraint never removes rows; only a filter does.
func TestScopeBoost_DoesNotFilter(t *testing.T) {
	mr, s := newScopeRetriever(t)
	for _, c := range classes() {
		id := "boost-" + c[0] + c[1]
		s.exec(`INSERT INTO semantic_memory (id, category, key, value) VALUES (?, 'fact', ?, ?)`, id, "k"+c[1], scopeQuery+" "+c[1])
		s.tag("semantic_memory", id, c[0])
	}
	ctx := WithScopes(context.Background(), ScopeConstraint{Scope: principalA, Mode: ScopeBoost})
	got := evidenceText(mr.retrieveSemanticEvidence(ctx, scopeQuery, nil, RetrievalHybrid, 2000))
	for _, m := range []string{markA, markB, markNone} {
		if !strings.Contains(got, m) {
			t.Errorf("a boost must not drop rows, missing %s: %q", m, got)
		}
	}
}
