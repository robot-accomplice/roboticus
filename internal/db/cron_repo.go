package db

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/rs/zerolog/log"
)

// validateCronJobPayload rejects payloads that would create an inert job — one
// whose action is "noop" and therefore never performs work. Such a job runs on
// schedule but does nothing and silently produces no output (the v1.0.x
// security-job defect, where richly described jobs were created with
// action:"noop" and never generated a report). Callers must specify a real
// task action.
func validateCronJobPayload(payloadJSON string) error {
	trimmed := strings.TrimSpace(payloadJSON)
	if trimmed == "" {
		return nil
	}
	var p struct {
		Action string `json:"action"`
	}
	if err := json.Unmarshal([]byte(trimmed), &p); err != nil {
		// JSON shape is validated elsewhere; the inert-action guard only acts on
		// a well-formed payload that explicitly declares a no-op action.
		return nil
	}
	if strings.EqualFold(strings.TrimSpace(p.Action), "noop") {
		return fmt.Errorf("cron job payload action %q performs no work; specify a real task action so the job is not inert", "noop")
	}
	return nil
}

// CronRepository handles cron job persistence.
type CronRepository struct {
	q Querier
}

// NewCronRepository creates a cron repository.
func NewCronRepository(q Querier) *CronRepository {
	return &CronRepository{q: q}
}

// CreateJob inserts a new cron job.
func (r *CronRepository) CreateJob(ctx context.Context, id, name, description, kind, expr string, intervalMs any, agentID, payloadJSON, deliveryMode, deliveryChannel, deliveryRecipient string) error {
	if err := validateCronJobPayload(payloadJSON); err != nil {
		return err
	}
	_, err := r.q.ExecContext(ctx,
		`INSERT INTO cron_jobs (id, name, description, schedule_kind, schedule_expr, schedule_every_ms, agent_id, payload_json, delivery_mode, delivery_channel, delivery_recipient)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, name, description, kind, expr, intervalMs, agentID, payloadJSON, deliveryMode, deliveryChannel, deliveryRecipient)
	return err
}

// UpdateJob updates cron job fields dynamically.
func (r *CronRepository) UpdateJob(ctx context.Context, id string, setClauses []string, args []any) error {
	if len(setClauses) == 0 {
		return nil
	}
	query := "UPDATE cron_jobs SET " + strings.Join(setClauses, ", ") + " WHERE id = ?"
	args = append(args, id)
	_, err := r.q.ExecContext(ctx, query, args...)
	return err
}

// TryAcquireLease attempts to acquire the execution lease for a cron job.
// Returns true if the lease was acquired (rows affected > 0).
// The lease is granted only when no other holder owns it or the existing lease has expired.
func (r *CronRepository) TryAcquireLease(ctx context.Context, jobID, holderID string) (bool, error) {
	res, err := r.q.ExecContext(ctx,
		`UPDATE cron_jobs SET lease_holder = ?, lease_expires_at = datetime('now', '+60 seconds')
		 WHERE id = ? AND (lease_holder IS NULL OR lease_expires_at < datetime('now'))`,
		holderID, jobID)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

// ReleaseLease releases the execution lease for a cron job, but only if the
// caller is the current holder.
func (r *CronRepository) ReleaseLease(ctx context.Context, jobID, holderID string) error {
	_, err := r.q.ExecContext(ctx,
		`UPDATE cron_jobs SET lease_holder = NULL, lease_expires_at = NULL
		 WHERE id = ? AND lease_holder = ?`,
		jobID, holderID)
	return err
}

// DeleteJob removes a cron job and its run history.
func (r *CronRepository) DeleteJob(ctx context.Context, id string) (int64, error) {
	// Best-effort: run history is secondary to the job itself.
	if _, err := r.q.ExecContext(ctx, `DELETE FROM cron_runs WHERE job_id = ?`, id); err != nil {
		log.Warn().Err(err).Str("job_id", id).Msg("cron: failed to delete run history")
	}
	res, err := r.q.ExecContext(ctx, `DELETE FROM cron_jobs WHERE id = ?`, id)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
