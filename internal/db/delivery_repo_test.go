package db

import (
	"context"
	"testing"
	"time"
)

// rfcMs reads an RFC3339 test time as the epoch ms the queue columns store.
func rfcMs(t *testing.T, s string) int64 {
	t.Helper()
	v, err := time.Parse(time.RFC3339, s)
	if err != nil {
		t.Fatalf("parse %q: %v", s, err)
	}
	return EpochMs(v)
}

func TestDeliveryRepository_EnqueueAndList(t *testing.T) {
	store := testTempStore(t)
	repo := NewDeliveryRepository(store)
	ctx := context.Background()

	row := DeliveryRow{
		ID:          "dq-1",
		Channel:     "telegram",
		RecipientID: "user-123",
		Content:     "Hello!",
		MaxAttempts: 3,
	}
	if err := repo.Enqueue(ctx, row); err != nil {
		t.Fatalf("Enqueue: %v", err)
	}

	pending, err := repo.ListPending(ctx, 10)
	if err != nil {
		t.Fatalf("ListPending: %v", err)
	}
	if len(pending) != 1 {
		t.Errorf("got %d pending, want 1", len(pending))
	}
	if pending[0].Channel != "telegram" {
		t.Errorf("Channel = %q, want telegram", pending[0].Channel)
	}
}

func TestDeliveryRepository_MarkDelivered(t *testing.T) {
	store := testTempStore(t)
	repo := NewDeliveryRepository(store)
	ctx := context.Background()

	_ = repo.Enqueue(ctx, DeliveryRow{ID: "dq-1", Channel: "slack", RecipientID: "u-1", Content: "hi", MaxAttempts: 3})

	if err := repo.MarkInFlight(ctx, "dq-1"); err != nil {
		t.Fatalf("MarkInFlight: %v", err)
	}
	if err := repo.MarkDelivered(ctx, "dq-1"); err != nil {
		t.Fatalf("MarkDelivered: %v", err)
	}

	got, err := repo.GetByID(ctx, "dq-1")
	if err != nil {
		t.Fatalf("GetByID: %v", err)
	}
	if got.Status != "delivered" {
		t.Errorf("Status = %q, want delivered", got.Status)
	}
	if got.Attempts != 1 {
		t.Errorf("Attempts = %d, want 1", got.Attempts)
	}
}

func TestDeliveryRepository_MarkFailed_DeadLetter(t *testing.T) {
	store := testTempStore(t)
	repo := NewDeliveryRepository(store)
	ctx := context.Background()

	_ = repo.Enqueue(ctx, DeliveryRow{ID: "dq-1", Channel: "email", RecipientID: "u-1", Content: "test", MaxAttempts: 1})
	_ = repo.MarkInFlight(ctx, "dq-1") // attempts becomes 1

	// Fail — attempts(1) >= max_attempts(1), should become dead_letter.
	if err := repo.MarkFailed(ctx, "dq-1", "connection refused", rfcMs(t, "2099-01-01T00:00:00Z")); err != nil {
		t.Fatalf("MarkFailed: %v", err)
	}

	got, _ := repo.GetByID(ctx, "dq-1")
	if got.Status != "dead_letter" {
		t.Errorf("Status = %q, want dead_letter", got.Status)
	}
	if got.LastError != "connection refused" {
		t.Errorf("LastError = %q, want 'connection refused'", got.LastError)
	}
}

// ReplayAllDeadLetters is the mechanic's dead-letter self-complete: it resets every
// dead-lettered delivery to pending for retry and clears its last_error, and leaves
// non-dead-lettered rows untouched. It returns the count requeued.
func TestDeliveryRepository_ReplayAllDeadLetters(t *testing.T) {
	store := testTempStore(t)
	repo := NewDeliveryRepository(store)
	ctx := context.Background()

	// Two dead-lettered deliveries (max_attempts=1, one failure each).
	for _, id := range []string{"dq-1", "dq-2"} {
		_ = repo.Enqueue(ctx, DeliveryRow{ID: id, Channel: "email", RecipientID: "u", Content: "x", MaxAttempts: 1})
		_ = repo.MarkInFlight(ctx, id)
		_ = repo.MarkFailed(ctx, id, "boom", rfcMs(t, "2099-01-01T00:00:00Z"))
	}
	// One healthy pending delivery that must NOT be touched.
	_ = repo.Enqueue(ctx, DeliveryRow{ID: "dq-live", Channel: "slack", RecipientID: "u", Content: "y", MaxAttempts: 3})

	replayed, err := repo.ReplayAllDeadLetters(ctx)
	if err != nil {
		t.Fatalf("ReplayAllDeadLetters: %v", err)
	}
	if replayed != 2 {
		t.Fatalf("replayed = %d, want 2", replayed)
	}
	for _, id := range []string{"dq-1", "dq-2"} {
		got, _ := repo.GetByID(ctx, id)
		if got.Status != "pending" {
			t.Errorf("%s status = %q, want pending after replay", id, got.Status)
		}
		if got.LastError != "" {
			t.Errorf("%s last_error = %q, want cleared", id, got.LastError)
		}
	}
	// The already-pending row is unaffected and a second replay is a no-op.
	if again, _ := repo.ReplayAllDeadLetters(ctx); again != 0 {
		t.Errorf("second replay requeued %d, want 0 (nothing dead-lettered)", again)
	}
}

