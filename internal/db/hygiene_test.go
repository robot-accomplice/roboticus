package db

import (
	"context"
	"testing"
	"time"
)

func TestRunHygiene_RepairOrphanReactTracesDeletesOnlyOrphans(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()

	if _, err := store.ExecContext(ctx,
		`INSERT INTO pipeline_traces (id, turn_id, session_id, channel, total_ms, stages_json)
		 VALUES ('pt-live', 'turn-live', 'sess-live', 'api', 1, '[]')`); err != nil {
		t.Fatalf("insert pipeline trace: %v", err)
	}
	if _, err := store.ExecContext(ctx, `PRAGMA foreign_keys = OFF`); err != nil {
		t.Fatalf("disable foreign keys: %v", err)
	}
	if _, err := store.ExecContext(ctx,
		`INSERT INTO react_traces (id, pipeline_trace_id, react_json)
		 VALUES ('rt-live', 'pt-live', '{}'), ('rt-orphan', 'pt-missing', '{}')`); err != nil {
		t.Fatalf("insert react traces: %v", err)
	}
	if _, err := store.ExecContext(ctx, `PRAGMA foreign_keys = ON`); err != nil {
		t.Fatalf("enable foreign keys: %v", err)
	}

	deleted, err := store.repairOrphanReactTraces(ctx)
	if err != nil {
		t.Fatalf("repairOrphanReactTraces: %v", err)
	}
	if deleted != 1 {
		t.Fatalf("deleted = %d, want 1", deleted)
	}

	var count int
	if err := store.QueryRowContext(ctx, `SELECT COUNT(*) FROM react_traces WHERE id = 'rt-live'`).Scan(&count); err != nil {
		t.Fatalf("count live trace: %v", err)
	}
	if count != 1 {
		t.Fatalf("live trace count = %d, want 1", count)
	}

	deleted, err = store.repairOrphanReactTraces(ctx)
	if err != nil {
		t.Fatalf("second repairOrphanReactTraces: %v", err)
	}
	if deleted != 0 {
		t.Fatalf("second deleted = %d, want idempotent 0", deleted)
	}
}

func TestRunHygiene_RepairFalseCapabilityDenialMemories(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()

	if _, err := store.ExecContext(ctx,
		`INSERT INTO episodic_memory (id, classification, content, importance, memory_state)
		 VALUES
		   ('ep-bad', 'episode_summary', 'I cannot use the Playwright tool or browse web pages.', 8, 'active'),
		   ('ep-good', 'episode_summary', 'I used the Playwright browser tool successfully.', 8, 'active')`); err != nil {
		t.Fatalf("insert episodic memory: %v", err)
	}
	if _, err := store.ExecContext(ctx,
		`INSERT INTO semantic_memory (id, category, key, value, confidence, memory_state)
		 VALUES
		   ('sem-bad', 'knowledge', 'I do not have capability', 'I do not have the capability to use Playwright or browse web pages.', 0.8, 'active'),
		   ('sem-good', 'knowledge', 'Playwright capability', 'Playwright browser tools are available when registered.', 0.8, 'active')`); err != nil {
		t.Fatalf("insert semantic memory: %v", err)
	}
	if _, err := store.ExecContext(ctx,
		`INSERT INTO knowledge_facts (id, subject, relation, object, confidence)
		 VALUES
		   ('fact-bad', 'I cannot use capability', 'uses', 'Playwright browser tool', 0.75),
		   ('fact-good', 'Playwright MCP', 'uses', 'browser tools', 0.75)`); err != nil {
		t.Fatalf("insert knowledge facts: %v", err)
	}

	staled, _, deletedFacts, err := store.repairFalseCapabilityDenialMemories(ctx, 0)
	if err != nil {
		t.Fatalf("repairFalseCapabilityDenialMemories: %v", err)
	}
	if staled != 2 {
		t.Fatalf("staled = %d, want 2", staled)
	}
	if deletedFacts != 1 {
		t.Fatalf("deletedFacts = %d, want 1", deletedFacts)
	}
	quarantine, err := store.ListMechanicQuarantine(ctx)
	if err != nil {
		t.Fatalf("ListMechanicQuarantine: %v", err)
	}
	if len(quarantine) != 3 {
		t.Fatalf("quarantine records = %d, want 3", len(quarantine))
	}

	var state string
	if err := store.QueryRowContext(ctx, `SELECT memory_state FROM episodic_memory WHERE id = 'ep-good'`).Scan(&state); err != nil {
		t.Fatalf("query good episodic: %v", err)
	}
	if state != "active" {
		t.Fatalf("good episodic state = %q, want active", state)
	}
	if err := store.QueryRowContext(ctx, `SELECT memory_state FROM semantic_memory WHERE id = 'sem-good'`).Scan(&state); err != nil {
		t.Fatalf("query good semantic: %v", err)
	}
	if state != "active" {
		t.Fatalf("good semantic state = %q, want active", state)
	}

	staled, _, deletedFacts, err = store.repairFalseCapabilityDenialMemories(ctx, 0)
	if err != nil {
		t.Fatalf("second repairFalseCapabilityDenialMemories: %v", err)
	}
	if staled != 0 || deletedFacts != 0 {
		t.Fatalf("second repair = (%d, %d), want idempotent zeroes", staled, deletedFacts)
	}
}

