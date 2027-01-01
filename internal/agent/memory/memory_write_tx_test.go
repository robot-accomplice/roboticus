package memory

import (
	"context"
	"testing"

	"roboticus/internal/db"
	"roboticus/internal/testutil"
)

// KOP-435. Each memory write and the rows that make it findable (memory_index,
// knowledge_facts, the supersession flip) go in one transaction. Before, each
// statement ran alone, so a failure part way left an entry retrieval cannot find,
// or two active revisions of one policy key.

func refuse(t *testing.T, store *db.Store, name, event, table string) {
	t.Helper()
	if _, err := store.ExecContext(context.Background(),
		`CREATE TRIGGER `+name+` BEFORE `+event+` ON `+table+
			` BEGIN SELECT RAISE(ABORT, 'refused by test'); END`); err != nil {
		t.Fatalf("create trigger %s: %v", name, err)
	}
}

func countRows(t *testing.T, store *db.Store, query string, args ...any) int {
	t.Helper()
	var n int
	if err := store.QueryRowContext(context.Background(), query, args...).Scan(&n); err != nil {
		t.Fatalf("count: %v", err)
	}
	return n
}

func TestStoreEpisodicMemory_IndexFailureLeavesNoEntry(t *testing.T) {
	store := testutil.TempStore(t)
	mgr := NewManager(DefaultConfig(), store)
	refuse(t, store, "fail_index", "INSERT", "memory_index")

	mgr.storeEpisodicMemoryMarked(context.Background(), "tool_event", "ran a tool", 7, "")

	if n := countRows(t, store, `SELECT COUNT(*) FROM episodic_memory`); n != 0 {
		t.Fatalf("episodic_memory rows = %d after the index insert failed, want 0: an unindexed entry is invisible to retrieval", n)
	}
}

func TestStoreEpisodicMemory_WritesEntryAndIndex(t *testing.T) {
	store := testutil.TempStore(t)
	mgr := NewManager(DefaultConfig(), store)

	mgr.storeEpisodicMemoryMarked(context.Background(), "tool_event", "ran a tool", 7, "")

	if n := countRows(t, store, `SELECT COUNT(*) FROM episodic_memory`); n != 1 {
		t.Fatalf("episodic_memory rows = %d, want 1", n)
	}
	if n := countRows(t, store, `SELECT COUNT(*) FROM memory_index WHERE source_table = 'episodic_memory'`); n != 1 {
		t.Fatalf("memory_index rows = %d, want 1", n)
	}
}

func TestStoreSemanticMemory_FactFailureLeavesNoEntry(t *testing.T) {
	store := testutil.TempStore(t)
	mgr := NewManager(DefaultConfig(), store)
	refuse(t, store, "fail_fact", "INSERT", "knowledge_facts")

	mgr.storeSemanticMemory(context.Background(), "architecture", "billing-service",
		"Billing Service depends on Ledger Service for invoice settlement.", ProvenanceAsserted)

	if n := countRows(t, store, `SELECT COUNT(*) FROM semantic_memory WHERE key = 'billing-service'`); n != 0 {
		t.Fatalf("semantic_memory rows = %d after the fact insert failed, want 0", n)
	}
	if n := countRows(t, store, `SELECT COUNT(*) FROM memory_index`); n != 0 {
		t.Fatalf("memory_index rows = %d after the fact insert failed, want 0", n)
	}
}

func TestIngestPolicyDocument_StaleFlipFailureLeavesOneActiveRevision(t *testing.T) {
	store := testutil.TempStore(t)
	mgr := NewManager(DefaultConfig(), store)
	ctx := context.Background()
	in := PolicyIngestionInput{
		Category:    "policy",
		Key:         "refund_window",
		Content:     "30 days for unused items",
		SourceLabel: "policy/refund-v1",
	}
	if _, err := mgr.IngestPolicyDocument(ctx, in); err != nil {
		t.Fatalf("first ingest: %v", err)
	}
	refuse(t, store, "fail_flip", "UPDATE", "semantic_memory")

	in.Content = "14 days for unused items"
	in.ReplacePriorVersion = true
	if _, err := mgr.IngestPolicyDocument(ctx, in); err == nil {
		t.Fatal("replacement succeeded although the prior row could not be marked stale")
	}

	if n := countRows(t, store,
		`SELECT COUNT(*) FROM semantic_memory WHERE category = 'policy' AND memory_state = 'active'`); n != 1 {
		t.Fatalf("active policy revisions = %d, want 1: two active revisions give retrieval two answers", n)
	}
}
