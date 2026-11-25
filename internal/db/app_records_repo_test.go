package db

import (
	"context"
	"errors"
	"testing"
	"time"
)

func newAppRecord(kind, id, status string) AppRecord {
	return AppRecord{AppID: "app-1", Kind: kind, RecordID: id, Body: `{"title":"t","owner":"alice"}`, Status: status, Author: "alice"}
}

// The repository is the app's durable ledger: what was written must come back, updates must change
// it in place, and the two list views must answer "all risks" and "everything still open" without
// leaking another app's rows or another kind's.
func TestAppRecords_WriteUpdateGetList(t *testing.T) {
	repo := NewAppRecordRepository(openTestStore(t))
	ctx := context.Background()

	for _, rec := range []AppRecord{
		newAppRecord("decision", "d1", "open"),
		newAppRecord("risk", "r1", "open"),
		newAppRecord("risk", "r2", "closed"),
		{AppID: "app-2", Kind: "risk", RecordID: "r1", Body: `{}`, Status: "open", Author: "bob"},
	} {
		if err := repo.Create(ctx, rec); err != nil {
			t.Fatalf("create %s/%s: %v", rec.Kind, rec.RecordID, err)
		}
	}

	got, err := repo.Get(ctx, "app-1", "risk", "r1")
	if err != nil || got.Body != `{"title":"t","owner":"alice"}` || got.Author != "alice" || got.CreatedAt == "" {
		t.Fatalf("get = %+v, %v", got, err)
	}
	if got.RedactedAt != "" || got.RedactedBy != "" {
		t.Errorf("a never-redacted record reports redaction: %+v", got)
	}

	upd := newAppRecord("risk", "r1", "closed")
	upd.Body, upd.Author = `{"title":"t2"}`, "carol"
	if err := repo.Update(ctx, upd); err != nil {
		t.Fatalf("update: %v", err)
	}
	if got, _ = repo.Get(ctx, "app-1", "risk", "r1"); got.Body != `{"title":"t2"}` || got.Status != "closed" || got.Author != "carol" {
		t.Errorf("update did not persist body, status and author: %+v", got)
	}

	risks, err := repo.ListByKind(ctx, "app-1", "risk")
	if err != nil || len(risks) != 2 {
		t.Fatalf("ListByKind(risk) = %d rows, %v; want app-1's two risks only", len(risks), err)
	}
	closed, err := repo.ListByStatus(ctx, "app-1", "closed")
	if err != nil || len(closed) != 2 {
		t.Fatalf("ListByStatus(closed) = %d rows, %v; want r1 and r2", len(closed), err)
	}
	open, _ := repo.ListByStatus(ctx, "app-1", "open")
	if len(open) != 1 || open[0].Kind != "decision" {
		t.Errorf("ListByStatus(open) = %+v; want only d1", open)
	}
}

// Writes to a missing key must fail loudly, and a duplicate create must not overwrite: a second
// writer silently replacing a decision is the loss this table exists to prevent.
func TestAppRecords_MissingAndDuplicateKeys(t *testing.T) {
	repo := NewAppRecordRepository(openTestStore(t))
	ctx := context.Background()

	if _, err := repo.Get(ctx, "app-1", "risk", "nope"); !errors.Is(err, ErrAppRecordNotFound) {
		t.Errorf("get missing = %v, want ErrAppRecordNotFound", err)
	}
	if err := repo.Update(ctx, newAppRecord("risk", "nope", "open")); !errors.Is(err, ErrAppRecordNotFound) {
		t.Errorf("update missing = %v, want ErrAppRecordNotFound", err)
	}
	if err := repo.Redact(ctx, "app-1", "risk", "nope", "ea"); !errors.Is(err, ErrAppRecordNotFound) {
		t.Errorf("redact missing = %v, want ErrAppRecordNotFound", err)
	}
	if err := repo.Create(ctx, newAppRecord("risk", "r1", "open")); err != nil {
		t.Fatal(err)
	}
	dup := newAppRecord("risk", "r1", "open")
	dup.Body = `{"overwritten":true}`
	if err := repo.Create(ctx, dup); err == nil {
		t.Error("duplicate create succeeded; it would overwrite a durable record")
	}
	if got, _ := repo.Get(ctx, "app-1", "risk", "r1"); got.Body == dup.Body {
		t.Error("duplicate create replaced the original body")
	}
	bad := newAppRecord("risk", "r2", "open")
	bad.Body = `not json`
	if err := repo.Create(ctx, bad); err == nil {
		t.Error("non-JSON body accepted; the body column must hold JSON")
	}
}

