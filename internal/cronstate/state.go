package cronstate

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"roboticus/internal/db"
	scheduler "roboticus/internal/schedule"
)

var ErrNotFound = errors.New("cron job not found")
var ErrNoChanges = errors.New("no cron job changes")
var ErrInvalidJob = errors.New("invalid cron job")
var ErrInvalidDeliveryTarget = errors.New("invalid cron delivery target")

type DeliveryAuditJob struct {
	ID                string `json:"id"`
	Name              string `json:"name"`
	DeliveryMode      string `json:"delivery_mode"`
	DeliveryChannel   string `json:"delivery_channel"`
	DeliveryRecipient string `json:"delivery_recipient"`
	Issue             string `json:"issue"`
}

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
		var id, name, scheduleKind, agentID, payloadJSON string
		var description, scheduleExpr, lastRunAt, lastStatus, nextRunAt *string
		var scheduleEveryMs *int64
		var enabled bool
		var deliveryMode, deliveryChannel, deliveryRecipient string
		if err := rows.Scan(&id, &name, &description, &enabled, &scheduleKind, &scheduleExpr,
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
			job["last_run_at"] = *lastRunAt
		}
		if lastStatus != nil {
			job["last_status"] = *lastStatus
		}
		if nextRunAt != nil {
			job["next_run_at"] = *nextRunAt
		}
		jobs = append(jobs, job)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return map[string]any{"jobs": jobs}, nil
}

func ReadRuns(ctx context.Context, store *db.Store, limit int) (map[string]any, error) {
	return readRuns(ctx, store, limit, true)
}

func ReadRunsStrict(ctx context.Context, store *db.Store, limit int) (map[string]any, error) {
	return readRuns(ctx, store, limit, false)
}

func readRuns(ctx context.Context, store *db.Store, limit int, tolerateMissingSchema bool) (map[string]any, error) {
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
		var id, jobID, status, createdAt string
		var durationMs *int64
		var errMsg, outputText *string
		if err := rows.Scan(&id, &jobID, &status, &durationMs, &errMsg, &outputText, &createdAt); err != nil {
			return nil, err
		}
		run := map[string]any{
			"id":         id,
			"job_id":     jobID,
			"status":     status,
			"created_at": createdAt,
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
		runs = append(runs, run)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return map[string]any{"runs": runs}, nil
}

func QueueJobNow(ctx context.Context, store *db.Store, idOrName string) (map[string]any, error) {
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

	now := time.Now().UTC().Format(time.RFC3339)
	res, err := store.ExecContext(ctx,
		`UPDATE cron_jobs SET next_run_at = ?, retry_count = 0 WHERE id = ? AND enabled = 1`,
		now, id)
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
		"next_run_at": now,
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
	now := time.Now().UTC().Format(time.RFC3339)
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
		now)
	if err != nil {
		return nil, err
	}
	affected, _ := res.RowsAffected()
	return map[string]any{
		"recovered":   affected,
		"next_run_at": now,
		"note":        "matching paused or failed jobs were reset for scheduler pickup; verify completion with cron history",
	}, nil
}

