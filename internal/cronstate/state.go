package cronstate

import (
	"context"
	"strings"

	"roboticus/internal/db"
)

func ReadJobs(ctx context.Context, store *db.Store) (map[string]any, error) {
	if store == nil {
		return map[string]any{"jobs": []map[string]any{}}, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	rows, err := db.NewRouteQueries(store).ListCronJobs(ctx)
	if err != nil {
		if isMissingSchemaError(err) {
			return map[string]any{"jobs": []map[string]any{}}, nil
		}
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	jobs := make([]map[string]any, 0)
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
		return map[string]any{"runs": []map[string]any{}}, nil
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
			return map[string]any{"runs": []map[string]any{}}, nil
		}
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	runs := make([]map[string]any, 0)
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

func isMissingSchemaError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "no such table") || strings.Contains(msg, "no such column")
}