func TestRunHygiene_RepairVolatileToolEventMemories(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()

	// Volatile/noise tool-event rows (the cron-confabulation class) + substantive
	// observations that must survive. The seed's mutation phrase is in the KEY, the
	// value is a derived claim — exercises the key+value matching.
	if _, err := store.ExecContext(ctx,
		`INSERT INTO semantic_memory (id, category, key, value, confidence, memory_state)
		 VALUES
		   ('sem-mut', 'tool_event', 'cron: Created cron job "run-health-check-and"', 'Multiple cron jobs were created to perform hourly health checks.', 0.27, 'active'),
		   ('sem-err', 'tool_event', 'list-skills', 'list-skills: [Tool list-available-skills rejected]: disabled', 0.3, 'active'),
		   ('sem-keep', 'tool_event', 'http_fetch', 'http_fetch: The current ETH price is $2000 per CoinGecko.', 0.5, 'active'),
		   ('sem-knowledge', 'knowledge', 'created cron job note', 'created cron job is a phrase that must NOT be touched outside tool_event', 0.9, 'active')`); err != nil {
		t.Fatalf("insert semantic memory: %v", err)
	}
	if _, err := store.ExecContext(ctx,
		`INSERT INTO episodic_memory (id, classification, content, importance, memory_state)
		 VALUES
		   ('ep-mut', 'tool_event', 'cron: Deleted cron job daily_security_briefing', 7, 'active'),
		   ('ep-http', 'tool_event', 'http_fetch: HTTP/1.1 200 OK Server: cloudflare', 7, 'active'),
		   ('ep-promoted', 'tool_event', 'cron: Created cron job "run-health-check-and"', 7, 'promoted'),
		   ('ep-keep', 'tool_event', 'get_weather: Geneva is 12C and raining this afternoon.', 7, 'active')`); err != nil {
		t.Fatalf("insert episodic memory: %v", err)
	}

	staled, quarantined, err := store.repairVolatileToolEventMemories(ctx, 0)
	if err != nil {
		t.Fatalf("repairVolatileToolEventMemories: %v", err)
	}
	// 2 semantic (sem-mut, sem-err) + 3 episodic (ep-mut, ep-http, ep-promoted) = 5.
	// ep-promoted exercises the regression: a PROMOTED (durable, consolidated)
	// volatile tool-event was missed by the active-only quarantine and surfaced via
	// the derived memory_index/FTS (the adversarial soak's phantom-job failure).
	if staled != 5 {
		t.Fatalf("staled = %d, want 5", staled)
	}
	if quarantined != 5 {
		t.Fatalf("quarantined = %d, want 5", quarantined)
	}

	mustState := func(table, id, want string) {
		t.Helper()
		var got string
		if err := store.QueryRowContext(ctx, `SELECT memory_state FROM `+table+` WHERE id = ?`, id).Scan(&got); err != nil {
			t.Fatalf("query %s/%s: %v", table, id, err)
		}
		if got != want {
			t.Fatalf("%s/%s memory_state = %q, want %q", table, id, got, want)
		}
	}
	mustState("semantic_memory", "sem-mut", "stale")
	mustState("semantic_memory", "sem-err", "stale")
	mustState("semantic_memory", "sem-keep", "active")      // substantive observation survives
	mustState("semantic_memory", "sem-knowledge", "active") // non-tool_event category untouched
	mustState("episodic_memory", "ep-mut", "stale")
	mustState("episodic_memory", "ep-http", "stale")
	mustState("episodic_memory", "ep-keep", "active")

	// Idempotent: a second pass finds nothing active.
	staled, quarantined, err = store.repairVolatileToolEventMemories(ctx, 0)
	if err != nil {
		t.Fatalf("second repairVolatileToolEventMemories: %v", err)
	}
	if staled != 0 || quarantined != 0 {
		t.Fatalf("second repair = (%d, %d), want idempotent zeroes", staled, quarantined)
	}
}

