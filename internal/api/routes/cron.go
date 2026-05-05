package routes

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/go-chi/chi/v5"

	"roboticus/internal/cronstate"
	"roboticus/internal/db"
)

// ListCronJobs returns all cron jobs.
func ListCronJobs(store *db.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		rows, err := db.NewRouteQueries(store).ListCronJobs(r.Context())
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to query cron jobs")
			return
		}
		defer func() { _ = rows.Close() }()

		var jobs []map[string]any
		for rows.Next() {
			var id, name, scheduleKind, agentID, payloadJSON string
			var description, scheduleExpr, lastRunAt, lastStatus, nextRunAt *string
			var scheduleEveryMs *int64
			var enabled bool
			var deliveryMode, deliveryChannel, deliveryRecipient string
			if err := rows.Scan(&id, &name, &description, &enabled, &scheduleKind, &scheduleExpr,
				&scheduleEveryMs, &agentID, &payloadJSON, &lastRunAt, &lastStatus, &nextRunAt,
				&deliveryMode, &deliveryChannel, &deliveryRecipient); err != nil {
				writeError(w, http.StatusInternalServerError, "failed to read cron job row")
				return
			}
			j := map[string]any{
				"id":                 id,
				"name":               name,
				"enabled":            enabled,
				"schedule_kind":      scheduleKind,
				"agent_id":           agentID,
				"payload":            payloadJSON,
				"delivery_mode":      deliveryMode,
				"delivery_channel":   deliveryChannel,
				"delivery_recipient": deliveryRecipient,
			}
			if description != nil {
				j["description"] = *description
			}
			if scheduleExpr != nil {
				j["schedule_expr"] = *scheduleExpr
			}
			if scheduleEveryMs != nil {
				j["schedule_every_ms"] = *scheduleEveryMs
			}
			if lastRunAt != nil {
				j["last_run_at"] = *lastRunAt
			}
			if lastStatus != nil {
				j["last_status"] = *lastStatus
			}
			if nextRunAt != nil {
				j["next_run_at"] = *nextRunAt
			}
			jobs = append(jobs, j)
		}
		if jobs == nil {
			jobs = []map[string]any{}
		}
		writeJSON(w, http.StatusOK, map[string]any{"jobs": jobs})
	}
}

