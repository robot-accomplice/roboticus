package pipeline

import (
	"context"
	"testing"
	"time"

	"roboticus/internal/db"
	"roboticus/internal/testutil"
)

// insertPendingConsent stores a pending cross-channel consent for a new
// telegram session that a discord requester asked for, expiring at expiresAt.
func insertPendingConsent(t *testing.T, store *db.Store, expiresAt time.Time) (sessID, reqID string) {
	t.Helper()
	ctx := context.Background()
	sessID, reqID = db.NewID(), db.NewID()
	if _, err := store.ExecContext(ctx,
		`INSERT INTO sessions (id, agent_id, scope_key) VALUES (?, 'a1', ?)`,
		sessID, "telegram:"+sessID); err != nil {
		t.Fatalf("insert session: %v", err)
	}
	if _, err := store.ExecContext(ctx,
		`INSERT INTO consent_requests (id, session_id, origin_channel, requesting_channel, requesting_recipient, status, expires_at)
		 VALUES (?, ?, 'telegram', 'discord', 'u1', 'pending', ?)`,
		reqID, sessID, db.EpochMs(expiresAt)); err != nil {
		t.Fatalf("insert consent: %v", err)
	}
	return sessID, reqID
}

// A consent lasts 5 minutes. A "yes" that arrives after that must not grant
// access. With text timestamps a consent stayed valid until the UTC date
// changed, which let a late reply open the session to another channel (KOP-434).
func TestConsent_ExpiredSixMinutesAgoDoesNotGrant(t *testing.T) {
	store := testutil.TempStore(t)
	pipe := New(PipelineDeps{Store: store})
	sessID, reqID := insertPendingConsent(t, store, time.Now().Add(-6*time.Minute))

	got, _ := pipe.handleConsentConfirmation(context.Background(), &Session{ID: sessID},
		Input{Platform: "telegram", Content: "yes"})
	if got == ConsentGranted {
		t.Fatal("a consent that expired 6 minutes ago granted cross-channel access")
	}
	var status string
	if err := store.QueryRowContext(context.Background(),
		`SELECT status FROM consent_requests WHERE id = ?`, reqID).Scan(&status); err != nil {
		t.Fatalf("read consent: %v", err)
	}
	if status != "pending" {
		t.Errorf("expired consent status = %q, want it left pending", status)
	}
}

// The control: a consent still inside its window grants, so the test above
// fails for the expiry and not for a broken setup.
func TestConsent_UnexpiredGrantsAndRecordsResolution(t *testing.T) {
	store := testutil.TempStore(t)
	pipe := New(PipelineDeps{Store: store})
	sessID, reqID := insertPendingConsent(t, store, time.Now().Add(4*time.Minute))

	before := db.EpochMs(time.Now())
	got, _ := pipe.handleConsentConfirmation(context.Background(), &Session{ID: sessID},
		Input{Platform: "telegram", Content: "yes"})
	if got != ConsentGranted {
		t.Fatalf("result = %v, want ConsentGranted for a consent inside its window", got)
	}
	var resolvedAt int64
	if err := store.QueryRowContext(context.Background(),
		`SELECT resolved_at FROM consent_requests WHERE id = ?`, reqID).Scan(&resolvedAt); err != nil {
		t.Fatalf("resolved_at is not an integer: %v", err)
	}
	if resolvedAt < before {
		t.Errorf("resolved_at = %d, want epoch ms at or after %d", resolvedAt, before)
	}
}
