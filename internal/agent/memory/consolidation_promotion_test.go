package memory

import (
	"context"
	"fmt"
	"testing"

	"roboticus/internal/db"
	"roboticus/internal/llm"
	"roboticus/internal/testutil"
)

// TestDedupWithinTier_PreservesDistinctLoadBearingToken reproduces A6: two entries
// can exceed the Jaccard dedup threshold yet differ in a load-bearing token (a port,
// version, id, path). Marking the lower-scored one 'deduped' silently drops that
// distinct fact. Entries differing only by such a token must NOT be deduped.
func TestDedupWithinTier_PreservesDistinctLoadBearingToken(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()

	base := "the production api gateway service listens on the configured tcp network port %s for all incoming external client traffic requests"
	_, _ = store.ExecContext(ctx,
		`INSERT INTO episodic_memory (id, classification, content, importance, memory_state) VALUES (?,'fact',?,5,'active')`,
		db.NewID(), fmt.Sprintf(base, "8080"))
	_, _ = store.ExecContext(ctx,
		`INSERT INTO episodic_memory (id, classification, content, importance, memory_state) VALUES (?,'fact',?,5,'active')`,
		db.NewID(), fmt.Sprintf(base, "9090"))

	n := NewConsolidationPipeline().dedupWithinTier(ctx, store, "episodic")
	if n != 0 {
		t.Fatalf("entries differing only by a load-bearing token (8080 vs 9090) must not be deduped, got %d deduped", n)
	}
	var active int
	_ = store.QueryRowContext(ctx, `SELECT COUNT(*) FROM episodic_memory WHERE memory_state='active'`).Scan(&active)
	if active != 2 {
		t.Fatalf("both distinct entries must stay active, got %d", active)
	}
}

// mockDistiller is a test double for LLM-assisted distillation.
type mockDistiller struct {
	calls   int
	outputs []string
}

func (m *mockDistiller) Distill(_ context.Context, entries []string) (string, error) {
	m.calls++
	if m.calls <= len(m.outputs) {
		return m.outputs[m.calls-1], nil
	}
	return "distilled fact from " + string(rune('0'+len(entries))) + " entries", nil
}

func TestEpisodicPromotion_LLMDistillation(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()

	// Seed 3 similar-but-not-identical episodic entries.
	// Must have Jaccard > 0.5 (promotion threshold) but < 0.85 (dedup threshold)
	// so they survive dedup and trigger promotion.
	variants := []string{
		"the server deployment failed because of permission error on nginx config file in production",
		"the server deployment failed because of ownership error on apache config file in staging",
		"the server deployment failed because of access error on haproxy config file in development",
	}
	for _, v := range variants {
		_, _ = store.ExecContext(ctx,
			`INSERT INTO episodic_memory (id, classification, content, importance)
			 VALUES (?, 'tool_event', ?, 5)`,
			db.NewID(), v)
	}

	distilledFact := "Server deployments fail when config file permissions are wrong."
	distiller := &mockDistiller{outputs: []string{distilledFact}}

	pipe := NewConsolidationPipeline()
	pipe.MinInterval = 0
	pipe.Distiller = distiller
	report := pipe.Run(ctx, store)

	if report.Promoted < 1 {
		t.Errorf("expected at least 1 promotion, got %d", report.Promoted)
	}
	if distiller.calls < 1 {
		t.Error("expected distiller to be called at least once")
	}

	// Verify the semantic value is the distilled output, not raw episodic text.
	var value string
	err := store.QueryRowContext(ctx,
		`SELECT value FROM semantic_memory WHERE memory_state = 'active' AND state_reason = 'promoted from episodic'`).Scan(&value)
	if err != nil {
		t.Fatalf("query semantic: %v", err)
	}
	if value != distilledFact {
		t.Errorf("expected distilled value %q, got: %q", distilledFact, value)
	}
}

// WHY. Semantic memory holds facts. Copying the longest raw episode when no distilled fact exists
// made whole episode summaries into "facts" (12 rows in the 2026-12-09 RCA). Without distillation the
// group must wait, still active, for a run that can distill it.
func TestEpisodicPromotion_WithoutDistillationTheGroupWaits(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()

	variants := []string{
		"the database migration failed because of schema error on users table in production",
		"the database migration failed because of constraint error on orders table in staging",
		"the database migration failed because of type error on products table in development",
	}
	for _, v := range variants {
		_, _ = store.ExecContext(ctx,
			`INSERT INTO episodic_memory (id, classification, content, importance)
			 VALUES (?, 'tool_event', ?, 5)`,
			db.NewID(), v)
	}

	pipe := NewConsolidationPipeline()
	pipe.MinInterval = 0
	if report := pipe.Run(ctx, store); report.Promoted != 0 {
		t.Fatalf("want no promotion without distillation, got %d", report.Promoted)
	}
	var semantic, active int
	_ = store.QueryRowContext(ctx, `SELECT COUNT(*) FROM semantic_memory`).Scan(&semantic)
	_ = store.QueryRowContext(ctx, `SELECT COUNT(*) FROM episodic_memory WHERE memory_state = 'active'`).Scan(&active)
	if semantic != 0 || active != len(variants) {
		t.Fatalf("want no semantic row and %d active episodes, got %d semantic and %d active", len(variants), semantic, active)
	}
}

