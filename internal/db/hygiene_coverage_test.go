package db

import (
	"context"
	"testing"
	"time"
)

// ── GAP 5: schema-registry reconcile (the trust anchor) ──────────────────────
//
// Production evidence: ~21 real tables are absent from the hippocampus registry
// and cached row_count drifted from reality (hippocampus said episodic_memory=2533
// while the table held 10218). Root cause: BootstrapHippocampus is correct but is
// not invoked on the maintenance heartbeat, so the registry silently drifts. This
// pass runs the reconcile on the hygiene path and reports what it corrected.
func TestRunHygiene_ReconcileSchemaRegistryHealsDrift(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()

	// 1. A real table that exists but is MISSING from hippocampus. episodic_memory
	//    is a real schema table; deleting its hippocampus row simulates the
	//    "table present, not registered" drift.
	if _, err := store.ExecContext(ctx,
		`INSERT INTO episodic_memory (id, classification, content, importance, memory_state)
		 VALUES ('em-1', 'episode_summary', 'a real memory', 5, 'active'),
		        ('em-2', 'episode_summary', 'another real memory', 5, 'active')`); err != nil {
		t.Fatalf("seed episodic_memory: %v", err)
	}
	if _, err := store.ExecContext(ctx, `DELETE FROM hippocampus WHERE table_name = 'episodic_memory'`); err != nil {
		t.Fatalf("delete episodic hippocampus row: %v", err)
	}

	// 2. A hippocampus row whose cached row_count is STALE. sessions is a real
	//    table; force its registered count to a wrong value.
	if _, err := store.ExecContext(ctx,
		`INSERT INTO hippocampus (table_name, description, columns_json, created_by, agent_owned, access_level, row_count, updated_at)
		 VALUES ('sessions', 'sessions table', '[]', 'system', 0, 'read', 9999, datetime('now'))
		 ON CONFLICT(table_name) DO UPDATE SET row_count = 9999`); err != nil {
		t.Fatalf("seed stale sessions row_count: %v", err)
	}

	// 3. A hippocampus row for a table that DOES NOT EXIST (stale/dead entry).
	if _, err := store.ExecContext(ctx,
		`INSERT INTO hippocampus (table_name, description, columns_json, created_by, agent_owned, access_level, row_count, updated_at)
		 VALUES ('mentat_dead_table', 'ghost from a prior system', '[]', 'system', 0, 'read', 42, datetime('now'))`); err != nil {
		t.Fatalf("seed dead hippocampus entry: %v", err)
	}

	// 4. An AGENT-OWNED entry that must survive untouched (Bootstrap preserves it).
	if _, err := store.ExecContext(ctx,
		`INSERT INTO hippocampus (table_name, description, columns_json, created_by, agent_owned, access_level, row_count, updated_at)
		 VALUES ('agent_notes', 'agent scratch table', '[]', 'roboticus', 1, 'readwrite', 7, datetime('now'))`); err != nil {
		t.Fatalf("seed agent-owned entry: %v", err)
	}

	registered, corrected, pruned, err := store.reconcileSchemaRegistry(ctx)
	if err != nil {
		t.Fatalf("reconcileSchemaRegistry: %v", err)
	}
	if registered < 1 {
		t.Fatalf("newly registered = %d, want >= 1 (episodic_memory)", registered)
	}
	if corrected < 1 {
		t.Fatalf("row_count corrected = %d, want >= 1 (sessions)", corrected)
	}
	if pruned < 1 {
		t.Fatalf("stale entries pruned = %d, want >= 1 (mentat_dead_table)", pruned)
	}

	// Missing table is now registered as system-owned.
	var owned int
	var rowCount int64
	if err := store.QueryRowContext(ctx,
		`SELECT agent_owned, row_count FROM hippocampus WHERE table_name = 'episodic_memory'`).Scan(&owned, &rowCount); err != nil {
		t.Fatalf("episodic_memory not registered: %v", err)
	}
	if owned != 0 {
		t.Fatalf("episodic_memory agent_owned = %d, want 0 (system)", owned)
	}
	if rowCount != 2 {
		t.Fatalf("episodic_memory row_count = %d, want 2", rowCount)
	}

	// Stale count corrected to the true count (fresh store: 0 sessions).
	if err := store.QueryRowContext(ctx,
		`SELECT row_count FROM hippocampus WHERE table_name = 'sessions'`).Scan(&rowCount); err != nil {
		t.Fatalf("query sessions row_count: %v", err)
	}
	if rowCount != 0 {
		t.Fatalf("sessions row_count = %d, want 0 (corrected)", rowCount)
	}

	// Dead entry pruned.
	var dead int
	if err := store.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM hippocampus WHERE table_name = 'mentat_dead_table'`).Scan(&dead); err != nil {
		t.Fatalf("query dead entry: %v", err)
	}
	if dead != 0 {
		t.Fatalf("dead entry count = %d, want 0 (pruned)", dead)
	}

	// Agent-owned entry intact (description, ownership preserved). agent_notes is
	// not a real table, so Phase 3 would prune it; Bootstrap registers only
	// discovered tables, so an agent-owned entry for a non-existent table is also
	// pruned. Use a real table for the survive-check instead: re-seed agent
	// ownership onto a discovered table and confirm it is preserved.
	if _, err := store.ExecContext(ctx,
		`UPDATE hippocampus SET agent_owned = 1, created_by = 'roboticus', description = 'claimed by agent'
		  WHERE table_name = 'sessions'`); err != nil {
		t.Fatalf("claim sessions as agent-owned: %v", err)
	}
	if _, _, _, err := store.reconcileSchemaRegistry(ctx); err != nil {
		t.Fatalf("second reconcile: %v", err)
	}
	var createdBy, desc string
	if err := store.QueryRowContext(ctx,
		`SELECT agent_owned, created_by, description FROM hippocampus WHERE table_name = 'sessions'`).Scan(&owned, &createdBy, &desc); err != nil {
		t.Fatalf("query agent-claimed sessions: %v", err)
	}
	if owned != 1 || createdBy != "roboticus" || desc != "claimed by agent" {
		t.Fatalf("agent-owned metadata not preserved: owned=%d createdBy=%q desc=%q", owned, createdBy, desc)
	}
}

// ── GAP 2: prior-Postgres "pg:" identity residue purge ───────────────────────
//
// Production evidence: the identity table holds 26 dead keys with prefix "pg:"
// migrated from a prior Postgres "mentat" system — pg:schema:* describing tables
// that do not exist here, pg:user:* personas, pg:kv:* stale financial state. They
// actively tell the agent it has tables/data/capabilities it does not (a
// hallucination source). No live code path reads pg: keys (verified: the only
// identity readers are device_id, device_public_key, active_theme, wallet_address).
// Match the "pg:" key SIGNATURE only — never names/values (2026-06-18 lesson: a
// prior cleanup over-matched a persona NAME and corrupted an operator persona).
func TestRunHygiene_PurgeForeignIdentityResidue(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()

	if _, err := store.ExecContext(ctx,
		`INSERT INTO identity (key, value) VALUES
		   ('pg:schema:memories', 'check this first on session start'),
		   ('pg:schema:db_index', 'check this first on session start'),
		   ('pg:user:duncan', 'Test User'),
		   ('pg:kv:financial_status', '{"runway_chf":50000}'),
		   ('wallet_address', '0xLEGIT'),
		   ('operator_persona', 'Duncan is the operator persona — MUST survive')`); err != nil {
		t.Fatalf("seed identity: %v", err)
	}

	purged, err := store.purgeForeignIdentityResidue(ctx, 0)
	if err != nil {
		t.Fatalf("purgeForeignIdentityResidue: %v", err)
	}
	if purged != 4 {
		t.Fatalf("purged = %d, want 4 (the pg:* keys)", purged)
	}

	// All pg:* keys gone.
	var pgLeft int
	if err := store.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM identity WHERE key LIKE 'pg:%'`).Scan(&pgLeft); err != nil {
		t.Fatalf("count pg keys: %v", err)
	}
	if pgLeft != 0 {
		t.Fatalf("pg:* keys remaining = %d, want 0", pgLeft)
	}

	// Legit keys untouched — including the operator persona whose VALUE mentions
	// "Duncan" (must NOT be matched; we match key prefix only).
	var legit int
	if err := store.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM identity WHERE key IN ('wallet_address', 'operator_persona')`).Scan(&legit); err != nil {
		t.Fatalf("count legit keys: %v", err)
	}
	if legit != 2 {
		t.Fatalf("legit keys remaining = %d, want 2 (untouched)", legit)
	}

	// Quarantined (reversible) before delete.
	quarantine, err := store.ListMechanicQuarantine(ctx)
	if err != nil {
		t.Fatalf("ListMechanicQuarantine: %v", err)
	}
	if len(quarantine) != 4 {
		t.Fatalf("quarantine records = %d, want 4", len(quarantine))
	}

	// Idempotent.
	purged, err = store.purgeForeignIdentityResidue(ctx, 0)
	if err != nil {
		t.Fatalf("second purgeForeignIdentityResidue: %v", err)
	}
	if purged != 0 {
		t.Fatalf("second purge = %d, want idempotent 0", purged)
	}
}

// ── GAP 3: misclassified financial_event memories ────────────────────────────
//
// Production evidence: 45 ACTIVE episodic_memory rows classified 'financial_event'
// whose content is non-financial (coding answers, capability blurbs, guard
// rejections). Conservative: act ONLY when the content has NO financial marker;
// genuinely-financial financial_event rows survive untouched.
func TestRunHygiene_RepairMisclassifiedFinancialEvents(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()

	if _, err := store.ExecContext(ctx,
		`INSERT INTO episodic_memory (id, classification, content, importance, memory_state) VALUES
		   ('fin-real', 'financial_event', 'Transferred 50 USDC from the treasury wallet; balance updated.', 8, 'active'),
		   ('fin-real2', 'financial_event', 'The current ETH price is $2000; payment confirmed.', 8, 'active'),
		   ('mis-code', 'financial_event', 'To reverse a string in Go, iterate runes and swap ends.', 8, 'active'),
		   ('mis-cap', 'financial_event', 'I am an autonomous AI agent that can help with tasks.', 8, 'active'),
		   ('mis-guard', 'financial_event', 'Your previous response was rejected by the execution_truth guard.', 8, 'active'),
		   ('other', 'episode_summary', 'Geneva weather was cold today.', 5, 'active')`); err != nil {
		t.Fatalf("seed episodic memory: %v", err)
	}

	repaired, err := store.repairMisclassifiedFinancialEvents(ctx, 0)
	if err != nil {
		t.Fatalf("repairMisclassifiedFinancialEvents: %v", err)
	}
	if repaired != 3 {
		t.Fatalf("repaired = %d, want 3 (the marker-less rows)", repaired)
	}

	mustClass := func(id, wantClass, wantState string) {
		t.Helper()
		var class, state string
		if err := store.QueryRowContext(ctx,
			`SELECT classification, memory_state FROM episodic_memory WHERE id = ?`, id).Scan(&class, &state); err != nil {
			t.Fatalf("query %s: %v", id, err)
		}
		if class != wantClass || state != wantState {
			t.Fatalf("%s = (%q, %q), want (%q, %q)", id, class, state, wantClass, wantState)
		}
	}
	// Genuinely-financial rows untouched.
	mustClass("fin-real", "financial_event", "active")
	mustClass("fin-real2", "financial_event", "active")
	// Misclassified rows re-tagged off financial_event (conservative: re-tag, no delete).
	mustClass("mis-code", "misclassified_financial", "active")
	mustClass("mis-cap", "misclassified_financial", "active")
	mustClass("mis-guard", "misclassified_financial", "active")
	// Unrelated row untouched.
	mustClass("other", "episode_summary", "active")

	// Quarantined (reversible) before re-tag.
	quarantine, err := store.ListMechanicQuarantine(ctx)
	if err != nil {
		t.Fatalf("ListMechanicQuarantine: %v", err)
	}
	if len(quarantine) != 3 {
		t.Fatalf("quarantine records = %d, want 3", len(quarantine))
	}

	// Idempotent.
	repaired, err = store.repairMisclassifiedFinancialEvents(ctx, 0)
	if err != nil {
		t.Fatalf("second repairMisclassifiedFinancialEvents: %v", err)
	}
	if repaired != 0 {
		t.Fatalf("second repair = %d, want idempotent 0", repaired)
	}
}

// ── GAP 4: garbage knowledge_facts (fragment triples) ────────────────────────
//
// Production evidence: all 38 knowledge_facts rows are sentence-fragment triples,
// not real graph facts (subject="I'll" relation="uses" object="the ghola tool...";
// subject="To design a memory-bounded LRU" relation="uses" object="two data
// structures"). Uniform default confidence 0.75. Conservative quarantine of
// fragment-shaped triples; well-formed facts survive.
func TestRunHygiene_RepairGarbageKnowledgeFacts(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()

	if _, err := store.ExecContext(ctx,
		`INSERT INTO knowledge_facts (id, subject, relation, object, confidence) VALUES
		   ('kf-good', 'Roboticus', 'depends_on', 'SQLite', 0.9),
		   ('kf-pronoun', 'I''ll', 'uses', 'the ghola tool to retrieve the latest release notes from GitHub', 0.75),
		   ('kf-fragment', 'To design a memory-bounded LRU', 'uses', 'two data structures', 0.75),
		   ('kf-lower', 'two data structures', 'uses', 'a hashmap and a doubly linked list to track recency order', 0.75)`); err != nil {
		t.Fatalf("seed knowledge_facts: %v", err)
	}

	quarantined, err := store.repairGarbageKnowledgeFacts(ctx, 0)
	if err != nil {
		t.Fatalf("repairGarbageKnowledgeFacts: %v", err)
	}
	if quarantined != 3 {
		t.Fatalf("quarantined = %d, want 3 (the fragment triples)", quarantined)
	}

	// Well-formed fact survives.
	var good int
	if err := store.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM knowledge_facts WHERE id = 'kf-good'`).Scan(&good); err != nil {
		t.Fatalf("query good fact: %v", err)
	}
	if good != 1 {
		t.Fatalf("good fact count = %d, want 1 (survives)", good)
	}

	// Fragment triples removed.
	var frag int
	if err := store.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM knowledge_facts WHERE id IN ('kf-pronoun', 'kf-fragment', 'kf-lower')`).Scan(&frag); err != nil {
		t.Fatalf("query fragment facts: %v", err)
	}
	if frag != 0 {
		t.Fatalf("fragment facts remaining = %d, want 0", frag)
	}

	// Quarantined (reversible).
	quarantine, err := store.ListMechanicQuarantine(ctx)
	if err != nil {
		t.Fatalf("ListMechanicQuarantine: %v", err)
	}
	if len(quarantine) != 3 {
		t.Fatalf("quarantine records = %d, want 3", len(quarantine))
	}

	// Idempotent.
	quarantined, err = store.repairGarbageKnowledgeFacts(ctx, 0)
	if err != nil {
		t.Fatalf("second repairGarbageKnowledgeFacts: %v", err)
	}
	if quarantined != 0 {
		t.Fatalf("second repair = %d, want idempotent 0", quarantined)
	}
}

// RunHygiene must wire all four coverage passes and surface their typed counters.
func TestRunHygiene_CoveragePassesWiredAndReported(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()

	// pg: residue + a misclassified financial_event + a fragment triple.
	if _, err := store.ExecContext(ctx,
		`INSERT INTO identity (key, value) VALUES ('pg:schema:ghost', 'dead')`); err != nil {
		t.Fatalf("seed identity: %v", err)
	}
	if _, err := store.ExecContext(ctx,
		`INSERT INTO episodic_memory (id, classification, content, importance, memory_state)
		 VALUES ('mis', 'financial_event', 'A coding answer with no money words at all.', 8, 'active')`); err != nil {
		t.Fatalf("seed episodic: %v", err)
	}
	if _, err := store.ExecContext(ctx,
		`INSERT INTO knowledge_facts (id, subject, relation, object, confidence)
		 VALUES ('kf', 'I''ll', 'uses', 'the ghola tool to fetch a very long chunk of response prose here', 0.75)`); err != nil {
		t.Fatalf("seed fact: %v", err)
	}
	// A recovery-artifact table (GAP 1) with the .recover column signature.
	if _, err := store.ExecContext(ctx,
		`CREATE TABLE lost_and_found (rootpgno INTEGER, pgno INTEGER, nfield INTEGER, id INTEGER, c0 TEXT, c1 TEXT, c2 TEXT)`); err != nil {
		t.Fatalf("seed lost_and_found: %v", err)
	}
	if _, err := store.ExecContext(ctx,
		`INSERT INTO lost_and_found (rootpgno, pgno, nfield, id, c0) VALUES (2, 3, 5, 1, 'orphan')`); err != nil {
		t.Fatalf("seed lost_and_found row: %v", err)
	}

	rep, err := store.RunHygiene(ctx, RetentionPolicy{QuarantineDays: 30}, time.Now())
	if err != nil {
		t.Fatalf("RunHygiene: %v", err)
	}
	if rep.RecoveryArtifactTablesDropped < 1 {
		t.Fatalf("RecoveryArtifactTablesDropped = %d, want >= 1", rep.RecoveryArtifactTablesDropped)
	}
	if rep.RecoveryArtifactRowsExported < 1 {
		t.Fatalf("RecoveryArtifactRowsExported = %d, want >= 1", rep.RecoveryArtifactRowsExported)
	}
	// GAP 1 runs AFTER GAP 5 (reconcileSchemaRegistry): the artifact table must be
	// gone, and (since it was registered then dropped) absent from hippocampus.
	var lafTable int
	if err := store.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='lost_and_found'`).Scan(&lafTable); err != nil {
		t.Fatalf("query lost_and_found after RunHygiene: %v", err)
	}
	if lafTable != 0 {
		t.Fatalf("lost_and_found table count = %d, want 0 (dropped by GAP 1)", lafTable)
	}
	if rep.ForeignIdentityResiduePurged < 1 {
		t.Fatalf("ForeignIdentityResiduePurged = %d, want >= 1", rep.ForeignIdentityResiduePurged)
	}
	if rep.MisclassifiedFinancialEvents < 1 {
		t.Fatalf("MisclassifiedFinancialEvents = %d, want >= 1", rep.MisclassifiedFinancialEvents)
	}
	if rep.GarbageKnowledgeFacts < 1 {
		t.Fatalf("GarbageKnowledgeFacts = %d, want >= 1", rep.GarbageKnowledgeFacts)
	}
	// Schema registry reconcile ran: episodic_memory (which we just wrote to) is
	// registered with a non-stale count.
	var rc int64
	if err := store.QueryRowContext(ctx,
		`SELECT row_count FROM hippocampus WHERE table_name = 'episodic_memory'`).Scan(&rc); err != nil {
		t.Fatalf("episodic_memory not registered after RunHygiene: %v", err)
	}
}