func TestRunHygiene_RepairInactiveMemoryDerivedRows(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()

	if _, err := store.ExecContext(ctx,
		`INSERT INTO semantic_memory (id, category, key, value, confidence, memory_state)
		 VALUES
		   ('sem-stale', 'capability', 'playwright-denial', 'I cannot use Playwright.', 0.9, 'stale'),
		   ('sem-active', 'capability', 'playwright-available', 'Playwright browser tools are available.', 0.9, 'active')`); err != nil {
		t.Fatalf("insert semantic memory: %v", err)
	}
	if _, err := store.ExecContext(ctx,
		`INSERT INTO episodic_memory (id, classification, content, importance, memory_state)
		 VALUES
		   ('ep-stale', 'conversation', 'I cannot browse web pages.', 8, 'stale'),
		   ('ep-promoted', 'conversation', 'Used browser_navigate successfully.', 8, 'promoted')`); err != nil {
		t.Fatalf("insert episodic memory: %v", err)
	}
	if _, err := store.ExecContext(ctx,
		`INSERT INTO memory_index (id, source_table, source_id, summary, category, confidence)
		 VALUES
		   ('idx-sem-stale', 'semantic_memory', 'sem-stale', 'I cannot use Playwright.', 'capability', 0.9),
		   ('idx-sem-active', 'semantic_memory', 'sem-active', 'Playwright browser tools are available.', 'capability', 0.9),
		   ('idx-ep-stale', 'episodic_memory', 'ep-stale', 'I cannot browse web pages.', 'conversation', 0.9),
		   ('idx-ep-promoted', 'episodic_memory', 'ep-promoted', 'Used browser_navigate successfully.', 'conversation', 0.9),
		   ('idx-sem-missing', 'semantic_memory', 'sem-missing', 'Missing semantic row should not remain.', 'capability', 0.9),
		   ('idx-ep-missing', 'episodic_memory', 'ep-missing', 'Missing episodic row should not remain.', 'conversation', 0.9)`); err != nil {
		t.Fatalf("insert memory index: %v", err)
	}
	if _, err := store.ExecContext(ctx,
		`INSERT INTO memory_fts (content, source_table, source_id, category)
		 VALUES
		   ('Missing semantic row should not remain.', 'semantic_memory', 'sem-missing', 'capability'),
		   ('Missing episodic row should not remain.', 'episodic_memory', 'ep-missing', 'conversation')`); err != nil {
		t.Fatalf("insert manual fts rows: %v", err)
	}
	if _, err := store.ExecContext(ctx,
		`INSERT INTO embeddings (id, source_table, source_id, content_preview, dimensions)
		 VALUES
		   ('emb-sem-stale', 'semantic_memory', 'sem-stale', 'I cannot use Playwright.', 0),
		   ('emb-sem-active', 'semantic_memory', 'sem-active', 'Playwright browser tools are available.', 0),
		   ('emb-ep-stale', 'episodic_memory', 'ep-stale', 'I cannot browse web pages.', 0),
		   ('emb-ep-promoted', 'episodic_memory', 'ep-promoted', 'Used browser_navigate successfully.', 0),
		   ('emb-sem-missing', 'semantic_memory', 'sem-missing', 'Missing semantic row.', 0),
		   ('emb-ep-missing', 'episodic_memory', 'ep-missing', 'Missing episodic row.', 0)`); err != nil {
		t.Fatalf("insert embeddings: %v", err)
	}

	indexRows, ftsRows, embeddingRows, err := store.repairInactiveMemoryDerivedRows(ctx)
	if err != nil {
		t.Fatalf("repairInactiveMemoryDerivedRows: %v", err)
	}
	if indexRows != 4 {
		t.Fatalf("indexRows = %d, want 4", indexRows)
	}
	if ftsRows != 4 {
		t.Fatalf("ftsRows = %d, want 4", ftsRows)
	}
	// The embeddings vector index is the third derived structure: stale/missing
	// source embeddings must be reaped or they resurface content via vector recall.
	if embeddingRows != 4 {
		t.Fatalf("embeddingRows = %d, want 4", embeddingRows)
	}

	var count int
	if err := store.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM memory_index
		  WHERE source_id IN ('sem-active', 'ep-promoted')`).Scan(&count); err != nil {
		t.Fatalf("count surviving index rows: %v", err)
	}
	if count != 2 {
		t.Fatalf("surviving active/promoted index rows = %d, want 2", count)
	}
	if err := store.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM memory_fts
		  WHERE source_id IN ('sem-active', 'ep-promoted')`).Scan(&count); err != nil {
		t.Fatalf("count surviving fts rows: %v", err)
	}
	if count != 2 {
		t.Fatalf("surviving active/promoted fts rows = %d, want 2", count)
	}
	if err := store.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM embeddings
		  WHERE source_id IN ('sem-active', 'ep-promoted')`).Scan(&count); err != nil {
		t.Fatalf("count surviving embedding rows: %v", err)
	}
	if count != 2 {
		t.Fatalf("surviving active/promoted embedding rows = %d, want 2", count)
	}

	indexRows, ftsRows, embeddingRows, err = store.repairInactiveMemoryDerivedRows(ctx)
	if err != nil {
		t.Fatalf("second repairInactiveMemoryDerivedRows: %v", err)
	}
	if indexRows != 0 || ftsRows != 0 || embeddingRows != 0 {
		t.Fatalf("second repair = (%d, %d, %d), want idempotent zeroes", indexRows, ftsRows, embeddingRows)
	}
}

func TestRunHygiene_Aggregates(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	// A healthy fresh store: RunHygiene must succeed and report zeroes.
	rep, err := store.RunHygiene(ctx, 0, time.Now())
	if err != nil {
		t.Fatalf("RunHygiene: %v", err)
	}
	if rep.OrphanReactTraces != 0 || rep.StaledMemories != 0 || rep.DeletedFacts != 0 ||
		rep.InactiveIndexRows != 0 || rep.InactiveFTSRows != 0 || rep.PurgedQuarantine != 0 {
		t.Fatalf("clean store should report zero hygiene work, got %+v", rep)
	}
}