// TestEpisodicPromotion_DistinctFactSharingPrefixNotLost reproduces A1: the promotion
// key was a bare 80-char content prefix with no disambiguating hash, and the
// ON CONFLICT(category,key) upsert never wrote value=excluded.value. So a promoted
// fact whose longest member shares its first 80 chars with an existing semantic entry
// of the same category collides on (category,key) and its distilled value is silently
// discarded. Here a pre-existing semantic row occupies the colliding key; the promoted
// fact must still land somewhere rather than vanish.
func TestEpisodicPromotion_DistinctFactSharingPrefixNotLost(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()

	// 83-char shared prefix -> every variant truncates to the SAME 80-char key,
	// so the promotion key is deterministic regardless of which entry scores "best".
	prefix := "the production incident postmortem review meeting notes summary document reference "
	if len(prefix) < 80 {
		t.Fatalf("prefix must exceed the 80-char key truncation, got %d", len(prefix))
	}
	collidingKey := prefix[:80]

	// A distinct pre-existing semantic fact already occupies that (category,key).
	_, _ = store.ExecContext(ctx,
		`INSERT INTO semantic_memory (id, category, key, value, confidence, memory_state)
		 VALUES (?, 'tool_event', ?, 'unrelated preexisting fact about billing cycles', 0.7, 'active')`,
		db.NewID(), collidingKey)

	// Episodic cluster: shared 80-char prefix + varied suffixes (Jaccard 0.5-0.85 so
	// it survives dedup and promotes). best.content[:80] == collidingKey.
	for _, s := range []string{
		"root cause was expired tls certificate on gateway alpha node one",
		"root cause was misconfigured dns entry on gateway beta node two",
		"root cause was exhausted disk quota on gateway gamma node three",
	} {
		_, _ = store.ExecContext(ctx,
			`INSERT INTO episodic_memory (id, classification, content, importance)
			 VALUES (?, 'tool_event', ?, 5)`,
			db.NewID(), prefix+s)
	}

	distilled := "DISTILLED PROMOTED FACT gateway node incident root causes"
	pipe := NewConsolidationPipeline()
	pipe.MinInterval = 0
	pipe.Distiller = &mockDistiller{outputs: []string{distilled}}
	report := pipe.Run(ctx, store)
	if report.Promoted < 1 {
		t.Fatalf("precondition: expected the episodic cluster to promote, got %d (deduped=%d)", report.Promoted, report.Deduped)
	}

	// The distilled promoted fact must be present — not silently dropped by the
	// key collision with the pre-existing entry.
	var found int
	if err := store.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM semantic_memory WHERE value = ?`, distilled).Scan(&found); err != nil {
		t.Fatalf("query promoted value: %v", err)
	}
	if found < 1 {
		t.Fatalf("promoted distilled fact was lost to the 80-char key collision (value not found)")
	}
}

// TestTierStateSync_DemotesStaleEpisodicIndex reproduces A2: Phase4TierStateSync's
// episodic branch filtered source_table='episodic' but every writer stores
// 'episodic_memory', so the branch matched zero rows and a stale/promoted episodic
// entry's index confidence was never demoted — superseded episodic facts keep
// surfacing at full confidence.
func TestTierStateSync_DemotesStaleEpisodicIndex(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()

	epID := db.NewID()
	_, _ = store.ExecContext(ctx,
		`INSERT INTO episodic_memory (id, classification, content, importance, memory_state)
		 VALUES (?, 'tool_event', 'a stale episodic fact that should stop surfacing', 5, 'stale')`, epID)
	_, _ = store.ExecContext(ctx,
		`INSERT INTO memory_index (id, source_table, source_id, summary, confidence)
		 VALUES (?, 'episodic_memory', ?, 'summary', 0.9)`, db.NewID(), epID)

	NewConsolidationPipeline().Phase4TierStateSync(ctx, store)

	var conf float64
	if err := store.QueryRowContext(ctx,
		`SELECT confidence FROM memory_index WHERE source_id = ?`, epID).Scan(&conf); err != nil {
		t.Fatalf("query index confidence: %v", err)
	}
	if conf > 0.1 {
		t.Fatalf("stale episodic index confidence should be demoted to 0.1, got %.2f (dead branch)", conf)
	}
}

func TestEpisodicPromotion_CostCap(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()

	// Create 6 groups of 3 similar entries (6 promotions needed).
	for g := 0; g < 6; g++ {
		baseContent := "group " + string(rune('A'+g)) + " the repeated event content that is long enough to be similar"
		for i := 0; i < 3; i++ {
			_, _ = store.ExecContext(ctx,
				`INSERT INTO episodic_memory (id, classification, content, importance)
				 VALUES (?, 'tool_event', ?, 5)`,
				db.NewID(), baseContent)
		}
	}

	distiller := &mockDistiller{}
	pipe := NewConsolidationPipeline()
	pipe.MinInterval = 0
	pipe.Distiller = distiller
	pipe.MaxDistillPerRun = 3
	pipe.Run(ctx, store)

	if distiller.calls > 3 {
		t.Errorf("expected max 3 distill calls (cost cap), got %d", distiller.calls)
	}
}

func TestContradictionDetection_SupersedesOlder(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	ec := llm.NewEmbeddingClient(nil) // n-gram fallback

	// Insert "old" entry with old created_at AND updated_at.
	oldID := db.NewID()
	_, _ = store.ExecContext(ctx,
		`INSERT INTO semantic_memory (id, category, key, value, created_at, updated_at)
		 VALUES (?, 'knowledge', 'deployment tool', 'deployment uses Docker containers', datetime('now', '-1 hour'), datetime('now', '-1 hour'))`,
		oldID)

	// Insert consolidation log marking the boundary.
	_, _ = store.ExecContext(ctx,
		`INSERT INTO consolidation_log (id, indexed, deduped, promoted, confidence_decayed, importance_decayed, pruned, orphaned, created_at)
		 VALUES (?, 0, 0, 0, 0, 0, 0, 0, datetime('now', '-30 minutes'))`,
		db.NewID())

	// Insert contradicting "new" entry after the boundary.
	newID := db.NewID()
	_, _ = store.ExecContext(ctx,
		`INSERT INTO semantic_memory (id, category, key, value, created_at)
		 VALUES (?, 'knowledge', 'deployment system', 'deployment uses Podman containers', datetime('now'))`,
		newID)

	pipe := NewConsolidationPipeline()
	pipe.MinInterval = 0
	pipe.EmbedClient = ec
	report := pipe.Run(ctx, store)

	if report.Superseded < 1 {
		t.Errorf("expected at least 1 superseded entry, got %d", report.Superseded)
	}

	// Verify old entry is stale.
	var state string
	err := store.QueryRowContext(ctx,
		`SELECT memory_state FROM semantic_memory WHERE id = ?`, oldID).Scan(&state)
	if err != nil {
		t.Fatalf("query old entry: %v", err)
	}
	if state != "stale" {
		t.Errorf("old contradicting entry should be stale, got: %s", state)
	}

	// Verify new entry is still active.
	err = store.QueryRowContext(ctx,
		`SELECT memory_state FROM semantic_memory WHERE id = ?`, newID).Scan(&state)
	if err != nil {
		t.Fatalf("query new entry: %v", err)
	}
	if state != "active" {
		t.Errorf("new entry should still be active, got: %s", state)
	}
}

func TestContradictionDetection_BothPreExisting(t *testing.T) {
	// Two contradicting entries that BOTH predate the last consolidation.
	// The broader scope should still detect and supersede the older one.
	store := testutil.TempStore(t)
	ctx := context.Background()
	ec := llm.NewEmbeddingClient(nil)

	// Both entries created "before" consolidation cutoff.
	_, _ = store.ExecContext(ctx,
		`INSERT INTO semantic_memory (id, category, key, value, created_at)
		 VALUES (?, 'knowledge', 'db_old', 'the system uses PostgreSQL database for storage', datetime('now', '-2 hours'))`,
		db.NewID())
	_, _ = store.ExecContext(ctx,
		`INSERT INTO semantic_memory (id, category, key, value, created_at)
		 VALUES (?, 'knowledge', 'db_new', 'the system uses SQLite database for storage', datetime('now', '-1 hour'))`,
		db.NewID())

	// Consolidation log entry that predates both entries (old approach would miss both).
	_, _ = store.ExecContext(ctx,
		`INSERT INTO consolidation_log (id, indexed, deduped, promoted, confidence_decayed, importance_decayed, pruned, orphaned, created_at)
		 VALUES (?, 0, 0, 0, 0, 0, 0, 0, datetime('now', '-3 hours'))`,
		db.NewID())

	pipe := NewConsolidationPipeline()
	pipe.MinInterval = 0
	pipe.EmbedClient = ec
	report := pipe.Run(ctx, store)

	if report.Superseded < 1 {
		t.Errorf("expected at least 1 superseded even for pre-existing entries, got %d", report.Superseded)
	}
}

func TestContradictionDetection_DifferentSubjectNotSuperseded(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	ec := llm.NewEmbeddingClient(nil)

	// Two entries about different subjects — should NOT supersede.
	_, _ = store.ExecContext(ctx,
		`INSERT INTO semantic_memory (id, category, key, value)
		 VALUES (?, 'knowledge', 'deploy_docker', 'the deployment system uses Docker containers for isolation')`,
		db.NewID())
	_, _ = store.ExecContext(ctx,
		`INSERT INTO semantic_memory (id, category, key, value)
		 VALUES (?, 'knowledge', 'test_docker', 'the testing framework uses Docker containers for isolation')`,
		db.NewID())

	pipe := NewConsolidationPipeline()
	pipe.MinInterval = 0
	pipe.EmbedClient = ec
	report := pipe.Run(ctx, store)

	// Both should remain active (different subjects: deployment vs testing).
	var activeCount int
	_ = store.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM semantic_memory WHERE memory_state = 'active'`).Scan(&activeCount)
	if activeCount < 2 {
		t.Errorf("different-subject entries should both remain active, got %d active", activeCount)
	}
	if report.Superseded > 0 {
		t.Logf("⚠ %d entries superseded — n-gram similarity may not distinguish subjects well", report.Superseded)
	}
}

