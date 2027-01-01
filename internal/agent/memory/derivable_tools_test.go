package memory

import (
	"context"
	"testing"

	"roboticus/internal/db"
	"roboticus/internal/session"
	"roboticus/internal/testutil"
)

// TestInventoryProjectsIsDerivable pins the memory-grounding RCA: the
// inventory_projects tool produces an ephemeral filesystem scan
// ({root, project_count, projects}). Persisting it as episodic memory pollutes
// fact recall — its "project" tokens match queries like "project codename" and
// the agent grounds on the scan instead of the real fact (a confabulation). Like
// list_directory/read_file, its output must be treated as derivable and skipped.
func TestInventoryProjectsIsDerivable(t *testing.T) {
	if !derivableTools["inventory_projects"] {
		t.Fatal("inventory_projects must be derivable (ephemeral scan), or its output pollutes fact recall")
	}
}

// TestRecallMemoryIsDerivable pins that recall results are not persisted as
// memories. A stored "recall_memory: Found N memories matching ..." tool_event
// was observed in recall output, matching later fact queries — recursive recall
// noise. recall_memory output is ephemeral and must be skipped.
func TestRecallMemoryIsDerivable(t *testing.T) {
	if !derivableTools["recall_memory"] {
		t.Fatal("recall_memory must be derivable, or recall results recurse into memory as noise")
	}
}

// TestDerivableToolOutputNotPersistedToEpisodicMemory is the behavioral
// regression guard for the memory-grounding confabulation: an ephemeral scan
// (inventory_projects) must never reach episodic memory, where it pollutes fact
// recall. The map-membership tests above would still pass if the ingestion path
// stopped consulting derivableTools; this drives the real IngestTurn path. The
// non-derivable contrast tool, with comparable substantive output, MUST be
// persisted — proving ingestion actually ran and that the skip is keyed on the
// tool name, not a no-op or content coincidence.
func TestDerivableToolOutputNotPersistedToEpisodicMemory(t *testing.T) {
	store := testutil.TempStore(t)
	mgr := NewManager(DefaultConfig(), store)
	ctx := context.Background()

	sess := session.New("s1", "a1", "bot")
	sess.AddUserMessage("inventory my workspace and pull the threat list")
	sess.AddAssistantMessage("Here are the results.", nil)
	// Derivable ephemeral scan — must NOT be persisted (it pollutes fact recall).
	sess.AddToolResult("c1", "inventory_projects",
		"Workspace scan: 3 projects under /ws including alpha, beta, gamma", false)
	// Non-derivable tool with comparable substantive output — MUST be persisted.
	sess.AddToolResult("c2", "threat_report",
		"Threat report: 2 active alerts in the perimeter zone, both unacknowledged", false)

	mgr.IngestTurn(ctx, sess)

	if n := episodicCountLike(ctx, t, store, "%Workspace scan%"); n != 0 {
		t.Fatalf("inventory_projects (derivable) output was persisted to episodic memory (%d rows) — it will pollute fact recall", n)
	}
	if n := episodicCountLike(ctx, t, store, "%Threat report%"); n == 0 {
		t.Fatal("non-derivable tool output was not persisted — ingestion no-op'd, so the inventory assertion would prove nothing")
	}
}

func episodicCountLike(ctx context.Context, t *testing.T, store *db.Store, pattern string) int {
	t.Helper()
	var n int
	if err := store.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM episodic_memory WHERE content LIKE ?`, pattern).Scan(&n); err != nil {
		t.Fatalf("query episodic_memory: %v", err)
	}
	return n
}
