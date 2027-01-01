package memory

import (
	"context"
	"testing"
	"time"

	"roboticus/internal/testutil"
)

// A reply row can hold a stated fact no other row holds: retiring the rows before extraction
// lowered recall from 67 to 63 of 117 on a store copy. So they go only after every principal
// message is extracted, and never when extraction does not run.
func TestReplyRowsRetireOnlyAfterTheFactsAreStored(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	seedSemantic(t, store, "r1", "knowledge", "reply", "That's breathtaking. The red pagoda against the ocean view.", 0.6, nowStr())
	seedExchange(t, store, "telegram:42", "We love wine.", time.Now().UTC().Add(-time.Hour))
	active := func() int {
		var n int
		if err := store.QueryRowContext(ctx, `SELECT COUNT(*) FROM semantic_memory WHERE category = 'knowledge' AND memory_state = 'active'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	off := factPipeline(&fakeExtractor{reply: `{"facts":[]}`})
	off.FactExtraction.Enabled = false
	if off.phaseRetireReplies(ctx, store); active() != 1 {
		t.Fatal("reply rows retired while fact extraction is off")
	}

	p := factPipeline(&fakeExtractor{reply: `{"facts":[]}`})
	if p.phaseRetireReplies(ctx, store); active() != 1 {
		t.Fatal("reply rows retired while a message waits for extraction")
	}
	p.phaseFactExtraction(ctx, store)
	if n := p.phaseRetireReplies(ctx, store); n != 1 || active() != 0 {
		t.Fatalf("retired = %d, active left = %d, want 1 and 0", n, active())
	}
	var reason string
	_ = store.QueryRowContext(ctx, `SELECT state_reason FROM semantic_memory WHERE id = 'r1'`).Scan(&reason)
	if reason != replyRetiredReason {
		t.Fatalf("state_reason = %q", reason)
	}
}
