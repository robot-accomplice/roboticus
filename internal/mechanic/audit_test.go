package mechanic

import (
	"context"
	"testing"

	"roboticus/internal/testutil"
)

func TestRecordDomainAudit_PersistsAppliedAndFailedSkipsProposed(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()

	report := DomainReport{
		Domain: DomainAutonomic,
		Tier:   TierProposeOnly,
		Applied: []Action{{
			Key:      autonomicCtxSizeKey,
			Summary:  "reduce local_chat_host.ctx_size 16384 -> 12288",
			Reversal: "restore backup",
		}},
		Failed: []Action{{
			Key:     "autonomic:retry",
			Summary: "write config",
			Error:   "permission denied",
		}},
		Proposed: []Action{{
			Key:     "autonomic:pending",
			Summary: "proposed only",
		}},
	}

	recordDomainAudit(ctx, store, report)

	entries, err := store.ListMechanicAudit(ctx, DomainAutonomic, 10)
	if err != nil {
		t.Fatalf("ListMechanicAudit: %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("expected 2 audit rows (applied + failed, excluding proposed), got %d: %+v", len(entries), entries)
	}
	// Newest-first order: failed was inserted second.
	if entries[0].Outcome != "failed" || entries[0].ErrorMsg != "permission denied" {
		t.Fatalf("unexpected failed audit row: %+v", entries[0])
	}
	if entries[1].Outcome != "applied" || entries[1].Reversal != "restore backup" || entries[1].Tier != "propose-only" {
		t.Fatalf("unexpected applied audit row: %+v", entries[1])
	}
}
