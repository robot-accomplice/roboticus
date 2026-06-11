package db

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestMechanicQuarantine_CapturesAndRestoresAllowlistedRow(t *testing.T) {
	store := testStore(t)
	ctx := context.Background()
	if _, err := store.ExecContext(ctx,
		`INSERT INTO knowledge_facts (id, subject, relation, object, confidence)
		 VALUES ('fact-quarantine', 'I cannot browse', 'uses', 'browser tool', 0.75)`); err != nil {
		t.Fatalf("insert knowledge fact: %v", err)
	}

	records, err := store.QuarantineRows(ctx, MechanicQuarantineOptions{
		SourceTable:   "knowledge_facts",
		SourceIDs:     []string{"fact-quarantine"},
		Reason:        "false capability denial",
		Diagnosis:     "capability_denial",
		RepairRunID:   "repair-1",
		RetentionDays: 30,
	})
	if err != nil {
		t.Fatalf("QuarantineRows: %v", err)
	}
	if len(records) != 1 {
		t.Fatalf("records = %d, want 1", len(records))
	}
	if records[0].RowHash == "" {
		t.Fatal("expected row hash")
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(records[0].RowPayloadJSON), &payload); err != nil {
		t.Fatalf("payload json: %v", err)
	}
	if payload["id"] != "fact-quarantine" {
		t.Fatalf("payload id = %#v", payload["id"])
	}
	if _, err := store.ExecContext(ctx, `DELETE FROM knowledge_facts WHERE id = 'fact-quarantine'`); err != nil {
		t.Fatalf("delete fact: %v", err)
	}

	result, err := store.RestoreQuarantinedRow(ctx, records[0].ID)
	if err != nil {
		t.Fatalf("RestoreQuarantinedRow: %v", err)
	}
	if result != MechanicQuarantineStatusRestored {
		t.Fatalf("restore result = %q", result)
	}
	var count int
	if err := store.QueryRowContext(ctx, `SELECT COUNT(*) FROM knowledge_facts WHERE id = 'fact-quarantine'`).Scan(&count); err != nil {
		t.Fatalf("count restored row: %v", err)
	}
	if count != 1 {
		t.Fatalf("restored count = %d, want 1", count)
	}
}

func TestMechanicQuarantine_RejectsNonAllowlistedTable(t *testing.T) {
	store := testStore(t)
	_, err := store.QuarantineRows(context.Background(), MechanicQuarantineOptions{
		SourceTable:   "sessions",
		SourceIDs:     []string{"session-1"},
		Reason:        "not allowed",
		Diagnosis:     "test",
		RetentionDays: 30,
	})
	if err == nil || !strings.Contains(err.Error(), "not allowlisted") {
		t.Fatalf("expected allowlist error, got %v", err)
	}
}

func TestMechanicQuarantine_RestoreExistingTargetNeedsManualAction(t *testing.T) {
	store := testStore(t)
	ctx := context.Background()
	if _, err := store.ExecContext(ctx,
		`INSERT INTO knowledge_facts (id, subject, relation, object, confidence)
		 VALUES ('fact-existing', 'old', 'uses', 'browser tool', 0.75)`); err != nil {
		t.Fatalf("insert knowledge fact: %v", err)
	}
	records, err := store.QuarantineRows(ctx, MechanicQuarantineOptions{
		SourceTable:   "knowledge_facts",
		SourceIDs:     []string{"fact-existing"},
		Reason:        "existing row",
		Diagnosis:     "restore_test",
		RetentionDays: 30,
	})
	if err != nil {
		t.Fatalf("QuarantineRows: %v", err)
	}
	result, err := store.RestoreQuarantinedRow(ctx, records[0].ID)
	if err != nil {
		t.Fatalf("RestoreQuarantinedRow: %v", err)
	}
	if !strings.Contains(result, MechanicQuarantineStatusNeedsManualAction) {
		t.Fatalf("restore result = %q", result)
	}
	record, err := store.GetMechanicQuarantineRecord(ctx, records[0].ID)
	if err != nil {
		t.Fatalf("GetMechanicQuarantineRecord: %v", err)
	}
	if record.RestoredAt.Valid {
		t.Fatal("manual-action restore attempt must not mark restored_at")
	}
}

func TestMechanicQuarantine_PurgesExpiredRecords(t *testing.T) {
	store := testStore(t)
	ctx := context.Background()
	if _, err := store.ExecContext(ctx,
		`INSERT INTO knowledge_facts (id, subject, relation, object, confidence)
		 VALUES ('fact-expire', 'old', 'uses', 'browser tool', 0.75)`); err != nil {
		t.Fatalf("insert knowledge fact: %v", err)
	}
	records, err := store.QuarantineRows(ctx, MechanicQuarantineOptions{
		SourceTable:   "knowledge_facts",
		SourceIDs:     []string{"fact-expire"},
		Reason:        "old row",
		Diagnosis:     "expired_test",
		RetentionDays: 1,
	})
	if err != nil {
		t.Fatalf("QuarantineRows: %v", err)
	}
	purged, err := store.PurgeExpiredMechanicQuarantine(ctx, time.Now().AddDate(0, 0, 2))
	if err != nil {
		t.Fatalf("PurgeExpiredMechanicQuarantine: %v", err)
	}
	if purged != int64(len(records)) {
		t.Fatalf("purged = %d, want %d", purged, len(records))
	}
}
