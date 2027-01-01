package db

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	"roboticus/internal/core"
)

// AgencyCommitmentRepository persists active commitments and proactive
// initiative RCA events in SQLite.
type AgencyCommitmentRepository struct {
	q Querier
}

// NewAgencyCommitmentRepository creates a commitment ledger repository.
func NewAgencyCommitmentRepository(q Querier) *AgencyCommitmentRepository {
	return &AgencyCommitmentRepository{q: q}
}

// Upsert inserts or updates a commitment row.
func (r *AgencyCommitmentRepository) Upsert(ctx context.Context, row core.AgencyCommitmentRow) error {
	if r == nil || r.q == nil {
		return fmt.Errorf("commitment repository not initialized")
	}
	if strings.TrimSpace(row.ID) == "" {
		row.ID = newCommitmentID()
	}
	if strings.TrimSpace(row.Kind) == "" {
		row.Kind = "user_goal"
	}
	if strings.TrimSpace(row.Status) == "" {
		row.Status = "active"
	}
	if strings.TrimSpace(row.Owner) == "" {
		row.Owner = "operator"
	}
	if row.Priority <= 0 {
		row.Priority = 0.5
	}
	var dueVal any
	if strings.TrimSpace(row.DueAt) != "" {
		dueVal = strings.TrimSpace(row.DueAt)
	}
	_, err := r.q.ExecContext(ctx, `
INSERT INTO commitments (
    id, title, kind, status, owner, due_at, priority, verification_hint, source_ref, updated_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, CURRENT_TIMESTAMP)
ON CONFLICT(id) DO UPDATE SET
    title = excluded.title,
    kind = excluded.kind,
    status = excluded.status,
    owner = excluded.owner,
    due_at = excluded.due_at,
    priority = excluded.priority,
    verification_hint = excluded.verification_hint,
    source_ref = excluded.source_ref,
    updated_at = CURRENT_TIMESTAMP`,
		row.ID, strings.TrimSpace(row.Title), row.Kind, row.Status, row.Owner,
		dueVal, row.Priority, strings.TrimSpace(row.VerificationHint), strings.TrimSpace(row.SourceRef),
	)
	return err
}

// ActiveDue returns non-resolved, non-dismissed commitments eligible for
// proactive evaluation, ordered with overdue/blocked items first and then by priority.
func (r *AgencyCommitmentRepository) ActiveDue(ctx context.Context, limit int) ([]core.AgencyCommitmentRow, error) {
	if r == nil || r.q == nil {
		return nil, nil
	}
	if limit <= 0 {
		limit = 10
	}
	rows, err := r.q.QueryContext(ctx, `
SELECT id, title, kind, status, owner, COALESCE(due_at, ''), priority,
       COALESCE(verification_hint, ''), COALESCE(source_ref, ''),
       COALESCE(last_checked_at, ''), COALESCE(created_at, ''), COALESCE(updated_at, '')
FROM commitments
WHERE status IN ('active', 'waiting_on', 'blocked')
ORDER BY
  CASE WHEN due_at IS NOT NULL AND due_at <= datetime('now') THEN 0 ELSE 1 END,
  CASE status WHEN 'blocked' THEN 0 WHEN 'waiting_on' THEN 1 ELSE 2 END,
  priority DESC,
  updated_at DESC
LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var out []core.AgencyCommitmentRow
	for rows.Next() {
		var c core.AgencyCommitmentRow
		if err := rows.Scan(
			&c.ID, &c.Title, &c.Kind, &c.Status, &c.Owner, &c.DueAt, &c.Priority,
			&c.VerificationHint, &c.SourceRef, &c.LastCheckedAt, &c.CreatedAt, &c.UpdatedAt,
		); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// UpdateStatus transitions a commitment's status (e.g., to "resolved" or "dismissed").
func (r *AgencyCommitmentRepository) UpdateStatus(ctx context.Context, id, status string) error {
	if r == nil || r.q == nil {
		return fmt.Errorf("commitment repository not initialized")
	}
	_, err := r.q.ExecContext(ctx, `
UPDATE commitments SET status = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?`,
		strings.TrimSpace(status), strings.TrimSpace(id))
	return err
}

// MarkChecked records when a commitment was last evaluated.
func (r *AgencyCommitmentRepository) MarkChecked(ctx context.Context, id string, checkedAt time.Time) error {
	if r == nil || r.q == nil {
		return fmt.Errorf("commitment repository not initialized")
	}
	if checkedAt.IsZero() {
		checkedAt = time.Now().UTC()
	}
	_, err := r.q.ExecContext(ctx, `
UPDATE commitments SET last_checked_at = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?`,
		checkedAt.UTC().Format("2006-01-02 15:04:05"), strings.TrimSpace(id))
	return err
}

// RecordInitiativeEvent writes one RCA audit row for a proactive initiative decision.
func (r *AgencyCommitmentRepository) RecordInitiativeEvent(ctx context.Context, ev core.AgencyInitiativeEvent) error {
	if r == nil || r.q == nil {
		return fmt.Errorf("commitment repository not initialized")
	}
	if strings.TrimSpace(ev.ID) == "" {
		ev.ID = newCommitmentID()
	}
	if strings.TrimSpace(ev.BriefJSON) == "" {
		ev.BriefJSON = "{}"
	}
	_, err := r.q.ExecContext(ctx, `
INSERT INTO agency_initiative_events (
    id, trigger_source, commitment_id, action_class, brief_json,
    value_score, urgency_score, interruption_cost, net_score,
    channel, outcome, suppression_reason
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		ev.ID, ev.TriggerSource, ev.CommitmentID, ev.ActionClass, ev.BriefJSON,
		ev.ValueScore, ev.UrgencyScore, ev.InterruptionCost, ev.NetScore,
		ev.Channel, ev.Outcome, ev.SuppressionReason,
	)
	return err
}

// RecentOutcomes returns the most recent operator feedback outcomes
// ("acted", "dismissed", "ignored") for triggerSource, ordered oldest-first so
// callers can fold them chronologically through AdjustFeedbackMultiplier.
func (r *AgencyCommitmentRepository) RecentOutcomes(ctx context.Context, triggerSource string, limit int) ([]string, error) {
	if r == nil || r.q == nil {
		return nil, nil
	}
	if limit <= 0 {
		limit = 20
	}
	rows, err := r.q.QueryContext(ctx, `
SELECT outcome FROM (
    SELECT outcome, created_at, rowid
    FROM agency_initiative_events
    WHERE trigger_source = ?
      AND outcome IN ('acted', 'dismissed', 'ignored')
    ORDER BY created_at DESC, rowid DESC
    LIMIT ?
) ORDER BY created_at ASC, rowid ASC`, strings.TrimSpace(triggerSource), limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var out []string
	for rows.Next() {
		var outcome string
		if err := rows.Scan(&outcome); err != nil {
			return nil, err
		}
		out = append(out, outcome)
	}
	return out, rows.Err()
}

func newCommitmentID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return "cmt_" + hex.EncodeToString(b[:])
}