// CreateCronJob creates a new cron job.
func CreateCronJob(store *db.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Name              string `json:"name"`
			Description       string `json:"description"`
			ScheduleKind      string `json:"schedule_kind"`
			ScheduleExpr      string `json:"schedule_expr"`
			ScheduleEveryMs   *int64 `json:"schedule_every_ms"`
			AgentID           string `json:"agent_id"`
			PayloadJSON       string `json:"payload_json"`
			DeliveryMode      string `json:"delivery_mode"`
			DeliveryChannel   string `json:"delivery_channel"`
			DeliveryRecipient string `json:"delivery_recipient"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid JSON body")
			return
		}
		id, err := cronstate.CreateJobRecord(r.Context(), store, cronstate.JobCreate{
			Name:              req.Name,
			Description:       req.Description,
			ScheduleKind:      req.ScheduleKind,
			ScheduleExpr:      req.ScheduleExpr,
			ScheduleEveryMs:   req.ScheduleEveryMs,
			AgentID:           req.AgentID,
			PayloadJSON:       req.PayloadJSON,
			DeliveryMode:      req.DeliveryMode,
			DeliveryChannel:   req.DeliveryChannel,
			DeliveryRecipient: req.DeliveryRecipient,
		})
		if err != nil {
			writeCronStateError(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, map[string]string{"id": id, "job_id": id})
	}
}

// ListCronRuns returns recent cron run history.
func ListCronRuns(store *db.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		rows, err := db.NewRouteQueries(store).ListCronRuns(r.Context(), 50)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to query cron runs")
			return
		}
		defer func() { _ = rows.Close() }()

		var runs []map[string]any
		for rows.Next() {
			var id, jobID, status, createdAt string
			var durationMs *int64
			var errMsg, outputText *string
			if err := rows.Scan(&id, &jobID, &status, &durationMs, &errMsg, &outputText, &createdAt); err != nil {
				writeError(w, http.StatusInternalServerError, "failed to read cron run row")
				return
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
		if runs == nil {
			runs = []map[string]any{}
		}
		writeJSON(w, http.StatusOK, map[string]any{"runs": runs})
	}
}

// GetCronJob returns a single cron job.
func GetCronJob(store *db.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := chi.URLParam(r, "id")
		row := db.NewRouteQueries(store).GetCronJob(r.Context(), id)

		var name, scheduleKind, agentID, payloadJSON string
		var description, scheduleExpr, lastRunAt, lastStatus, nextRunAt *string
		var scheduleEveryMs *int64
		var enabled bool
		var deliveryMode, deliveryChannel, deliveryRecipient string
		if err := row.Scan(&id, &name, &description, &enabled, &scheduleKind, &scheduleExpr,
			&scheduleEveryMs, &agentID, &payloadJSON, &lastRunAt, &lastStatus, &nextRunAt,
			&deliveryMode, &deliveryChannel, &deliveryRecipient); err != nil {
			writeError(w, http.StatusNotFound, "cron job not found")
			return
		}
		j := map[string]any{
			"id": id, "name": name, "enabled": enabled,
			"schedule_kind": scheduleKind, "agent_id": agentID, "payload": payloadJSON,
			"delivery_mode": deliveryMode, "delivery_channel": deliveryChannel, "delivery_recipient": deliveryRecipient,
		}
		if description != nil {
			j["description"] = *description
		}
		if scheduleExpr != nil {
			j["schedule_expr"] = *scheduleExpr
		}
		if scheduleEveryMs != nil {
			j["schedule_every_ms"] = *scheduleEveryMs
		}
		if lastRunAt != nil {
			j["last_run_at"] = *lastRunAt
		}
		if lastStatus != nil {
			j["last_status"] = *lastStatus
		}
		if nextRunAt != nil {
			j["next_run_at"] = *nextRunAt
		}
		writeJSON(w, http.StatusOK, j)
	}
}

// UpdateCronJob updates a cron job atomically. All field updates happen in a
// single transaction — on any failure, all changes are rolled back.
func UpdateCronJob(store *db.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := chi.URLParam(r, "id")
		var req struct {
			Name              *string `json:"name"`
			Description       *string `json:"description"`
			ScheduleKind      *string `json:"schedule_kind"`
			ScheduleExpr      *string `json:"schedule_expr"`
			Enabled           *bool   `json:"enabled"`
			PayloadJSON       *string `json:"payload_json"`
			DeliveryMode      *string `json:"delivery_mode"`
			DeliveryChannel   *string `json:"delivery_channel"`
			DeliveryRecipient *string `json:"delivery_recipient"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid JSON body")
			return
		}

		err := cronstate.UpdateJobRecord(r.Context(), store, id, cronstate.JobUpdate{
			Name:              req.Name,
			Description:       req.Description,
			ScheduleKind:      req.ScheduleKind,
			ScheduleExpr:      req.ScheduleExpr,
			Enabled:           req.Enabled,
			PayloadJSON:       req.PayloadJSON,
			DeliveryMode:      req.DeliveryMode,
			DeliveryChannel:   req.DeliveryChannel,
			DeliveryRecipient: req.DeliveryRecipient,
		})
		if errors.Is(err, cronstate.ErrNoChanges) {
			writeJSON(w, http.StatusOK, map[string]string{"status": "no changes"})
			return
		}
		if err != nil {
			writeCronStateError(w, err)
			return
		}

		writeJSON(w, http.StatusOK, map[string]string{"status": "updated"})
	}
}

func writeCronStateError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, sql.ErrNoRows), errors.Is(err, cronstate.ErrNotFound):
		writeError(w, http.StatusNotFound, "cron job not found")
	case errors.Is(err, cronstate.ErrInvalidJob), errors.Is(err, cronstate.ErrInvalidDeliveryTarget):
		writeError(w, http.StatusBadRequest, err.Error())
	default:
		writeError(w, http.StatusInternalServerError, err.Error())
	}
}

// DeleteCronJob deletes a cron job through the cron state command path.
func DeleteCronJob(store *db.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := chi.URLParam(r, "id")
		if err := cronstate.DeleteJob(r.Context(), store, id); err != nil {
			writeCronStateError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
	}
}
