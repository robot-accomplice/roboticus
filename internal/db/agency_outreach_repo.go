package db

import (
	"context"
	"time"
)

// Outreach statuses. Only "sent" counts against the daily cap and the interval.
const (
	OutreachSent   = "sent"
	OutreachFailed = "failed"
	OutreachHeld   = "held"
)

// AgencyOutreachRow is one attempt to message the operator unasked with a proposal.
type AgencyOutreachRow struct {
	ID, IdeaID, Status, Reason, Platforms, Message string
}

// AgencyOutreachRepository records unasked proposal messages and answers the cap questions.
type AgencyOutreachRepository struct{ store *Store }

// NewAgencyOutreachRepository creates the repository.
func NewAgencyOutreachRepository(store *Store) *AgencyOutreachRepository {
	return &AgencyOutreachRepository{store: store}
}

// Record writes one attempt.
func (r *AgencyOutreachRepository) Record(ctx context.Context, row AgencyOutreachRow) error {
	if row.ID == "" {
		row.ID = NewID()
	}
	_, err := r.store.ExecContext(ctx, `
		INSERT INTO agency_outreach (id, idea_id, status, reason, platforms, message, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)`,
		row.ID, row.IdeaID, row.Status, row.Reason, row.Platforms, row.Message, time.Now().UnixMilli())
	return err
}

// SentSince counts messages sent at or after since, and returns the newest send time
// (zero when none was ever sent).
func (r *AgencyOutreachRepository) SentSince(ctx context.Context, since time.Time) (int, time.Time, error) {
	var count int
	var last int64
	err := r.store.QueryRowContext(ctx, `
		SELECT
			(SELECT COUNT(*) FROM agency_outreach WHERE status = 'sent' AND created_at >= ?),
			(SELECT COALESCE(MAX(created_at), 0) FROM agency_outreach WHERE status = 'sent')`,
		since.UnixMilli()).Scan(&count, &last)
	if err != nil {
		return 0, time.Time{}, err
	}
	if last == 0 {
		return count, time.Time{}, nil
	}
	return count, time.UnixMilli(last), nil
}

// WasSent reports whether the idea already reached the operator.
func (r *AgencyOutreachRepository) WasSent(ctx context.Context, ideaID string) (bool, error) {
	var n int
	err := r.store.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM agency_outreach WHERE idea_id = ? AND status = 'sent'`, ideaID).Scan(&n)
	return n > 0, err
}
