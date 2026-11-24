package approvalstate

import (
	"context"
	"errors"
	"testing"
)

// fakeService is the in-memory projection: empty after a restart, refilled by a restore.
type fakeService struct {
	rows     []PendingApproval
	restored int
}

func (f *fakeService) ListAllJSON() []map[string]any { return f.ListPendingJSON() }

func (f *fakeService) ListPendingJSON() []map[string]any {
	out := []map[string]any{}
	for _, r := range f.rows {
		out = append(out, map[string]any{"id": r.ID})
	}
	return out
}

// The real manager keeps a live entry and never overwrites a warm request. The fake copies that
// rule, so the test proves a read cannot clobber what a turn waits on.
func (f *fakeService) RestorePendingApproval(p PendingApproval) {
	f.restored++
	for _, r := range f.rows {
		if r.ID == p.ID {
			return
		}
	}
	f.rows = append(f.rows, p)
}

type fakeSource struct {
	rows []PendingApproval
	err  error
}

func (f fakeSource) ListPendingApprovals(context.Context) ([]PendingApproval, error) {
	return f.rows, f.err
}

func pendingIDs(t *testing.T, got map[string]any) []string {
	t.Helper()
	rows, ok := got["approvals"].([]map[string]any)
	if !ok {
		t.Fatalf("approvals missing or wrong type: %#v", got)
	}
	ids := make([]string, 0, len(rows))
	for _, r := range rows {
		ids = append(ids, r["id"].(string))
	}
	return ids
}

// THIS IS THE A5 DEFECT. After a restart the in-memory projection is empty while live rows count
// down to timeout in the database. A read of memory alone told the operator there was nothing to
// decide. The read must refill from the database first.
func TestReadApprovals_RefillsAnEmptyProjectionFromTheDatabase(t *testing.T) {
	svc := &fakeService{}
	src := fakeSource{rows: []PendingApproval{{ID: "ap-8"}}}

	ids := pendingIDs(t, ReadApprovals(context.Background(), svc, src, "pending"))
	if len(ids) != 1 || ids[0] != "ap-8" {
		t.Fatalf("got %v, want [ap-8] from the database", ids)
	}
}

// The negative. Without a source the read projects memory only, so a revert that drops the refill
// cannot pass by returning rows from somewhere else.
func TestReadApprovals_NoSourceProjectsMemoryOnly(t *testing.T) {
	svc := &fakeService{}
	ids := pendingIDs(t, ReadApprovals(context.Background(), svc, nil, "pending"))
	if len(ids) != 0 {
		t.Fatalf("got %v, want no rows without a source", ids)
	}
}

// Reading often must not clobber a warm request. The live entry wins and the row count stays at one.
func TestReadApprovals_RehydrationKeepsTheLiveEntry(t *testing.T) {
	svc := &fakeService{rows: []PendingApproval{{ID: "ap-8", ToolName: "live"}}}
	src := fakeSource{rows: []PendingApproval{{ID: "ap-8", ToolName: "stored"}}}

	ReadApprovals(context.Background(), svc, src, "pending")
	ReadApprovals(context.Background(), svc, src, "pending")

	if len(svc.rows) != 1 || svc.rows[0].ToolName != "live" {
		t.Fatalf("got %#v, want the live entry kept", svc.rows)
	}
	if svc.restored != 2 {
		t.Fatalf("restored %d times, want 2: every read must refill", svc.restored)
	}
}

// A read error still answers the operator with what memory holds. Half a queue beats no answer.
func TestReadApprovals_ReadErrorStillProjectsMemory(t *testing.T) {
	svc := &fakeService{rows: []PendingApproval{{ID: "ap-1"}}}
	src := fakeSource{err: errors.New("database down")}

	ids := pendingIDs(t, ReadApprovals(context.Background(), svc, src, "pending"))
	if len(ids) != 1 || ids[0] != "ap-1" {
		t.Fatalf("got %v, want [ap-1] from memory", ids)
	}
}
