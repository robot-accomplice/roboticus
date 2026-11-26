package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/rs/zerolog/log"

	"kopos/internal/core"
)

// payloadGeneratesOutput reports whether a cron payload instructs the agent to
// produce user-facing output. A cron job runs its payload through the agent
// pipeline; a non-empty "task" is the freeform instruction that yields
// deliverable content (the daemon enqueues outcome.Content for delivery). A
// payload with no task is a side-effect-only job that produces nothing to send.
func payloadGeneratesOutput(p cronPayloadShape) bool {
	return strings.TrimSpace(p.Task) != ""
}

type cronPayloadShape struct {
	Action string `json:"action"`
	Task   string `json:"task"`
}

// validateCronJobWriteInput enforces creation-time invariants on the cron-job
// write path so malformed jobs cannot be persisted (the production
// missing-reports defect: briefing jobs carrying delivery_mode='none' and/or an
// inert action:"noop" silently produced output that reached no channel). It
// rejects, rather than silently repairing, because this seam has no ambient
// delivery channel to default to — the agent-tool create path supplies the
// session channel before it reaches the store, so a reject here only fires on a
// genuinely under-specified job.
//
//   - Rule 1: an output-generating job (non-empty task) must declare a delivery
//     target; delivery_mode "none"/"" would drop its report on the floor.
//   - Rule 2: a noop action on such a job is forbidden — it runs on schedule but
//     performs no work and produces no report.
//
// ErrInvalidCronJob marks a creation-time cron-job validation failure (a no-op
// action on an output-generating job). It is a CLIENT error: callers map it to
// 400, not 500.
var ErrInvalidCronJob = errors.New("invalid cron job")

// validateCronJobWriteInput enforces the surface-INDEPENDENT cron invariant that
// holds for every write path: an output-generating job may not carry a no-op
// action (it would run forever producing nothing — the recorded production
// briefing-job defect). The delivery-channel requirement is surface-CONDITIONAL
// (an explicit operator schedule must name a delivery target, but an agent
// creating a recurring task conversationally need not — a side-effect task like
// "record tick" has no report to deliver), so it lives in
// cronstate.CreateJobRecord gated on JobCreate.RequireDelivery, not here.
func validateCronJobWriteInput(payloadJSON string) error {
	trimmed := strings.TrimSpace(payloadJSON)
	if trimmed == "" {
		return nil
	}
	var p cronPayloadShape
	if err := json.Unmarshal([]byte(trimmed), &p); err != nil {
		// JSON shape is validated elsewhere; the shape guard only acts on a
		// well-formed payload that explicitly declares its action/task.
		return nil
	}
	if payloadGeneratesOutput(p) && strings.EqualFold(strings.TrimSpace(p.Action), "noop") {
		return fmt.Errorf("%w: payload action %q performs no work; specify a real task action so the briefing job is not inert", ErrInvalidCronJob, "noop")
	}
	return nil
}

// CronPayloadGeneratesOutput reports whether a cron payload's task instructs the
// agent to produce output (a non-empty task). Exported so the cronstate layer can
// apply the surface-conditional delivery requirement (the operator-facing surfaces
// require a delivery channel for an output-generating job; agent/pipeline creation
// does not).
func CronPayloadGeneratesOutput(payloadJSON string) bool {
	var p cronPayloadShape
	if err := json.Unmarshal([]byte(strings.TrimSpace(payloadJSON)), &p); err != nil {
		return false
	}
	return payloadGeneratesOutput(p)
}

// CronRepository handles cron job persistence.
// DefaultCronLeaseDuration is how long a cron execution lease holds when the
// caller does not set its own duration.
const DefaultCronLeaseDuration = 60 * time.Second

type CronRepository struct {
	q Querier
}

// NewCronRepository creates a cron repository.
func NewCronRepository(q Querier) *CronRepository {
	return &CronRepository{q: q}
}

// FindEquivalentJob returns the id of an existing job with the same natural key
// (name + schedule kind/expr + agent), and found=false when none exists. It is
// the basis for idempotent creation: re-POSTing the same job returns the
// existing one instead of creating a duplicate (the runaway a non-idempotent
// POST allowed).
func (r *CronRepository) FindEquivalentJob(ctx context.Context, name, kind, expr, agentID string) (string, bool, error) {
	var id string
	err := r.q.QueryRowContext(ctx,
		`SELECT id FROM cron_jobs
		  WHERE name = ? AND schedule_kind = ? AND COALESCE(schedule_expr, '') = ? AND agent_id = ?
		  LIMIT 1`,
		name, kind, expr, agentID,
	).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return id, true, nil
}

