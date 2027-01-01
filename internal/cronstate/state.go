package cronstate

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"roboticus/internal/core"
	"roboticus/internal/db"
)

var ErrNotFound = errors.New("cron job not found")
var ErrNoChanges = errors.New("no cron job changes")
var ErrInvalidJob = errors.New("invalid cron job")
var ErrInvalidDeliveryTarget = errors.New("invalid cron delivery target")

type DeliveryUpdate struct {
	Mode      *string
	Channel   *string
	Recipient *string
}

type JobCreate struct {
	Name              string
	Description       string
	ScheduleKind      string
	ScheduleExpr      string
	ScheduleEveryMs   *int64
	AgentID           string
	PayloadJSON       string
	DeliveryMode      string
	DeliveryChannel   string
	DeliveryRecipient string
	// ConfiguredAgentID is the agent the running instance is configured as
	// (core.Config.Agent.ID). Cron jobs run as the primary agent, so an
	// unregistered or sentinel "default" agent_id is normalized to it; when empty
	// (callers without config access, e.g. some tests) the agent_id is left as-is.
	ConfiguredAgentID string
	// CreatorAuthority is the authority of whoever is creating the job. Every run of the job is
	// capped at min(SelfGenerated, CreatorAuthority), so a job can never do more than its author
	// could. The zero value is core.AuthorityExternal, the lowest level: a caller that forgets to
	// set it creates a job that can do almost nothing, rather than one that runs at SelfGenerated.
	CreatorAuthority core.AuthorityLevel
	// RequiresFeature gates the job on an app-declared feature: while any required setting of it is
	// unset the worker does not run the job. Empty means no gate.
	RequiresFeature string
	// LateWindowMs, ActiveHours and Silent are the scheduler run policy (KOP-297). Zero values keep
	// the behaviour every job had before: catch up once, always active, every run delivers.
	LateWindowMs int64
	ActiveHours  string
	Silent       bool
}

type JobUpdate struct {
	Name              *string
	Description       *string
	ScheduleKind      *string
	ScheduleExpr      *string
	Enabled           *bool
	PayloadJSON       *string
	DeliveryMode      *string
	DeliveryChannel   *string
	DeliveryRecipient *string
	// Silent, when set, changes whether a run that finds nothing stays quiet (KOP-297 run policy).
	Silent *bool
	// UpdaterAuthority is the authority of whoever is changing the job. Any change lowers the
	// stored creator authority to min(stored, UpdaterAuthority), so rewriting an operator job's
	// payload cannot borrow the operator's authority. The zero value (External) fails safe.
	UpdaterAuthority core.AuthorityLevel
}

func ReadJobs(ctx context.Context, store *db.Store) (map[string]any, error) {
	return readJobs(ctx, store, true)
}

func ReadJobsStrict(ctx context.Context, store *db.Store) (map[string]any, error) {
	return readJobs(ctx, store, false)
}

