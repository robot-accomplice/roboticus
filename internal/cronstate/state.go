package cronstate

import (
	"context"
	"errors"
	"strings"

	"roboticus/internal/db"
	scheduler "roboticus/internal/schedule"
)

var ErrNotFound = errors.New("cron job not found")

func ReadJobs(ctx context.Context, store *db.Store) (map[string]any, error) {
	if store == nil {
		return map[string]any{"jobs": []any{}}, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	rows, err := db.NewRouteQueries(store).ListCronJobs(ctx)
	if err != nil {
		if isMissingSchemaError(err) {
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
		var deliveryMode, deliveryChannel string
		if err := rows.Scan(&id, &name, &description, &enabled, &scheduleKind, &scheduleExpr,
			&scheduleEveryMs, &agentID, &payloadJSON, &lastRunAt, &lastStatus, &nextRunAt,
			&deliveryMode, &deliveryChannel); err != nil {
			return nil, err
		}
		job := map[string]any{
			"id":               id,
			"name":             name,
			"enabled":          enabled,
			"schedule_kind":    scheduleKind,
			"agent_id":         agentID,
			"payload":          payloadJSON,
			"delivery_mode":    deliveryMode,
			"delivery_channel": deliveryChannel,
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
		if isMissingSchemaError(err) {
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
	if err := db.NewCronRepository(store).CreateJob(ctx, id, name, "", "cron", expr, nil, "default", "{}", "none", ""); err != nil {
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

func isMissingSchemaError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "no such table") || strings.Contains(msg, "no such column")
}
