package db

import (
	"context"
	"testing"

	"kopos/internal/approvalstate"
	"kopos/internal/core"
)

func tableCount(t *testing.T, s *Store, table string) int {
	t.Helper()
	var n int
	if err := s.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM `+table).Scan(&n); err != nil {
		t.Fatalf("count %s: %v", table, err)
	}
	return n
}

// An action nobody configured must ask first, and merely looking must not create state: a read that
// wrote a row would let a status page quietly populate the authority table.
func TestAppAutonomy_UnknownActionReadsProposeAndWritesNothing(t *testing.T) {
	store := openTestStore(t)
	repo := NewAppAutonomyRepository(store)
	mode, err := repo.Mode(context.Background(), "app-1", "close_risk")
	if err != nil || mode != ModePropose {
		t.Fatalf("mode = %q, %v; want propose", mode, err)
	}
	if n := tableCount(t, store, "app_action_autonomy"); n != 0 {
		t.Errorf("reading a mode wrote %d autonomy rows", n)
	}
}

// A mode is a grant of authority. The trail must show who granted it, why, and from what, and the
// history row must commit with the change so neither can exist without the other.
func TestAppAutonomy_SetModeWritesHistoryWithTheChange(t *testing.T) {
	store := openTestStore(t)
	repo := NewAppAutonomyRepository(store)
	ctx := context.Background()
	if err := repo.SetMode(ctx, "app-1", "close_risk", ModeShadow, "jonathan", "start observing"); err != nil {
		t.Fatalf("SetMode: %v", err)
	}
	if mode, _ := repo.Mode(ctx, "app-1", "close_risk"); mode != ModeShadow {
		t.Errorf("mode = %q, want shadow", mode)
	}
	h, err := repo.History(ctx, "app-1", "close_risk")
	if err != nil || len(h) != 1 {
		t.Fatalf("history = %+v, %v", h, err)
	}
	if h[0].OldMode != ModePropose || h[0].NewMode != ModeShadow || h[0].ChangedBy != "jonathan" || h[0].Reason != "start observing" {
		t.Errorf("history row wrong: %+v", h[0])
	}

	// Same mode again: the operator asserted it, so the trail records it.
	if err := repo.SetMode(ctx, "app-1", "close_risk", ModeShadow, "jonathan", "reaffirm"); err != nil {
		t.Fatalf("SetMode same: %v", err)
	}
	if h, _ = repo.History(ctx, "app-1", "close_risk"); len(h) != 2 || h[1].OldMode != ModeShadow {
		t.Errorf("a no-op change must still add a history row: %+v", h)
	}
}

// If the history write fails, the mode must not change: a grant with no record of who gave it is the
// failure this table exists to prevent. Dropping the history table makes its insert fail.
func TestAppAutonomy_SetModeIsAtomicWithHistory(t *testing.T) {
	store := openTestStore(t)
	repo := NewAppAutonomyRepository(store)
	ctx := context.Background()
	if _, err := store.ExecContext(ctx, `DROP TABLE app_action_autonomy_history`); err != nil {
		t.Fatalf("drop: %v", err)
	}
	if err := repo.SetMode(ctx, "app-1", "a", ModeAuto, "jonathan", "r"); err == nil {
		t.Fatal("SetMode succeeded with no history table")
	}
	if mode, _ := repo.Mode(ctx, "app-1", "a"); mode != ModePropose {
		t.Errorf("mode changed to %q although its history row failed", mode)
	}
}

// Every refusal protects the audit trail: an unknown mode would break the gate, and an anonymous or
// unexplained change cannot be answered for later.
func TestAppAutonomy_SetModeRefusesBadInput(t *testing.T) {
	store := openTestStore(t)
	repo := NewAppAutonomyRepository(store)
	ctx := context.Background()
	for name, args := range map[string][3]string{
		"unknown mode": {"yolo", "jonathan", "r"},
		"empty actor":  {ModeAuto, "", "r"},
		"empty reason": {ModeAuto, "jonathan", ""},
	} {
		if err := repo.SetMode(ctx, "app-1", "a", args[0], args[1], args[2]); err == nil {
			t.Errorf("%s: SetMode succeeded", name)
		}
	}
	if err := repo.Revoke(ctx, "app-1", "a", "", "r"); err == nil {
		t.Error("Revoke accepted an empty actor")
	}
	if n := tableCount(t, store, "app_action_autonomy") + tableCount(t, store, "app_action_autonomy_history"); n != 0 {
		t.Errorf("refused calls wrote %d rows", n)
	}
}

// PM-R32: a revocation resets the mode AND the qualifying counts, but the evidence behind the old
// grant must stay for root-cause work. Counts must read zero while the rows still exist.
func TestAppAutonomy_RevokeResetsCountsButKeepsRows(t *testing.T) {
	store := openTestStore(t)
	repo := NewAppAutonomyRepository(store)
	ctx := context.Background()
	if err := repo.SetMode(ctx, "app-1", "a", ModeAuto, "jonathan", "graduated"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		if err := repo.RecordOutcome(ctx, "app-1", "a", ModeAuto, OutcomeApproved); err != nil {
			t.Fatal(err)
		}
	}
	if c, _ := repo.Counts(ctx, "app-1", "a"); c[ModeAuto][OutcomeApproved] != 3 {
		t.Fatalf("counts before revoke = %v", c)
	}
	if err := repo.Revoke(ctx, "app-1", "a", "jonathan", "bad send"); err != nil {
		t.Fatalf("Revoke: %v", err)
	}
	if mode, _ := repo.Mode(ctx, "app-1", "a"); mode != ModePropose {
		t.Errorf("mode after revoke = %q", mode)
	}
	if c, _ := repo.Counts(ctx, "app-1", "a"); len(c) != 0 {
		t.Errorf("counts after revoke = %v, want none", c)
	}
	if n := tableCount(t, store, "app_action_outcomes"); n != 3 {
		t.Errorf("superseded outcome rows = %d, want 3 kept", n)
	}
	// New evidence counts in the new epoch only.
	if err := repo.RecordOutcome(ctx, "app-1", "a", ModePropose, OutcomeRejected); err != nil {
		t.Fatal(err)
	}
	if c, _ := repo.Counts(ctx, "app-1", "a"); c[ModePropose][OutcomeRejected] != 1 || len(c) != 1 {
		t.Errorf("counts in new epoch = %v", c)
	}
	// Revoking an action that has no row still starts a clean epoch and a trail.
	if err := repo.Revoke(ctx, "app-1", "fresh", "jonathan", "precaution"); err != nil {
		t.Fatalf("Revoke fresh: %v", err)
	}
	if h, _ := repo.History(ctx, "app-1", "fresh"); len(h) != 1 || h[0].OldMode != ModePropose {
		t.Errorf("fresh revoke history = %+v", h)
	}
}

// Graduation evidence is read per mode: approvals seen in propose mode say nothing about auto mode.
// Mixing them would let a count qualify an action on the wrong evidence.
func TestAppAutonomy_CountsSeparateByModeAndAction(t *testing.T) {
	repo := NewAppAutonomyRepository(openTestStore(t))
	ctx := context.Background()
	for _, o := range []struct{ action, mode, outcome string }{
		{"a", ModePropose, OutcomeApproved}, {"a", ModePropose, OutcomeApproved},
		{"a", ModeShadow, OutcomeRejected}, {"a", ModeAuto, OutcomeOverridden},
		{"b", ModePropose, OutcomeApproved},
	} {
		if err := repo.RecordOutcome(ctx, "app-1", o.action, o.mode, o.outcome); err != nil {
			t.Fatal(err)
		}
	}
	c, err := repo.Counts(ctx, "app-1", "a")
	if err != nil {
		t.Fatal(err)
	}
	if c[ModePropose][OutcomeApproved] != 2 || c[ModeShadow][OutcomeRejected] != 1 || c[ModeAuto][OutcomeOverridden] != 1 {
		t.Errorf("counts = %v", c)
	}
	if c[ModePropose][OutcomeRejected] != 0 || c[ModeAuto][OutcomeApproved] != 0 {
		t.Errorf("modes leaked into each other: %v", c)
	}
	if err := repo.RecordOutcome(ctx, "app-1", "a", ModeAuto, "maybe"); err == nil {
		t.Error("an unknown outcome was accepted")
	}
}

// The auditor reads the shadow log before graduation, so entries must come back in order, as
// written, and a non-JSON entry must be refused at the table.
func TestAppAutonomy_ShadowLogKeepsOrderAndRequiresJSON(t *testing.T) {
	repo := NewAppAutonomyRepository(openTestStore(t))
	ctx := context.Background()
	for _, s := range []string{`{"n":1}`, `{"n":2}`} {
		if err := repo.RecordShadow(ctx, "app-1", "a", s); err != nil {
			t.Fatal(err)
		}
	}
	got, err := repo.Shadow(ctx, "app-1", "a")
	if err != nil || len(got) != 2 || got[0].Intended != `{"n":1}` || got[1].Intended != `{"n":2}` {
		t.Fatalf("shadow = %+v, %v", got, err)
	}
	if err := repo.RecordShadow(ctx, "app-1", "a", "not json"); err == nil {
		t.Error("non-JSON intended was accepted")
	}
}

// The gate lives in approvalstate and names its modes as strings. If those drift from the stored
// values, a stored 'auto' would fail closed to propose and the feature would silently never graduate.
func TestAppAutonomy_ModeNamesMatchTheGate(t *testing.T) {
	if approvalstate.ModePropose != ModePropose || approvalstate.ModeShadow != ModeShadow || approvalstate.ModeAuto != ModeAuto {
		t.Fatal("approvalstate mode names drifted from the db mode names")
	}
}

// The adapter must file a real pending row and return its id, or propose mode would promise an
// approval the operator can never see.
func TestApprovalsRepository_CreateApprovalFilesPendingRow(t *testing.T) {
	store := openTestStore(t)
	repo := NewApprovalsRepository(store)
	ctx := context.Background()
	id, err := repo.CreateApproval(ctx, approvalstate.ApprovalDraft{ToolName: "pm.close_risk", ToolInput: `{}`, SessionID: "s", TimeoutAt: "2099-01-01 00:00:00"})
	if err != nil || id == "" {
		t.Fatalf("CreateApproval = %q, %v", id, err)
	}
	pending, _ := repo.ListPending(ctx)
	if len(pending) != 1 || pending[0].ID != id || pending[0].ToolName != "pm.close_risk" {
		t.Errorf("pending = %+v", pending)
	}
}

// An autonomy mode change must accrue under its OWN writer tag.
//
// The per-subsystem write accounting exists so an RCA can NAME the subsystem that holds the single
// serialized writer. SetMode and Revoke were first tagged "hygiene", the mechanic maintenance loop.
// Two unrelated subsystems then shared one name, and the accounting could no longer tell an
// operator authority change from a background sweep.
//
// This test fails if the tag goes back to hygiene, or to any other existing tag.
func TestAppAutonomy_ModeChangeAccruesUnderItsOwnWriterTag(t *testing.T) {
	store := openTestStore(t)
	repo := NewAppAutonomyRepository(store)

	before := map[string]int64{}
	for _, s := range store.WriterContention() {
		before[s.Writer] = s.Count
	}

	if err := repo.SetMode(context.Background(), "app-1", "close_risk", ModeAuto, "operator-1", "trusted"); err != nil {
		t.Fatalf("set mode: %v", err)
	}

	after := map[string]int64{}
	for _, s := range store.WriterContention() {
		after[s.Writer] = s.Count
	}
	if after[core.DBWriterAppAutonomy] != before[core.DBWriterAppAutonomy]+1 {
		t.Errorf("mode change not accounted under %q: before=%d after=%d (want +1)",
			core.DBWriterAppAutonomy, before[core.DBWriterAppAutonomy], after[core.DBWriterAppAutonomy])
	}
	if after[core.DBWriterHygiene] != before[core.DBWriterHygiene] {
		t.Errorf("mode change accrued under %q: an operator authority change is not the mechanic loop",
			core.DBWriterHygiene)
	}
}
