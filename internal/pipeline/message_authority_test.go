package pipeline

import (
	"context"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/testutil"
)

// Idle curation lets only the principal's facts become durable, and it reads who the principal was
// from this record. The record must hold the authority the turn resolved, keyed by the stored
// message, so a peer's or an outside sender's message can never read as the principal's.
func TestRecordMessageAuthorityStoresTheResolvedAuthority(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	p := &Pipeline{store: store}
	for id, level := range map[string]core.AuthorityLevel{"m-op": core.AuthorityOperator, "m-peer": core.AuthorityPeer} {
		p.recordMessageAuthority(ctx, &pipelineContext{msgID: id, secClaim: core.SecurityClaim{Authority: level}})
	}
	for id, want := range map[string]string{"m-op": db.MessageAuthorityOperator, "m-peer": core.AuthorityPeer.String()} {
		var got string
		if err := store.QueryRowContext(ctx, `SELECT authority FROM message_authority WHERE message_id = ?`, id).Scan(&got); err != nil {
			t.Fatalf("%s: %v", id, err)
		}
		if got != want {
			t.Fatalf("%s authority = %q, want %q", id, got, want)
		}
	}
	if db.MessageAuthorityOperator != core.AuthorityOperator.String() {
		t.Fatalf("db.MessageAuthorityOperator %q is not the operator authority %q", db.MessageAuthorityOperator, core.AuthorityOperator.String())
	}
}