// CreateJob inserts a new cron job. creatorAuthority is the authority of whoever is creating it;
// every run of the job is capped at that level (see CronCreatorAuthorityFromColumn).
func (r *CronRepository) CreateJob(ctx context.Context, id, name, description, kind, expr string, intervalMs any, agentID, payloadJSON, deliveryMode, deliveryChannel, deliveryRecipient string, creatorAuthority core.AuthorityLevel) error {
	return r.CreateJobRequiringFeature(ctx, id, name, description, kind, expr, intervalMs, agentID, payloadJSON, deliveryMode, deliveryChannel, deliveryRecipient, creatorAuthority, "", CronRunPolicy{})
}

// CreateJobRequiringFeature is CreateJob plus the feature gate: while any required setting of
// requiresFeature is unset the worker does not run the job. Empty means no gate. It is one INSERT,
// so a job is never stored without the gate it was created with.
func (r *CronRepository) CreateJobRequiringFeature(ctx context.Context, id, name, description, kind, expr string, intervalMs any, agentID, payloadJSON, deliveryMode, deliveryChannel, deliveryRecipient string, creatorAuthority core.AuthorityLevel, requiresFeature string, policy CronRunPolicy) error {
	if err := validateCronJobWriteInput(payloadJSON); err != nil {
		return err
	}
	_, err := r.q.ExecContext(ctx,
		`INSERT INTO cron_jobs (id, name, description, schedule_kind, schedule_expr, schedule_every_ms, agent_id, payload_json, delivery_mode, delivery_channel, delivery_recipient, creator_authority, requires_feature, late_window_ms, active_hours, silent)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, name, description, kind, expr, intervalMs, agentID, payloadJSON, deliveryMode, deliveryChannel, deliveryRecipient, cronAuthorityColumnValue(creatorAuthority), nullIfEmpty(requiresFeature),
		policy.lateWindowColumn(), nullIfEmpty(policy.ActiveHours), policy.Silent)
	return err
}

// CronRunPolicy is the scheduler run policy stored with a job (KOP-297). The zero value is the
// behaviour every job had before: no late window, always active, not silent. The caller validates it.
type CronRunPolicy struct {
	LateWindowMs int64
	ActiveHours  string
	Silent       bool
}

func (p CronRunPolicy) lateWindowColumn() any {
	if p.LateWindowMs <= 0 {
		return nil
	}
	return p.LateWindowMs
}

// CreatorAuthority reads a job's stored creator authority, decoded as a run would decode it.
func (r *CronRepository) CreatorAuthority(ctx context.Context, id string) (core.AuthorityLevel, error) {
	var stored *string
	if err := r.q.QueryRowContext(ctx, `SELECT creator_authority FROM cron_jobs WHERE id = ?`, id).Scan(&stored); err != nil {
		return core.AuthorityExternal, err
	}
	return CronCreatorAuthorityFromColumn(stored), nil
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
	now := time.Now()
	res, err := r.q.ExecContext(ctx,
		`UPDATE cron_jobs SET lease_holder = ?, lease_expires_at = ?
		 WHERE id = ? AND (lease_holder IS NULL OR lease_expires_at < ?)`,
		holderID, EpochMs(now.Add(DefaultCronLeaseDuration)), jobID, EpochMs(now))
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

// ClearExpiredCronLeases frees every cron lease that expired before now. It is the
// one expired-lease sweep: the maintenance loop and the database maintenance prune
// both call it. It takes only an ExecContext, so callers with a narrow store
// interface can use it.
func ClearExpiredCronLeases(ctx context.Context, ex interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}, now time.Time) (int64, error) {
	res, err := ex.ExecContext(ctx,
		`UPDATE cron_jobs SET lease_holder = NULL, lease_expires_at = NULL
		 WHERE lease_expires_at IS NOT NULL AND lease_expires_at < ?`,
		EpochMs(now))
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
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