func TestContradictionDetection_IgnoresIdentical(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	ec := llm.NewEmbeddingClient(nil)

	// Two identical entries should not trigger contradiction.
	for i := 0; i < 2; i++ {
		_, _ = store.ExecContext(ctx,
			`INSERT INTO semantic_memory (id, category, key, value)
			 VALUES (?, 'knowledge', ?, 'deployment uses Docker containers')`,
			db.NewID(), "key"+string(rune('A'+i)))
	}

	pipe := NewConsolidationPipeline()
	pipe.MinInterval = 0
	pipe.EmbedClient = ec
	report := pipe.Run(ctx, store)

	if report.Superseded != 0 {
		t.Errorf("identical entries should not be superseded, got %d", report.Superseded)
	}
}

func TestFTSUpdateTrigger_SemanticValueChange(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()

	entryID := db.NewID()
	_, _ = store.ExecContext(ctx,
		`INSERT INTO semantic_memory (id, category, key, value)
		 VALUES (?, 'knowledge', 'tool', 'uses Docker')`, entryID)

	// Check FTS finds the original value.
	var count int
	_ = store.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM memory_fts WHERE memory_fts MATCH '"Docker"'`).Scan(&count)
	// Note: FTS entry may not exist if no INSERT trigger covers semantic_memory directly.
	// The UPDATE trigger we added fires only on UPDATE, not INSERT.
	// This test verifies the UPDATE path works.

	// Update the value.
	_, _ = store.ExecContext(ctx,
		`UPDATE semantic_memory SET value = 'uses Podman' WHERE id = ?`, entryID)

	// After update, FTS should find Podman (via the new UPDATE trigger).
	var countPodman int
	err := store.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM memory_fts WHERE memory_fts MATCH '"Podman"'`).Scan(&countPodman)
	if err != nil {
		t.Fatalf("FTS query error: %v", err)
	}
	if countPodman < 1 {
		t.Error("after UPDATE, FTS should find the new value 'Podman'")
	}
}

