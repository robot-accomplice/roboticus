package memory

import (
	"context"
	"strings"
	"testing"

	"roboticus/internal/testutil"
)

// WHY. The repair step corrects what older code wrote wrongly, every cycle, on live stores. It must
// change exactly the rows only the old code could write, keep the bytes it replaced, leave rows of
// the current code alone, and change nothing on a second run.
func TestPhaseRepair_FixesLegacyRowsOnlyAndIsIdempotent(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	raw := "Goal: good morning | Outcome: success | Model: m"
	seedEpisodic(t, store, "ep-raw", "episode_summary", raw, 5, nowStr())
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := store.ExecContext(ctx, q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	exec(`UPDATE episodic_memory SET memory_state = 'promoted', state_reason = ? WHERE id = 'ep-raw'`, legacyPromotionReasonCopied)
	seedEpisodic(t, store, "ep-new", "episode_summary", "Goal: book a table | Outcome: success", 5, nowStr())
	exec(`UPDATE episodic_memory SET memory_state = 'promoted', state_reason = ? WHERE id = 'ep-new'`, promotionReasonDistilled)

	exec(`INSERT INTO semantic_memory (id, category, key, value, confidence, memory_state, state_reason) VALUES
		('sm-raw', 'episode_summary', 'k1', ?, 0.7, 'active', ?),
		('sm-fact', 'episode_summary', 'k2', 'Mare needs a phone call to book.', 0.7, 'active', ?)`,
		raw, legacyPromotedSemanticState, legacyPromotedSemanticState)
	exec(`INSERT INTO memory_review_queue (id, layer, origin, category, key, value, provenance, untrusted_source) VALUES
		('rq-raw', 'semantic', 'consolidation', 'episode_summary', 'k3', ?, 'distilled', 'web'),
		('rq-fact', 'semantic', 'consolidation', 'episode_summary', 'k4', 'Mare needs a phone call to book.', 'distilled', 'web')`, raw)
	p := NewConsolidationPipeline()
	if n := p.phaseRepair(ctx, store); n != 3 {
		t.Fatalf("want 3 repairs (raw copy, raw review, legacy promotion), got %d", n)
	}
	state := func(q string) string {
		t.Helper()
		var s string
		if err := store.QueryRowContext(ctx, q).Scan(&s); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		return s
	}
	for q, want := range map[string]string{
		`SELECT memory_state FROM semantic_memory WHERE id = 'sm-raw'`:  "stale",
		`SELECT memory_state FROM semantic_memory WHERE id = 'sm-fact'`: "active",
		`SELECT status FROM memory_review_queue WHERE id = 'rq-raw'`:    ReviewRejected,
		`SELECT status FROM memory_review_queue WHERE id = 'rq-fact'`:   ReviewPending,
		`SELECT memory_state FROM episodic_memory WHERE id = 'ep-raw'`:  "active",
		`SELECT memory_state FROM episodic_memory WHERE id = 'ep-new'`:  "promoted",
		`SELECT COUNT(*) FROM memory_repairs`:                           "3",
	} {
		if got := state(q); got != want {
			t.Errorf("%s = %q, want %q", q, got, want)
		}
	}
	var before string
	_ = store.QueryRowContext(ctx, `SELECT before_json FROM memory_repairs WHERE source_id = 'sm-raw'`).Scan(&before)
	if !strings.Contains(before, raw) {
		t.Errorf("the repair must keep the bytes it replaced, got %q", before)
	}
	if n := p.phaseRepair(ctx, store); n != 0 {
		t.Fatalf("a second run must change nothing, got %d", n)
	}
}