func CreateJob(ctx context.Context, store *db.Store, name, expr string) (map[string]any, error) {
	if store == nil {
		return nil, errors.New("cron database unavailable")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	name = strings.TrimSpace(name)
	expr = strings.TrimSpace(expr)
	if name == "" {
		return nil, errors.New("cron job name is required")
	}
	if !scheduler.IsValidCronExpression(expr) {
		return nil, errors.New("invalid cron expression")
	}
	id := db.NewID()
	if err := db.NewCronRepository(store).CreateJob(ctx, id, name, "", "cron", expr, nil, "default", "{}", "none", "", ""); err != nil {
		return nil, err
	}
	return map[string]any{
		"id":            id,
		"name":          name,
		"schedule_kind": "cron",
		"schedule_expr": expr,
		"agent_id":      "default",
		"payload_json":  "{}",
	}, nil
}

func CreateJobRecord(ctx context.Context, store *db.Store, input JobCreate) (string, error) {
	if store == nil {
		return "", errors.New("cron database unavailable")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if strings.TrimSpace(input.Name) == "" || strings.TrimSpace(input.ScheduleKind) == "" {
		return "", fmt.Errorf("%w: name and schedule_kind are required", ErrInvalidJob)
	}
	if strings.TrimSpace(input.AgentID) == "" {
		input.AgentID = "default"
	}
	if strings.TrimSpace(input.PayloadJSON) == "" {
		input.PayloadJSON = "{}"
	}
	if strings.TrimSpace(input.DeliveryMode) == "" {
		input.DeliveryMode = "none"
	}
	if issue := ValidateDeliveryTarget(input.DeliveryMode, input.DeliveryChannel, input.DeliveryRecipient); issue != "" {
		return "", fmt.Errorf("%w: %s", ErrInvalidDeliveryTarget, issue)
	}
	id := db.NewID()
	if err := db.NewCronRepository(store).CreateJob(ctx, id,
		input.Name,
		input.Description,
		input.ScheduleKind,
		input.ScheduleExpr,
		input.ScheduleEveryMs,
		input.AgentID,
		input.PayloadJSON,
		input.DeliveryMode,
		input.DeliveryChannel,
		input.DeliveryRecipient,
	); err != nil {
		return "", err
	}
	return id, nil
}

func UpdateJobRecord(ctx context.Context, store *db.Store, id string, input JobUpdate) error {
	if store == nil {
		return errors.New("cron database unavailable")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	var setClauses []string
	var args []any
	if input.Name != nil {
		setClauses = append(setClauses, "name = ?")
		args = append(args, *input.Name)
	}
	if input.Description != nil {
		setClauses = append(setClauses, "description = ?")
		args = append(args, *input.Description)
	}
	if input.ScheduleKind != nil {
		setClauses = append(setClauses, "schedule_kind = ?")
		args = append(args, *input.ScheduleKind)
	}
	if input.ScheduleExpr != nil {
		setClauses = append(setClauses, "schedule_expr = ?")
		args = append(args, *input.ScheduleExpr)
	}
	if input.Enabled != nil {
		setClauses = append(setClauses, "enabled = ?")
		args = append(args, *input.Enabled)
	}
	if input.PayloadJSON != nil {
		setClauses = append(setClauses, "payload_json = ?")
		args = append(args, *input.PayloadJSON)
	}
	if input.DeliveryMode != nil || input.DeliveryChannel != nil || input.DeliveryRecipient != nil {
		if err := ValidateJobDeliveryUpdate(ctx, store, id, DeliveryUpdate{
			Mode:      input.DeliveryMode,
			Channel:   input.DeliveryChannel,
			Recipient: input.DeliveryRecipient,
		}); err != nil {
			return err
		}
	}
	if input.DeliveryMode != nil {
		setClauses = append(setClauses, "delivery_mode = ?")
		args = append(args, *input.DeliveryMode)
	}
	if input.DeliveryChannel != nil {
		setClauses = append(setClauses, "delivery_channel = ?")
		args = append(args, *input.DeliveryChannel)
	}
	if input.DeliveryRecipient != nil {
		setClauses = append(setClauses, "delivery_recipient = ?")
		args = append(args, *input.DeliveryRecipient)
	}
	if len(setClauses) == 0 {
		return ErrNoChanges
	}
	return db.NewCronRepository(store).UpdateJob(ctx, strings.TrimSpace(id), setClauses, args)
}

func DeleteJob(ctx context.Context, store *db.Store, id string) error {
	if store == nil {
		return ErrNotFound
	}
	if ctx == nil {
		ctx = context.Background()
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return ErrNotFound
	}
	deleted, err := db.NewCronRepository(store).DeleteJob(ctx, id)
	if err != nil {
		return err
	}
	if deleted == 0 {
		return ErrNotFound
	}
	return nil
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

func ValidateDeliveryTarget(mode, channel, recipient string) string {
	mode = strings.TrimSpace(strings.ToLower(mode))
	channel = strings.TrimSpace(channel)
	recipient = strings.TrimSpace(recipient)
	if mode == "" || mode == "none" {
		return ""
	}
	if mode != "push" {
		return "unsupported delivery_mode; use push or none"
	}
	return undeliverablePushIssue(mode, channel, recipient)
}

func ValidateJobDeliveryUpdate(ctx context.Context, store *db.Store, id string, update DeliveryUpdate) error {
	if store == nil {
		return errors.New("cron database unavailable")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	var mode, channel, recipient string
	if err := store.QueryRowContext(ctx,
		`SELECT COALESCE(delivery_mode, 'none'), COALESCE(delivery_channel, ''), COALESCE(delivery_recipient, '')
		   FROM cron_jobs WHERE id = ?`, strings.TrimSpace(id)).Scan(&mode, &channel, &recipient); err != nil {
		return err
	}
	if update.Mode != nil {
		mode = *update.Mode
	}
	if update.Channel != nil {
		channel = *update.Channel
	}
	if update.Recipient != nil {
		recipient = *update.Recipient
	}
	if issue := ValidateDeliveryTarget(mode, channel, recipient); issue != "" {
		return fmt.Errorf("%w: %s", ErrInvalidDeliveryTarget, issue)
	}
	return nil
}

func undeliverablePushIssue(mode, channel, recipient string) string {
	if strings.EqualFold(strings.TrimSpace(mode), "none") || strings.TrimSpace(mode) == "" {
		return ""
	}
	if strings.TrimSpace(channel) == "" {
		return "missing delivery_channel"
	}
	if strings.EqualFold(strings.TrimSpace(channel), "api") {
		return "delivery_channel=api is not an outbound push channel"
	}
	if strings.TrimSpace(recipient) == "" {
		return "missing delivery_recipient"
	}
	return ""
}

func isMissingSchemaError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "no such table") || strings.Contains(msg, "no such column")
}
