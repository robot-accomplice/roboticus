package approvaldb

import (
	"context"
	"testing"
	"time"

	"roboticus/internal/approvalstate"
	"roboticus/internal/db"
	"roboticus/internal/testutil"
)

// The pending projection feeds the operator queue. A field the adapter drops is a field the
// operator cannot see when deciding, so every stored field must reach the projection.
func TestListPendingApprovalsCarriesEveryField(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	row := db.ApprovalRow{ID: "apr-1", ToolName: "pm.close_risk", ToolInput: `{}`, SessionID: "s",
		TimeoutAt: time.Date(2099, 1, 1, 0, 0, 0, 0, time.UTC), RequesterSenderID: "u1", RequesterPlatform: "email"}
	if err := db.NewApprovalsRepository(store).Create(ctx, row); err != nil {
		t.Fatal(err)
	}
	pending, err := New(store).ListPendingApprovals(ctx)
	if err != nil {
		t.Fatal(err)
	}
	want := approvalstate.PendingApproval{ID: row.ID, ToolName: row.ToolName, ToolInput: row.ToolInput,
		SessionID: row.SessionID, RequesterSenderID: row.RequesterSenderID,
		RequesterPlatform: row.RequesterPlatform, TimeoutAt: row.TimeoutAt}
	if len(pending) != 1 || pending[0] != want {
		t.Errorf("pending = %+v, want [%+v]", pending, want)
	}
}