// WHY. Episode summaries share labels and run metadata. Grouping on the whole text made "Goal: good
// morning" and "Goal: Please book a table" look alike (Jaccard 0.59 > 0.5) and promoted them as one
// fact. Only what the episodes were about may decide the group.
func TestPromotionText_IgnoresSummaryBoilerplate(t *testing.T) {
	a := "Goal: good morning, Duncan | Outcome: success | Actions: reply | Model: m | ReactTurns: 1"
	b := "Goal: Please book a table | Outcome: success | Actions: reply | Model: m | ReactTurns: 1"
	if raw := jaccardSimilarity(a, b); raw <= PromotionGroupThreshold {
		t.Fatalf("precondition: the raw texts must pass the threshold (%.2f)", raw)
	}
	if got := jaccardSimilarity(promotionText(a), promotionText(b)); got > PromotionGroupThreshold {
		t.Fatalf("unrelated goals grouped on boilerplate: %.2f", got)
	}
	same := "Goal: book a table at Mare | Learnings: Mare needs a phone call | Outcome: success | Model: m"
	same2 := "Goal: book a table at Mare tonight | Learnings: Mare needs a phone call | Outcome: partial | Model: n"
	if got := jaccardSimilarity(promotionText(same), promotionText(same2)); got <= PromotionGroupThreshold {
		t.Fatalf("episodes about the same thing must still group: %.2f", got)
	}
}
