package routes

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/rs/zerolog/log"

	"roboticus/internal/configstate"
	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/errbus"
	"roboticus/internal/pipeline"
	"roboticus/internal/schedule"
)

// RunCronJobNow triggers immediate execution of a cron job through the same
// lease/run-history lifecycle used by the durable cron worker.
func RunCronJobNow(p pipeline.Runner, store *db.Store, gate schedule.FeatureGate, agentName ...string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := chi.URLParam(r, "id")
		cronAgentName := "Roboticus"
		if len(agentName) > 0 && agentName[0] != "" {
			cronAgentName = agentName[0]
		}
		outcome, err := ExecuteCronJobNow(r.Context(), p, store, gate, id, cronAgentName, "manual-route")
		if err != nil {
			var leaseErr *schedule.LeaseError
			var blockedErr *schedule.FeatureBlockedError
			switch {
			case errors.Is(err, sql.ErrNoRows):
				writeError(w, http.StatusNotFound, "cron job not found or disabled")
			case errors.As(err, &blockedErr), errors.Is(err, configstate.ErrUndeclaredFeature):
				writeError(w, http.StatusConflict, err.Error())
			case errors.As(err, &leaseErr):
				writeError(w, http.StatusConflict, err.Error())
			default:
				writeError(w, http.StatusInternalServerError, err.Error())
			}
			return
		}
		if outcome == nil {
			writeError(w, http.StatusInternalServerError, "cron job produced no outcome")
			return
		}
		writeJSON(w, http.StatusOK, outcome)
	}
}

// ExecuteCronJobNow runs a single cron job through the same lease/history
// lifecycle used by the durable worker. Dashboard websocket controls and public
// REST routes call this shared command seam instead of duplicating run logic.
func ExecuteCronJobNow(
	ctx context.Context,
	runner pipeline.Runner,
	store *db.Store,
	gate schedule.FeatureGate,
	id string,
	agentName string,
	instanceID string,
) (*pipeline.Outcome, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if agentName == "" {
		agentName = "Roboticus"
	}
	if instanceID == "" {
		instanceID = "manual-route"
	}
	errBus := errbus.NewErrorBus(ctx, 1)
	defer errBus.Drain(100 * time.Millisecond)

	var outcome *pipeline.Outcome
	worker := schedule.NewCronWorker(store, instanceID, 0,
		schedule.CronExecutorFunc(func(ctx context.Context, job *schedule.CronJob) error {
			creator := job.CreatorAuthority
			input := pipeline.Input{
				Content:   job.PayloadJSON,
				AgentID:   job.AgentID,
				AgentName: agentName,
				Platform:  "cron",
				// Cap the run at the authority of whoever created or last changed the job.
				CronCreatorAuthority: &creator,
			}
			log.Info().Str("job", job.Name).Str("job_id", job.ID).
				Str("creator_authority", core.AuthorityName(creator)).Str("instance", instanceID).
				Msg("cron job executing on demand")
			if input.AgentID == "" {
				input.AgentID = "default"
			}
			if input.Content == "" {
				input.Content = "Execute scheduled job: " + job.Name
			}
			var err error
			outcome, err = pipeline.RunPipeline(ctx, runner, pipeline.PresetCron(), input)
			return err
		}),
		errBus,
	)

	worker.SetFeatureGate(gate)
	if err := worker.RunJobNow(ctx, id); err != nil {
		return nil, err
	}
	return outcome, nil
}
