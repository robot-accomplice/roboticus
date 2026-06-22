package db

import (
	"context"
	"strings"
	"testing"

	"roboticus/internal/core"
)

// TestDormantContacts_SurfacesDormantSalienceRanked proves DormantContacts
// returns only contacts past the dormancy threshold with enough interaction
// history, ranked by salience (a high-interaction contact gone dark longest
// outranks a barely-known one), and excludes recent / never-interacted /
// one-off contacts. The intent: a "consider reaching out" nudge must surface the
// most-missed relationship, not raw contact volume.
func TestDormantContacts_SurfacesDormantSalienceRanked(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()

	if _, err := store.ExecContext(ctx, `
INSERT INTO relationship_memory (id, entity_id, entity_name, trust_score, interaction_count, last_interaction) VALUES
  ('dormant-strong','e-strong','Strong Tie', 0.9, 40, datetime('now','-200 days')),
  ('dormant-weak','e-weak','Weak Tie', 0.5, 3, datetime('now','-45 days')),
  ('recent','e-recent','Recent Friend', 0.9, 50, datetime('now','-2 days')),
  ('oneoff','e-oneoff','One Off', 0.5, 1, datetime('now','-300 days')),
  ('never','e-never','Never Talked', 0.5, 9, NULL),
  ('empty','e-empty','Empty Interaction', 0.5, 9, '')`); err != nil {
		t.Fatalf("seed relationship_memory: %v", err)
	}

	rows, err := NewAgencyCandidateRepository(store).DormantContacts(ctx)
	if err != nil {
		t.Fatalf("DormantContacts: %v", err)
	}

	got := make([]string, 0, len(rows))
	for _, r := range rows {
		got = append(got, r.ID)
	}
	gotSet := map[string]bool{}
	for _, id := range got {
		gotSet[id] = true
	}

	if !gotSet["dormant-strong"] || !gotSet["dormant-weak"] {
		t.Fatalf("dormant contacts must be surfaced, got %v", got)
	}
	if gotSet["recent"] {
		t.Fatalf("recently-interacted contact must not be surfaced")
	}
	if gotSet["oneoff"] {
		t.Fatalf("one-off contact (below interaction floor) must not be surfaced")
	}
	if gotSet["never"] || gotSet["empty"] {
		t.Fatalf("never/empty-last-interaction contacts must not be surfaced")
	}
	// Salience: the strong, long-dormant tie must rank above the weak, recent-ish
	// one (trust*interaction_count*dormancy_days composite).
	if len(got) < 2 || got[0] != "dormant-strong" {
		t.Fatalf("salience ranking should place dormant-strong first, got %v", got)
	}
	// DormancyDays is carried so the provider can phrase "N days ago".
	if rows[0].DormancyDays < 190 {
		t.Fatalf("dormancy_days for dormant-strong should be ~200, got %d", rows[0].DormancyDays)
	}
}

// TestDormantContacts_DoesNotResurfaceExhaustedOrParkedCandidate proves a
// dormant contact whose agency candidate already burned its executed-attempt
// budget, or that was parked, is not re-surfaced. Reuses the exact candidate-id
// and outcome accounting from the park gate (relationship-observe-<id>).
func TestDormantContacts_DoesNotResurfaceExhaustedOrParkedCandidate(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()

	if _, err := store.ExecContext(ctx, `
INSERT INTO relationship_memory (id, entity_id, entity_name, trust_score, interaction_count, last_interaction) VALUES
  ('exhausted','e-ex','Exhausted', 0.9, 20, datetime('now','-90 days')),
  ('parked','e-pk','Parked', 0.9, 20, datetime('now','-90 days')),
  ('open','e-op','Open', 0.9, 20, datetime('now','-90 days'))`); err != nil {
		t.Fatalf("seed relationship_memory: %v", err)
	}

	insertRelationshipDecision(t, store, "relationship-observe-exhausted", "executed", 3)
	insertRelationshipDecision(t, store, "relationship-observe-exhausted", "execution_failed", core.DefaultAgencyMaxCandidateAttempts-3)
	insertRelationshipDecision(t, store, "relationship-observe-parked", "parked", 1)

	rows, err := NewAgencyCandidateRepository(store).DormantContacts(ctx)
	if err != nil {
		t.Fatalf("DormantContacts: %v", err)
	}
	got := map[string]bool{}
	for _, r := range rows {
		got[r.ID] = true
	}
	if !got["open"] {
		t.Fatalf("still-open dormant contact must be surfaced, got %v", got)
	}
	if got["exhausted"] {
		t.Fatalf("exhausted candidate must not be re-surfaced")
	}
	if got["parked"] {
		t.Fatalf("parked candidate must not be re-surfaced")
	}
}

// TestDormantContacts_PlanHasNoCorrelatedSubquery guards the exhausted/parked
// accounting against regressing to a per-row correlated scan on the
// relationship_memory table (mirrors TestProactiveMemory_PlanHasNoCorrelatedSubquery).
func TestDormantContacts_PlanHasNoCorrelatedSubquery(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()

	rows, err := store.QueryContext(ctx, "EXPLAIN QUERY PLAN "+dormantContactsSQL,
		core.AgencyDormantContactDays, core.AgencyDormantContactMinInteractions,
		core.DefaultAgencyMaxCandidateAttempts, core.AgencyDormantContactLimit)
	if err != nil {
		t.Fatalf("explain query plan: %v", err)
	}
	defer func() { _ = rows.Close() }()

	var plan strings.Builder
	for rows.Next() {
		var id, parent, notUsed int
		var detail string
		if err := rows.Scan(&id, &parent, &notUsed, &detail); err != nil {
			t.Fatalf("scan plan row: %v", err)
		}
		plan.WriteString(detail)
		plan.WriteByte('\n')
	}
	if strings.Contains(plan.String(), "CORRELATED") {
		t.Fatalf("dormant-contacts plan uses a correlated subquery (per-row scan):\n%s", plan.String())
	}
}

func insertRelationshipDecision(t *testing.T, store *Store, candidateID, outcome string, n int) {
	t.Helper()
	for i := 0; i < n; i++ {
		if _, err := store.ExecContext(context.Background(), `
INSERT INTO agency_decisions (id, candidate_id, summary, scope, action_class, disposition, reason, outcome)
VALUES (?, ?, '', 'relationship', 'observe', 'observe_only', '', ?)`,
			candidateID+"-"+outcome+"-"+itoa(i), candidateID, outcome); err != nil {
			t.Fatalf("insert decision: %v", err)
		}
	}
}
