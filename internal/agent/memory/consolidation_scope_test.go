package memory

import (
	"context"
	"testing"

	"roboticus/internal/db"
	"roboticus/internal/testutil"
)

// Consolidation rewrites memory (merges, promotes, deletes). Each rewrite must keep the scope
// boundary: a row from one principal must never be merged into, or promoted into, a row another
// principal can read. These tests seed scoped rows and run the real phases.

func tagRow(t *testing.T, store *db.Store, layer, id string, scopes ...db.Scope) {
	t.Helper()
	if err := db.NewMemoryScopeRepository(store).TagMemoryScope(context.Background(), layer, id, scopes...); err != nil {
		t.Fatalf("tag %s/%s: %v", layer, id, err)
	}
}

func rowState(t *testing.T, store *db.Store, table, id string) string {
	t.Helper()
	var s string
	if err := store.QueryRowContext(context.Background(), `SELECT memory_state FROM `+table+` WHERE id = ?`, id).Scan(&s); err != nil {
		t.Fatalf("state %s/%s: %v", table, id, err)
	}
	return s
}

func scopesOf(t *testing.T, store *db.Store, layer, id string) []db.Scope {
	t.Helper()
	got, err := db.NewMemoryScopeRepository(store).ListMemoryScopes(context.Background(), layer, id)
	if err != nil {
		t.Fatalf("list scopes: %v", err)
	}
	return got
}

func TestDedup_NeverMergesRowsWithDifferentScopeSets(t *testing.T) {
	for _, tc := range []struct {
		name           string
		scopeA, scopeB []db.Scope
		wantDeduped    int
	}{
		{"principal a vs b", []db.Scope{principalA}, []db.Scope{principalB}, 0},
		{"scoped vs unscoped", []db.Scope{principalA}, nil, 0},
		{"a vs a plus project", []db.Scope{principalA}, []db.Scope{principalA, projectX}, 0},
		{"same set merges as before", []db.Scope{principalA}, []db.Scope{principalA}, 1},
		{"both unscoped merge as before", nil, nil, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := testutil.TempStore(t)
			seedEpisodic(t, store, "ep1", "fact", "the cat sat on the mat in the sun", 5, nowStr())
			seedEpisodic(t, store, "ep2", "fact", "the cat sat on the mat in the sun today", 7, nowStr())
			if tc.scopeA != nil {
				tagRow(t, store, "episodic_memory", "ep1", tc.scopeA...)
			}
			if tc.scopeB != nil {
				tagRow(t, store, "episodic_memory", "ep2", tc.scopeB...)
			}
			pipe := NewConsolidationPipeline()
			pipe.MinInterval = 0

			got := pipe.phaseWithinTierDedup(context.Background(), store)

			if got != tc.wantDeduped {
				t.Errorf("deduped = %d, want %d", got, tc.wantDeduped)
			}
			if tc.wantDeduped == 0 && (rowState(t, store, "episodic_memory", "ep1") != "active" || rowState(t, store, "episodic_memory", "ep2") != "active") {
				t.Errorf("rows with different scope sets must both stay active")
			}
		})
	}
}

func TestDedup_SemanticTierKeepsDifferentScopeSets(t *testing.T) {
	store := testutil.TempStore(t)
	seedSemantic(t, store, "s1", "fact", "k1", "the cat sat on the mat in the sun", 0.5, nowStr())
	seedSemantic(t, store, "s2", "fact", "k2", "the cat sat on the mat in the sun today", 0.9, nowStr())
	tagRow(t, store, "semantic_memory", "s1", principalA)
	tagRow(t, store, "semantic_memory", "s2", principalB)
	pipe := NewConsolidationPipeline()

	if got := pipe.phaseWithinTierDedup(context.Background(), store); got != 0 {
		t.Errorf("deduped = %d, want 0 across principals", got)
	}
}

// Dedup deletes information, so when the scope lookup fails it must do nothing (fail closed).
func TestDedup_ScopeLookupFailureDedupsNothing(t *testing.T) {
	store := testutil.TempStore(t)
	seedEpisodic(t, store, "ep1", "fact", "the cat sat on the mat in the sun", 5, nowStr())
	seedEpisodic(t, store, "ep2", "fact", "the cat sat on the mat in the sun today", 7, nowStr())
	if _, err := store.ExecContext(context.Background(), `ALTER TABLE memory_scope RENAME TO memory_scope_gone`); err != nil {
		t.Fatalf("break lookup: %v", err)
	}
	pipe := NewConsolidationPipeline()

	if got := pipe.phaseWithinTierDedup(context.Background(), store); got != 0 {
		t.Errorf("deduped = %d, want 0 when scopes cannot be read", got)
	}
}

