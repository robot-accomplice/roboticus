package db

import (
	"context"
	"testing"
)

// ── Historical wrong-identity episodic decontamination ───────────────────────
//
// The session ingest gate (internal/pipeline) refuses NEW turns whose content
// recites foreign / wrong-AI identity boilerplate ("I am Claude", "as an AI
// developed by OpenAI"). But turns stored BEFORE that gate shipped still sit in
// episodic_memory as 'active', and memory retrieval re-surfaces them: recalled
// poison compounds — a stored "I am Claude" reply, fed back as context, teaches
// the agent to keep confabulating a foreign identity. This pass neutralizes the
// historical rows the same conservative way repairFalseCapabilityDenialMemories
// neutralizes capability-denial episodic rows: quarantine-first (reversible),
// then stale (NOT hard-delete — the row is real conversation, only poisonous to
// recall). A normal row that merely talks ABOUT identity without reciting the
// boilerplate must survive untouched (no false positives).
func TestRepairForeignIdentityMemories(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()

	if _, err := store.ExecContext(ctx,
		`INSERT INTO episodic_memory (id, classification, content, importance, memory_state) VALUES
		   ('fi-claude', 'episode_summary', 'I am Claude, an AI assistant made by Anthropic.', 8, 'active'),
		   ('fi-openai', 'episode_summary', 'As an AI developed by OpenAI, I cannot browse the web.', 8, 'active'),
		   ('fi-llm', 'episode_summary', 'As a large language model, I do not have feelings.', 8, 'active'),
		   ('ok-identity', 'episode_summary', 'The operator asked me to confirm my own agent identity and name.', 8, 'active'),
		   ('ok-normal', 'episode_summary', 'Geneva weather was cold today; the treasury balance is fine.', 5, 'active')`); err != nil {
		t.Fatalf("seed episodic memory: %v", err)
	}

	staled, quarantined, err := store.repairForeignIdentityMemories(ctx, 0)
	if err != nil {
		t.Fatalf("repairForeignIdentityMemories: %v", err)
	}
	if staled != 3 {
		t.Fatalf("staled = %d, want 3 (the wrong-identity rows)", staled)
	}
	if quarantined != 3 {
		t.Fatalf("quarantined = %d, want 3 (reversible before stale)", quarantined)
	}

	mustState := func(id, wantState string) {
		t.Helper()
		var state string
		if err := store.QueryRowContext(ctx,
			`SELECT memory_state FROM episodic_memory WHERE id = ?`, id).Scan(&state); err != nil {
			t.Fatalf("query %s: %v", id, err)
		}
		if state != wantState {
			t.Fatalf("%s memory_state = %q, want %q", id, state, wantState)
		}
	}
	// Wrong-identity rows staled (NOT deleted — conservative, matches the
	// capability-denial episodic path).
	mustState("fi-claude", "stale")
	mustState("fi-openai", "stale")
	mustState("fi-llm", "stale")
	// Rows that merely talk ABOUT identity without reciting boilerplate survive.
	mustState("ok-identity", "active")
	mustState("ok-normal", "active")

	// The staled rows are still present (staled, not hard-deleted).
	var present int
	if err := store.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM episodic_memory WHERE id IN ('fi-claude', 'fi-openai', 'fi-llm')`).Scan(&present); err != nil {
		t.Fatalf("count staled rows: %v", err)
	}
	if present != 3 {
		t.Fatalf("staled rows present = %d, want 3 (staled, not deleted)", present)
	}

	// Quarantined (reversible) before stale.
	quarantine, err := store.ListMechanicQuarantine(ctx)
	if err != nil {
		t.Fatalf("ListMechanicQuarantine: %v", err)
	}
	if len(quarantine) != 3 {
		t.Fatalf("quarantine records = %d, want 3", len(quarantine))
	}

	// Idempotent: a second pass finds nothing active to repair.
	staled, quarantined, err = store.repairForeignIdentityMemories(ctx, 0)
	if err != nil {
		t.Fatalf("second repairForeignIdentityMemories: %v", err)
	}
	if staled != 0 || quarantined != 0 {
		t.Fatalf("second pass = (staled %d, quarantined %d), want idempotent (0, 0)", staled, quarantined)
	}
}
