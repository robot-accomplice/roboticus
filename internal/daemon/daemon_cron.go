package daemon

import (
	"context"
	"errors"
	"fmt"
	"roboticus/internal/channel"
	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/llm"
	"roboticus/internal/pipeline"
	"roboticus/internal/schedule"
	"strings"

	"github.com/rs/zerolog/log"
)

// executeCronJob runs a single scheduled job through the cron pipeline preset
// and delivers the outcome to the job's configured channel. It is the
// schedule.CronExecutorFunc body for the cron worker started in run.
func (d *Daemon) executeCronJob(ctx context.Context, job *schedule.CronJob) error {
	creator := job.CreatorAuthority
	log.Info().Str("job", job.Name).Str("job_id", job.ID).Str("agent", job.AgentID).
		Str("creator_authority", core.AuthorityName(creator)).Msg("cron job executing")
	// Attribute inference costs to cron + job_id for background budget enforcement (KOP-320).
	ctx = llm.WithCostSource(ctx, llm.CostSourceCron, job.ID)
	if d.cfg != nil {
		if d.cfg.Scheduler.NoReasoning {
			ctx = core.WithForceNoReasoning(ctx)
		}
		maxTurns := d.cfg.Scheduler.MaxExecutionTurns
		if maxTurns == 0 {
			maxTurns = core.DefaultSchedulerMaxExecutionTurns
		}
		if maxTurns > 0 {
			ctx = core.WithMaxReactTurns(ctx, maxTurns)
		}
	}
	input := pipeline.Input{
		// Cap the run at the authority of whoever created or last changed the job, so a job a
		// Peer wrote cannot run with the SelfGenerated authority PresetCron otherwise grants.
		CronCreatorAuthority: &creator,
		// Bind any unbound location placeholder ("current location") the task
		// was authored with to the agent's configured home location, so a
		// location-relative scheduled task (e.g. daily weather) targets the real
		// place instead of a web provider's datacenter default. No-op when no
		// home location is configured.
		Content: schedule.BindLocationPlaceholders(job.PayloadJSON, d.cfg.Agent.HomeLocation),
		AgentID: job.AgentID,
		// Optional per-job model pin and fallback control (KOP-320).
		ModelOverride: strings.TrimSpace(job.Model),
		NoEscalate:    !job.FallbackAllowed(),
		// Autonomous turn: an honest capability denial (a cron task
		// asking for more than the agent can do) must complete the job
		// with an honest result, not be retried into guard exhaustion.
		Autonomous: true,
	}
	if input.Content == "" {
		input.Content = fmt.Sprintf("Execute scheduled job: %s", job.Name)
	}
	input.Content = cronPrompt(job, input.Content)
	outcome, err := pipeline.RunPipeline(ctx, d.pipe, pipeline.PresetCron(), input)
	if err != nil {
		log.Error().Err(err).Str("job", job.Name).Msg("cron job pipeline failed")
		// A retry re-runs the whole agentic turn. If a side-effecting tool already committed in
		// this attempt, say so, so the worker ends the run instead of replaying it (KOP-100 (#334)).
		return d.markUnsafeToRetry(ctx, job.Name, err)
	}
	// A run can take minutes. If the job was disabled or deleted meanwhile, the user has asked for
	// it to stop: do not deliver what it found.
	if !d.cronJobStillEnabled(ctx, job.ID) {
		return schedule.ErrJobStopped
	}

	// Deliver the pipeline outcome to the configured channel. A quiet silent run returns
	// schedule.ErrQuietRun, which the worker records as a quiet success. The queue is read only
	// when a router exists: an empty or quiet outcome never touches it.
	var dq *channel.DeliveryQueue
	if d.router != nil {
		dq = d.router.DeliveryQueue()
	}
	if err := deliverCronOutcome(dq, job, outcome.Content); err != nil {
		if !errors.Is(err, schedule.ErrQuietRun) {
			log.Error().Err(err).Str("job", job.Name).Msg("cron job delivery failed")
		}
		return err
	}
	return nil
}

var errCronDeliveryDisabled = errors.New("cron delivery disabled")

// cronDeliveryMaxAttempts matches the delivery queue's own default for a plain Enqueue, so adding an
// idempotency key changed the dedup behaviour and nothing else.
const cronDeliveryMaxAttempts = 5

func enqueueCronOutcomeForDelivery(dq *channel.DeliveryQueue, job *schedule.CronJob, content string) error {
	if dq == nil || job == nil || strings.TrimSpace(content) == "" {
		return errCronDeliveryDisabled
	}
	mode := strings.TrimSpace(job.DeliveryMode)
	if mode == "" || mode == "none" {
		return errCronDeliveryDisabled
	}
	channelName := strings.TrimSpace(job.DeliveryChannel)
	if channelName == "" {
		return fmt.Errorf("cron job %s configured for %s delivery without delivery_channel", job.ID, mode)
	}
	recipient := strings.TrimSpace(job.DeliveryRecipient)
	if recipient == "" {
		return fmt.Errorf("cron job %s configured for %s delivery on %s without delivery_recipient", job.ID, mode, channelName)
	}
	// Idempotency key = job + OCCURRENCE. A retry of this firing re-runs the whole turn and would
	// otherwise enqueue a second copy of the same digest; tomorrow's firing carries a new occurrence
	// id and is not suppressed. The queue already supported a key on this path and simply was not
	// given one (KOP-110 (#344)).
	//
	// An empty occurrence id (a job dispatched by something that does not mint one, e.g. the
	// run-now route) falls back to no key rather than to a constant: a shared constant key would
	// dedupe EVERY manual run against the first one, which is a silent delivery outage rather than
	// a duplicate.
	key := ""
	if occurrence := strings.TrimSpace(job.RunOccurrenceID); occurrence != "" {
		key = "cron:" + job.ID + ":" + occurrence
	}
	dq.EnqueueWithOptions(channelName, recipient, content, key, cronDeliveryMaxAttempts)
	log.Info().
		Str("job", job.Name).
		Str("channel", channelName).
		Str("recipient", recipient).
		Str("mode", mode).
		Msg("cron job outcome enqueued for delivery")
	return nil
}

// cronJobStillEnabled reports whether the job's row still exists and is enabled. A database error
// counts as enabled: losing a finding is worse than one message the user no longer wanted.
func (d *Daemon) cronJobStillEnabled(ctx context.Context, id string) bool {
	if d.store == nil {
		return true
	}
	enabled, found, err := db.NewCronRepository(d.store).JobEnabled(ctx, id)
	if err != nil {
		log.Warn().Err(err).Str("job_id", id).Msg("cron: could not re-read job before delivery; delivering")
		return true
	}
	return found && enabled
}