// Three weather rows per principal, similar enough to group across principals. The texts differ
// per principal so the within-tier dedup does not merge them first.
var (
	weatherA = []string{
		"user asked about weather forecast details report",
		"user asked about weather forecast temperature update",
		"user asked about weather forecast wind conditions",
	}
	weatherB = []string{
		"user asked about weather forecast humidity levels",
		"user asked about weather forecast pressure readings",
		"user asked about weather forecast rain totals",
	}
)

func seedWeather(t *testing.T, store *db.Store, prefix string, texts []string, scopes ...db.Scope) {
	t.Helper()
	for i, text := range texts {
		id := prefix + string(rune('1'+i))
		seedEpisodic(t, store, id, "tool_event", text, 5, nowStr())
		if len(scopes) > 0 {
			tagRow(t, store, "episodic_memory", id, scopes...)
		}
	}
}

func promotedSemanticIDs(t *testing.T, store *db.Store) []string {
	t.Helper()
	rows, err := store.QueryContext(context.Background(), `SELECT id FROM semantic_memory WHERE state_reason = 'promoted from episodic' ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var ids []string
	for rows.Next() {
		var id string
		_ = rows.Scan(&id)
		ids = append(ids, id)
	}
	return ids
}

func TestPromotion_CarriesSourceScopesToSemanticRow(t *testing.T) {
	store := testutil.TempStore(t)
	seedWeather(t, store, "a", weatherA, principalA, projectX)
	pipe := NewConsolidationPipeline()
	pipe.Distiller = &mockDistiller{} // promotion needs a distilled fact
	pipe.MinInterval = 0

	r := pipe.Run(context.Background(), store)

	ids := promotedSemanticIDs(t, store)
	if len(ids) != 1 {
		t.Fatalf("promoted semantic rows = %d, want 1", len(ids))
	}
	got := db.ScopeKey(scopesOf(t, store, "semantic_memory", ids[0]))
	if want := db.ScopeKey([]db.Scope{principalA, projectX}); got != want {
		t.Errorf("promoted row scopes = %q, want the sources' %q", got, want)
	}
	if r.ScopesCopied != 2 {
		t.Errorf("report ScopesCopied = %d, want 2", r.ScopesCopied)
	}
}

// Promotion makes a new row from several rows. If it grouped rows of different principals, the
// result would carry both scopes and a filter on principal:a would return text from principal:b.
// So a group forms only inside one scope set.
func TestPromotion_NeverGroupsAcrossScopeSets(t *testing.T) {
	store := testutil.TempStore(t)
	seedWeather(t, store, "a", weatherA, principalA)
	seedWeather(t, store, "b", weatherB, principalB)
	pipe := NewConsolidationPipeline()
	pipe.Distiller = &mockDistiller{} // promotion needs a distilled fact
	pipe.MinInterval = 0

	r := pipe.Run(context.Background(), store)

	if r.Promoted != 2 {
		t.Fatalf("promoted = %d, want 2 (one group per principal)", r.Promoted)
	}
	byScope := map[string]int{}
	for _, id := range promotedSemanticIDs(t, store) {
		byScope[db.ScopeKey(scopesOf(t, store, "semantic_memory", id))]++
	}
	if byScope[db.ScopeKey([]db.Scope{principalA})] != 1 || byScope[db.ScopeKey([]db.Scope{principalB})] != 1 || len(byScope) != 2 {
		t.Errorf("each principal needs exactly one semantic row carrying only its own scope, got %v", byScope)
	}
}

func TestPromotion_MixedScopeRowsDoNotFormAGroup(t *testing.T) {
	store := testutil.TempStore(t)
	seedWeather(t, store, "a", weatherA[:2], principalA)
	seedEpisodic(t, store, "b1", "tool_event", weatherB[0], 5, nowStr())
	tagRow(t, store, "episodic_memory", "b1", principalB)
	pipe := NewConsolidationPipeline()
	pipe.MinInterval = 0

	if r := pipe.Run(context.Background(), store); r.Promoted != 0 {
		t.Errorf("promoted = %d, want 0: only two rows share a scope set", r.Promoted)
	}
}

func TestPromotion_UnscopedGroupGivesUnscopedRow(t *testing.T) {
	store := testutil.TempStore(t)
	seedWeather(t, store, "u", weatherA)
	pipe := NewConsolidationPipeline()
	pipe.Distiller = &mockDistiller{} // promotion needs a distilled fact
	pipe.MinInterval = 0

	r := pipe.Run(context.Background(), store)

	ids := promotedSemanticIDs(t, store)
	if r.Promoted != 1 || len(ids) != 1 || len(scopesOf(t, store, "semantic_memory", ids[0])) != 0 || r.ScopesCopied != 0 {
		t.Errorf("unscoped sources must give an unscoped row and copy nothing: promoted=%d ids=%v copied=%d", r.Promoted, ids, r.ScopesCopied)
	}
}

// The promotion upserts on (category, key). The same text under another principal must not land
// on that principal's existing semantic row: it would overwrite the row and widen its scopes.
func TestPromotion_NeverUpsertsOntoAnotherPrincipalsRow(t *testing.T) {
	store := testutil.TempStore(t)
	seedWeather(t, store, "a", weatherA, principalA)
	longest := weatherA[1]
	seedSemantic(t, store, "preb", "tool_event", semanticKey(longest), "principal b private value", 0.9, nowStr())
	tagRow(t, store, "semantic_memory", "preb", principalB)
	pipe := NewConsolidationPipeline()
	pipe.MinInterval = 0

	pipe.Run(context.Background(), store)

	var value string
	_ = store.QueryRowContext(context.Background(), `SELECT value FROM semantic_memory WHERE id = 'preb'`).Scan(&value)
	if value != "principal b private value" {
		t.Errorf("principal b's row was overwritten: %q", value)
	}
	if got := db.ScopeKey(scopesOf(t, store, "semantic_memory", "preb")); got != db.ScopeKey([]db.Scope{principalB}) {
		t.Errorf("principal b's row scopes changed: %q", got)
	}
}

func TestOrphanCleanup_SweepsScopeRowsOfDeletedMemory(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	seedSemantic(t, store, "live", "fact", "k1", "kept", 0.5, nowStr())
	tagRow(t, store, "semantic_memory", "live", principalA)
	// The delete triggers already remove tags of rows deleted in SQL. The sweep is the backstop for
	// deletes that bypass them (a restore from a file copy), so make orphans directly.
	tagRow(t, store, "semantic_memory", "gone", principalA, projectX)
	pipe := NewConsolidationPipeline()

	total, swept := pipe.orphanCleanup(ctx, store)

	if swept != 2 {
		t.Errorf("swept = %d, want 2 (both tags of the deleted row)", swept)
	}
	if total < swept {
		t.Errorf("the orphan total %d must include the swept rows %d", total, swept)
	}
	if n := len(scopesOf(t, store, "semantic_memory", "gone")); n != 0 {
		t.Errorf("orphan scope rows remain: %d", n)
	}
	if n := len(scopesOf(t, store, "semantic_memory", "live")); n != 1 {
		t.Errorf("a live row's scope was swept: %d left", n)
	}
	if got := pipe.phaseOrphanCleanup(ctx, store); got != 0 {
		t.Errorf("a second sweep must find nothing, got %d", got)
	}
}

// Working memory is deleted by this same phase. Its tags must be gone after the same pass.
func TestOrphanCleanup_SweepsScopeRowsOfExpiredWorkingMemory(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	if _, err := store.ExecContext(ctx, `INSERT INTO sessions (id, agent_id, status) VALUES ('s-old', 'test', 'expired')`); err != nil {
		t.Fatalf("seed session: %v", err)
	}
	if _, err := store.ExecContext(ctx,
		`INSERT INTO working_memory (id, session_id, entry_type, content) VALUES ('w1', 's-old', 'note', 'x')`); err != nil {
		t.Fatalf("seed working memory: %v", err)
	}
	tagRow(t, store, "working_memory", "w1", principalA)

	NewConsolidationPipeline().orphanCleanup(ctx, store)

	if n := len(scopesOf(t, store, "working_memory", "w1")); n != 0 {
		t.Errorf("%d scope rows remain for the deleted working-memory row", n)
	}
}

func TestRun_ReportsScopesSwept(t *testing.T) {
	store := testutil.TempStore(t)
	tagRow(t, store, "semantic_memory", "gone", principalA)
	pipe := NewConsolidationPipeline()
	pipe.MinInterval = 0

	if r := pipe.Run(context.Background(), store); r.ScopesSwept != 1 {
		t.Errorf("report ScopesSwept = %d, want 1", r.ScopesSwept)
	}
}
