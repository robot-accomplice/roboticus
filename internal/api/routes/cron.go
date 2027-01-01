package routes

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/go-chi/chi/v5"

	"roboticus/internal/core"
	"roboticus/internal/cronstate"
	"roboticus/internal/db"
	"roboticus/internal/schedule"
)

// ListCronJobs returns all cron jobs.
func ListCronJobs(store *db.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		payload, err := cronstate.ReadJobsStrict(r.Context(), store)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to query cron jobs")
			return
		}
		writeJSON(w, http.StatusOK, payload)
	}
}

// CreateCronJob creates a new cron job. apiAuthority is what an HTTP API caller is worth
// (security.api_authority, default Peer); the job records it, so its runs can do no more than
// the caller who wrote it.
func CreateCronJob(store *db.Store, configuredAgentID string, apiAuthority core.AuthorityLevel, gate schedule.FeatureGate) http.HandlerFunc {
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
			RequiresFeature   string `json:"requires_feature"`
			LateWindowMs      int64  `json:"late_window_ms"`
			ActiveHours       string `json:"active_hours"`
			Silent            bool   `json:"silent"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid JSON body")
			return
		}
		if err := CheckCronFeatureDeclared(r.Context(), gate, req.RequiresFeature); err != nil {
			writeCronStateError(w, err)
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
			RequiresFeature:   req.RequiresFeature,
			ConfiguredAgentID: configuredAgentID,
			LateWindowMs:      req.LateWindowMs,
			ActiveHours:       req.ActiveHours,
			Silent:            req.Silent,
			CreatorAuthority:  apiAuthority,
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
		payload, err := cronstate.ReadRunsStrict(r.Context(), db.QuerierOrNil(store), 50)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to query cron runs")
			return
		}
		writeJSON(w, http.StatusOK, payload)
	}
}

// GetCronJob returns a single cron job.
func GetCronJob(store *db.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := chi.URLParam(r, "id")
		row := db.NewRouteQueries(store).GetCronJob(r.Context(), id)

		j, err := cronstate.ScanJob(row)
		if err != nil {
			writeError(w, http.StatusNotFound, "cron job not found")
			return
		}
		writeJSON(w, http.StatusOK, j)
	}
}

// UpdateCronJob updates a cron job atomically. All field updates happen in a
// single transaction — on any failure, all changes are rolled back. Any change lowers the job's
// stored creator authority to apiAuthority, so rewriting an operator job over the API cannot
// borrow the operator's authority.
func UpdateCronJob(store *db.Store, apiAuthority core.AuthorityLevel) http.HandlerFunc {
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
			UpdaterAuthority:  apiAuthority,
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
	case errors.Is(err, cronstate.ErrInvalidJob), errors.Is(err, cronstate.ErrInvalidDeliveryTarget), errors.Is(err, db.ErrInvalidCronJob):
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