// Records are NOT memory: memory decays and is pruned, records must survive. This ages a record by
// ten years, then runs the full hygiene pass with the retention windows at their minimum. If a
// future retention rule or repair reaches app_records, this fails.
func TestAppRecords_HygieneAndRetentionNeverDelete(t *testing.T) {
	store := openTestStore(t)
	repo := NewAppRecordRepository(store)
	ctx := context.Background()

	if err := repo.Create(ctx, newAppRecord("decision", "d1", "closed")); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ExecContext(ctx,
		`UPDATE app_records SET created_at = '2000-01-01 00:00:00', updated_at = '2000-01-01 00:00:00'`); err != nil {
		t.Fatal(err)
	}

	policy := RetentionPolicy{QuarantineDays: 1, SessionDays: 1, FinancialDays: 1, AuditDays: 1, SecurityDays: 1, ScratchpadArchiveDays: 1}
	if _, err := store.RunHygiene(ctx, policy, time.Now().AddDate(10, 0, 0)); err != nil {
		t.Fatalf("hygiene: %v", err)
	}
	if _, err := repo.Get(ctx, "app-1", "decision", "d1"); err != nil {
		t.Errorf("hygiene deleted an aged, closed app record: %v", err)
	}

	class, ok := retentionClassification["app_records"]
	if !ok || class.bucket != retentionStaticExempt {
		t.Errorf("app_records classification = %+v (found=%v), want retentionStaticExempt", class, ok)
	}
}

// Redaction exists so a retention duty (EA-R85) can erase CONTENT without erasing the fact that the
// record existed. The row and id must survive, the body must be cleared, and the redaction must be
// recorded, otherwise references to the record dangle and nobody can tell it was redacted.
func TestAppRecords_RedactionClearsBodyKeepsRow(t *testing.T) {
	repo := NewAppRecordRepository(openTestStore(t))
	ctx := context.Background()

	if err := repo.Create(ctx, newAppRecord("decision", "d1", "closed")); err != nil {
		t.Fatal(err)
	}
	if err := repo.Redact(ctx, "app-1", "decision", "d1", "ea-retention"); err != nil {
		t.Fatalf("redact: %v", err)
	}
	got, err := repo.Get(ctx, "app-1", "decision", "d1")
	if err != nil {
		t.Fatalf("redacted record is gone: %v", err)
	}
	if got.Body != RedactedBody || got.RecordID != "d1" || got.Status != "closed" {
		t.Errorf("whole-body redaction = %+v; want body %q, id and status kept", got, RedactedBody)
	}
	if got.RedactedAt == "" || got.RedactedBy != "ea-retention" {
		t.Errorf("redaction not recorded: at=%q by=%q", got.RedactedAt, got.RedactedBy)
	}
	if list, _ := repo.ListByKind(ctx, "app-1", "decision"); len(list) != 1 {
		t.Errorf("redacted record missing from list: %d rows", len(list))
	}
}

// Field redaction must erase only what was named: the rest of the record stays useful.
func TestAppRecords_FieldRedactionKeepsOtherFields(t *testing.T) {
	repo := NewAppRecordRepository(openTestStore(t))
	ctx := context.Background()

	if err := repo.Create(ctx, newAppRecord("risk", "r1", "open")); err != nil {
		t.Fatal(err)
	}
	if err := repo.Redact(ctx, "app-1", "risk", "r1", "ea", "owner", "absent"); err != nil {
		t.Fatalf("redact: %v", err)
	}
	got, _ := repo.Get(ctx, "app-1", "risk", "r1")
	if want := `{"title":"t","owner":"` + RedactedValue + `"}`; got.Body != want {
		t.Errorf("body = %s, want %s (named field replaced, others and absent names untouched)", got.Body, want)
	}
	if got.RedactedBy != "ea" {
		t.Errorf("field redaction not recorded: %+v", got)
	}
	if err := repo.Redact(ctx, "app-1", "risk", "r1", "ea", `a"b`); err == nil {
		t.Error("field name with a double quote accepted into a JSON path")
	}
}

// A project manager install binds one project (PM-R51, KOP-340). The binding must survive a
// write and come back on every read path, and an update must not move a record to another
// project: re-homing a decision silently would make a project report wrong with no trace.
func TestAppRecords_ProjectBindingPersistsAndUpdateCannotMoveIt(t *testing.T) {
	repo := NewAppRecordRepository(openTestStore(t))
	ctx := context.Background()

	bound := newAppRecord("decision", "d1", "open")
	bound.ProjectID = "proj-alpha"
	if err := repo.Create(ctx, bound); err != nil {
		t.Fatalf("create: %v", err)
	}
	// A row written with no binding is legitimate: it is what every row written before the
	// binding existed truthfully carries.
	if err := repo.Create(ctx, newAppRecord("decision", "d2", "open")); err != nil {
		t.Fatalf("create unbound: %v", err)
	}

	got, err := repo.Get(ctx, "app-1", "decision", "d1")
	if err != nil || got.ProjectID != "proj-alpha" {
		t.Fatalf("get project_id = %q, %v; want proj-alpha", got.ProjectID, err)
	}
	rows, err := repo.ListByKind(ctx, "app-1", "decision")
	if err != nil || len(rows) != 2 {
		t.Fatalf("ListByKind = %d rows, %v; want 2", len(rows), err)
	}
	if rows[0].ProjectID != "proj-alpha" || rows[1].ProjectID != "" {
		t.Errorf("list lost the binding: %q and %q", rows[0].ProjectID, rows[1].ProjectID)
	}

	moved := newAppRecord("decision", "d1", "closed")
	moved.ProjectID = "proj-beta"
	if err := repo.Update(ctx, moved); err != nil {
		t.Fatalf("update: %v", err)
	}
	if got, _ = repo.Get(ctx, "app-1", "decision", "d1"); got.ProjectID != "proj-alpha" {
		t.Errorf("update moved the record to %q; the binding is set once, at create", got.ProjectID)
	}
}