func readJobs(ctx context.Context, store *db.Store, tolerateMissingSchema bool) (map[string]any, error) {
	if store == nil {
		return map[string]any{"jobs": []any{}}, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	rows, err := db.NewRouteQueries(store).ListCronJobs(ctx)
	if err != nil {
		if tolerateMissingSchema && isMissingSchemaError(err) {
			return map[string]any{"jobs": []any{}}, nil
		}
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	jobs := make([]any, 0)
	for rows.Next() {
		job, err := ScanJob(rows)
		if err != nil {
			return nil, err
		}
		jobs = append(jobs, job)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return map[string]any{"jobs": jobs}, nil
}

// ScanJob reads one cron_jobs row in the column order of the route queries ListCronJobs and
// GetCronJob, and returns the API shape. last_run_at and next_run_at are stored as epoch ms and
// go out as RFC3339 text, so the API shape does not change with the storage type.
func ScanJob(row interface{ Scan(dest ...any) error }) (map[string]any, error) {
	var id, name, scheduleKind, agentID, payloadJSON string
	var description, scheduleExpr, lastStatus *string
	var scheduleEveryMs, lastRunAt, nextRunAt *int64
	var enabled bool
	var deliveryMode, deliveryChannel, deliveryRecipient string
	if err := row.Scan(&id, &name, &description, &enabled, &scheduleKind, &scheduleExpr,
		&scheduleEveryMs, &agentID, &payloadJSON, &lastRunAt, &lastStatus, &nextRunAt,
		&deliveryMode, &deliveryChannel, &deliveryRecipient); err != nil {
		return nil, err
	}
	job := map[string]any{
		"id":                 id,
		"name":               name,
		"enabled":            enabled,
		"schedule_kind":      scheduleKind,
		"agent_id":           agentID,
		"payload":            payloadJSON,
		"payload_json":       payloadJSON,
		"delivery_mode":      deliveryMode,
		"delivery_channel":   deliveryChannel,
		"delivery_recipient": deliveryRecipient,
	}
	if description != nil {
		job["description"] = *description
	}
	if scheduleExpr != nil {
		job["schedule_expr"] = *scheduleExpr
	}
	if scheduleEveryMs != nil {
		job["schedule_every_ms"] = *scheduleEveryMs
	}
	if lastRunAt != nil {
		job["last_run_at"] = db.EpochMsText(lastRunAt)
	}
	if lastStatus != nil {
		job["last_status"] = *lastStatus
	}
	if nextRunAt != nil {
		job["next_run_at"] = db.EpochMsText(nextRunAt)
	}
	return job, nil
}

func ReadRuns(ctx context.Context, store db.Querier, limit int) (map[string]any, error) {
	return readRuns(ctx, store, limit, true)
}

func ReadRunsStrict(ctx context.Context, store db.Querier, limit int) (map[string]any, error) {
	return readRuns(ctx, store, limit, false)
}

func readRuns(ctx context.Context, store db.Querier, limit int, tolerateMissingSchema bool) (map[string]any, error) {
	if store == nil {
		return map[string]any{"runs": []any{}}, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if limit <= 0 {
		limit = 50
	}
	rows, err := db.NewRouteQueries(store).ListCronRuns(ctx, limit)
	if err != nil {
		if tolerateMissingSchema && isMissingSchemaError(err) {
			return map[string]any{"runs": []any{}}, nil
		}
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	runs := make([]any, 0)
	for rows.Next() {
		var id, jobID, status string
		var durationMs, createdAt *int64
		var errMsg, outputText, reason *string
		if err := rows.Scan(&id, &jobID, &status, &durationMs, &errMsg, &outputText, &createdAt, &reason); err != nil {
			return nil, err
		}
		run := map[string]any{
			"id":         id,
			"job_id":     jobID,
			"status":     status,
			"created_at": db.EpochMsText(createdAt),
		}
		if durationMs != nil {
			run["duration_ms"] = *durationMs
		}
		if errMsg != nil {
			run["error"] = *errMsg
		}
		if outputText != nil {
			run["output_text"] = *outputText
		}
		if reason != nil {
			run["reason"] = *reason
		}
		runs = append(runs, run)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return map[string]any{"runs": runs}, nil
}

func QueueJobNow(ctx context.Context, store db.Querier, idOrName string) (map[string]any, error) {
	if store == nil {
		return nil, errors.New("cron database unavailable")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	idOrName = strings.TrimSpace(idOrName)
	if idOrName == "" {
		return nil, fmt.Errorf("%w: id or name is required", ErrInvalidJob)
	}

	var id, name string
	if err := store.QueryRowContext(ctx,
		`SELECT id, name FROM cron_jobs WHERE enabled = 1 AND (id = ? OR name = ?) ORDER BY id LIMIT 1`,
		idOrName, idOrName).Scan(&id, &name); err != nil {
		return nil, ErrNotFound
	}

	now := time.Now()
	res, err := store.ExecContext(ctx,
		`UPDATE cron_jobs SET next_run_at = ?, retry_count = 0 WHERE id = ? AND enabled = 1`,
		db.EpochMs(now), id)
	if err != nil {
		return nil, err
	}
	affected, _ := res.RowsAffected()
	if affected == 0 {
		return nil, ErrNotFound
	}
	return map[string]any{
		"id":          id,
		"name":        name,
		"queued":      true,
		"next_run_at": now.UTC().Format(time.RFC3339),
		"note":        "job queued for immediate scheduler pickup; verify completion with cron history",
	}, nil
}

func RecoverJobs(ctx context.Context, store *db.Store) (map[string]any, error) {
	if store == nil {
		return nil, errors.New("cron database unavailable")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	now := time.Now()
	res, err := store.ExecContext(ctx,
		`UPDATE cron_jobs
		    SET enabled = 1,
		        consecutive_errors = 0,
		        last_error = NULL,
		        lease_holder = NULL,
		        lease_expires_at = NULL,
		        next_run_at = ?
		  WHERE enabled = 0
		     OR consecutive_errors > 0
		     OR last_status = 'error'
		     OR last_error IS NOT NULL
		     OR lease_holder IS NOT NULL`,
		db.EpochMs(now))
	if err != nil {
		return nil, err
	}
	affected, _ := res.RowsAffected()
	return map[string]any{
		"recovered":   affected,
		"next_run_at": now.UTC().Format(time.RFC3339),
		"note":        "matching paused or failed jobs were reset for scheduler pickup; verify completion with cron history",
	}, nil
}

func AuditUndeliverablePushJobs(ctx context.Context, store *db.Store) (map[string]any, error) {
	if store == nil {
		return map[string]any{"jobs": []any{}}, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	data, err := ReadJobs(ctx, store)
	if err != nil {
		return nil, err
	}
	rows, _ := data["jobs"].([]any)
	affected := make([]any, 0)
	for _, row := range rows {
		job, _ := row.(map[string]any)
		mode, _ := job["delivery_mode"].(string)
		channel, _ := job["delivery_channel"].(string)
		recipient, _ := job["delivery_recipient"].(string)
		if strings.TrimSpace(mode) == "" || strings.EqualFold(strings.TrimSpace(mode), "none") {
			continue
		}
		issue := undeliverablePushIssue(mode, channel, recipient)
		if issue == "" {
			continue
		}
		affected = append(affected, map[string]any{
			"id":                 job["id"],
			"name":               job["name"],
			"delivery_mode":      mode,
			"delivery_channel":   channel,
			"delivery_recipient": recipient,
			"issue":              issue,
		})
	}
	return map[string]any{"jobs": affected}, nil
}

func RepairJobDelivery(ctx context.Context, store *db.Store, id, mode, channel, recipient string) (map[string]any, error) {
	if store == nil {
		return nil, errors.New("cron database unavailable")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, ErrNotFound
	}
	mode = strings.TrimSpace(strings.ToLower(mode))
	channel = strings.TrimSpace(channel)
	recipient = strings.TrimSpace(recipient)
	switch mode {
	case "", "none", "disable":
		if err := db.NewCronRepository(store).UpdateJob(ctx, id,
			[]string{"delivery_mode = ?", "delivery_channel = ?", "delivery_recipient = ?"},
			[]any{"none", "", ""}); err != nil {
			return nil, err
		}
		return map[string]any{"id": id, "delivery_mode": "none", "delivery_channel": "", "delivery_recipient": "", "status": "repaired"}, nil
	case "push":
		if issue := undeliverablePushIssue(mode, channel, recipient); issue != "" {
			return nil, fmt.Errorf("invalid push delivery target: %s", issue)
		}
		if err := db.NewCronRepository(store).UpdateJob(ctx, id,
			[]string{"delivery_mode = ?", "delivery_channel = ?", "delivery_recipient = ?"},
			[]any{"push", channel, recipient}); err != nil {
			return nil, err
		}
		return map[string]any{"id": id, "delivery_mode": "push", "delivery_channel": channel, "delivery_recipient": recipient, "status": "repaired"}, nil
	default:
		return nil, fmt.Errorf("unsupported delivery mode %q; use push or none", mode)
	}
}

func isMissingSchemaError(err error) bool {
	return db.IsMissingRelation(err)
}