func TestDeliveryRepository_CountByStatus(t *testing.T) {
	store := testTempStore(t)
	repo := NewDeliveryRepository(store)
	ctx := context.Background()

	_ = repo.Enqueue(ctx, DeliveryRow{ID: "dq-1", Channel: "slack", RecipientID: "u-1", Content: "a", MaxAttempts: 3})
	_ = repo.Enqueue(ctx, DeliveryRow{ID: "dq-2", Channel: "slack", RecipientID: "u-2", Content: "b", MaxAttempts: 3})
	_ = repo.MarkDelivered(ctx, "dq-1")

	counts, err := repo.CountByStatus(ctx)
	if err != nil {
		t.Fatalf("CountByStatus: %v", err)
	}
	if counts["pending"] != 1 {
		t.Errorf("pending count = %d, want 1", counts["pending"])
	}
	if counts["delivered"] != 1 {
		t.Errorf("delivered count = %d, want 1", counts["delivered"])
	}
}

// The channel queue dedupes on this lookup. A missing key must read as "not
// found" with no error, or every first send would log a spurious failure.
func TestDeliveryRepository_FindIDByIdempotencyKey(t *testing.T) {
	repo := NewDeliveryRepository(testTempStore(t))
	ctx := context.Background()

	if _, found, err := repo.FindIDByIdempotencyKey(ctx, "k1"); err != nil || found {
		t.Fatalf("missing key: found=%v err=%v, want false, nil", found, err)
	}
	row := DeliveryRow{ID: "dq-1", Channel: "c", RecipientID: "r", Content: "x",
		IdempotencyKey: "k1", Status: "delivered", MaxAttempts: 3,
		NextRetryAt: rfcMs(t, "2026-01-01T00:00:00Z"), CreatedAt: rfcMs(t, "2026-01-01T00:00:00Z")}
	if err := repo.Upsert(ctx, row); err != nil {
		t.Fatalf("Upsert: %v", err)
	}
	id, found, err := repo.FindIDByIdempotencyKey(ctx, "k1")
	if err != nil || !found || id != "dq-1" {
		t.Fatalf("delivered key: id=%q found=%v err=%v, want dq-1 true nil", id, found, err)
	}
}

// Recovery must reload every unfinished row, even one whose retry time is in
// the future, or a backed-off message is lost on restart. Upsert and
// UpdateState must round-trip the full state recovery depends on.
func TestDeliveryRepository_ListUnfinishedAndDeadLetters(t *testing.T) {
	repo := NewDeliveryRepository(testTempStore(t))
	ctx := context.Background()

	base := DeliveryRow{Channel: "c", RecipientID: "r", Content: "x", MaxAttempts: 3,
		CreatedAt: rfcMs(t, "2026-01-01T00:00:00Z")}
	for _, r := range []struct{ id, status, retry, created string }{
		{"future", "pending", "2999-01-01T00:00:00Z", "2026-01-01T00:00:00Z"},
		{"flight", "in_flight", "2026-01-01T00:00:00Z", "2026-01-01T00:00:00Z"},
		{"done", "delivered", "2026-01-01T00:00:00Z", "2026-01-01T00:00:00Z"},
		{"dead-old", "dead_letter", "2026-01-01T00:00:00Z", "2026-01-01T00:00:00Z"},
		{"dead-new", "dead_letter", "2026-01-01T00:00:00Z", "2026-02-01T00:00:00Z"},
	} {
		row := base
		row.ID, row.Status, row.NextRetryAt, row.CreatedAt = r.id, r.status, rfcMs(t, r.retry), rfcMs(t, r.created)
		if err := repo.Upsert(ctx, row); err != nil {
			t.Fatalf("Upsert %s: %v", r.id, err)
		}
	}
	if err := repo.UpdateState(ctx, "flight", "in_flight", 2, rfcMs(t, "2026-01-02T00:00:00Z"), "timeout"); err != nil {
		t.Fatalf("UpdateState: %v", err)
	}

	unfinished, err := repo.ListUnfinished(ctx, 10)
	if err != nil {
		t.Fatalf("ListUnfinished: %v", err)
	}
	got := map[string]DeliveryRow{}
	for _, r := range unfinished {
		got[r.ID] = r
	}
	if len(got) != 2 || got["future"].ID == "" || got["flight"].ID == "" {
		t.Fatalf("ListUnfinished ids = %v, want future and flight", got)
	}
	if f := got["flight"]; f.Attempts != 2 || f.LastError != "timeout" || f.NextRetryAt != rfcMs(t, "2026-01-02T00:00:00Z") {
		t.Errorf("UpdateState not persisted: %+v", f)
	}

	dead, err := repo.ListDeadLetters(ctx, 10)
	if err != nil {
		t.Fatalf("ListDeadLetters: %v", err)
	}
	if len(dead) != 2 || dead[0].ID != "dead-new" || dead[1].ID != "dead-old" {
		t.Fatalf("ListDeadLetters = %+v, want dead-new then dead-old", dead)
	}
}
