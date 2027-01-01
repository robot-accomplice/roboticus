// Code organization: part of package cronstate, split from state.go (~500-line cap).
package cronstate

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/rs/zerolog/log"

	"roboticus/internal/core"
	"roboticus/internal/db"
	scheduler "roboticus/internal/schedule"
)

func CreateJob(ctx context.Context, store *db.Store, name, expr, configuredAgentID string, creatorAuthority core.AuthorityLevel) (map[string]any, error) {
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
	agentID := normalizeAgentID(agentSentinelDefault, configuredAgentID)
	id := db.NewID()
	// Empty payload + delivery_mode "none": a bare scheduled job with no task
	// generates no user-facing output, so the output/delivery guards do not fire.
	if err := db.NewCronRepository(store).CreateJob(ctx, id, name, "", "cron", expr, nil, agentID, "{}", "none", "", "", creatorAuthority); err != nil {
		return nil, err
	}
	logJobCreated(id, name, creatorAuthority)
	return map[string]any{
		"id":            id,
		"name":          name,
		"schedule_kind": "cron",
		"schedule_expr": expr,
		"agent_id":      agentID,
		"payload_json":  "{}",
	}, nil
}

func CreateJobRecord(ctx context.Context, store db.Querier, input JobCreate) (string, error) {
	if store == nil {
		return "", errors.New("cron database unavailable")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if strings.TrimSpace(input.Name) == "" || strings.TrimSpace(input.ScheduleKind) == "" {
		return "", fmt.Errorf("%w: name and schedule_kind are required", ErrInvalidJob)
	}
	if err := validateSchedule(input.ScheduleKind, input.ScheduleExpr, input.ScheduleEveryMs); err != nil {
		return "", err
	}
	input.AgentID = normalizeAgentID(input.AgentID, input.ConfiguredAgentID)
	if strings.TrimSpace(input.AgentID) == "" {
		input.AgentID = agentSentinelDefault
	}
	if strings.TrimSpace(input.PayloadJSON) == "" {
		input.PayloadJSON = "{}"
	}
	if strings.TrimSpace(input.DeliveryMode) == "" {
		input.DeliveryMode = "none"
	}
	// Delivery is required for an output-generating job on EVERY surface: a job
	// that produces output but names no delivery channel would have its report
	// silently dropped (the recorded missing-reports defect). There is no upside
	// to leaving it to chance — the agent already defaults delivery to the live
	// session channel when present, so this only changes the no-channel/autonomous
	// case from "silently create something undeliverable" to "fail honestly". The
	// agent/pipeline callers surface this gracefully (an honest blocker, not a
	// 500); the operator surfaces return it as a 400.
	if !input.Silent && db.CronPayloadGeneratesOutput(input.PayloadJSON) &&
		strings.EqualFold(strings.TrimSpace(input.DeliveryMode), "none") {
		return "", fmt.Errorf("%w: this job produces output but this conversation has no delivery channel; set silent=true to store run results without pushing messages, or tell the user that delivery requires a messaging channel", ErrInvalidDeliveryTarget)
	}
	if issue := ValidateDeliveryTarget(input.DeliveryMode, input.DeliveryChannel, input.DeliveryRecipient); issue != "" {
		return "", fmt.Errorf("%w: %s", ErrInvalidDeliveryTarget, issue)
	}
	if input.LateWindowMs < 0 {
		return "", fmt.Errorf("%w: late_window_ms must not be negative", ErrInvalidJob)
	}
	if _, err := scheduler.ParseActiveHours(input.ActiveHours); err != nil {
		return "", fmt.Errorf("%w: %v", ErrInvalidJob, err)
	}
	repo := db.NewCronRepository(store)
	// Idempotent create: a re-POST of the same job (same name + schedule +
	// agent) returns the existing job rather than creating a duplicate — the
	// runaway a non-idempotent POST allowed.
	if existing, found, err := repo.FindEquivalentJob(ctx, input.Name, input.ScheduleKind, input.ScheduleExpr, input.AgentID); err != nil {
		return "", err
	} else if found {
		return existing, nil
	}
	id := db.NewID()
	if err := repo.CreateJobRequiringFeature(ctx, id,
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
		input.CreatorAuthority,
		input.RequiresFeature,
		db.CronRunPolicy{LateWindowMs: input.LateWindowMs, ActiveHours: input.ActiveHours, Silent: input.Silent},
	); err != nil {
		return "", err
	}
	logJobCreated(id, input.Name, input.CreatorAuthority)
	return id, nil
}

// MinIntervalMs is the shortest interval a job may repeat at. A shorter interval makes the
// worker start a model turn every tick, which starves the host.
const MinIntervalMs int64 = 60_000

// validateSchedule rejects a schedule the worker cannot run as intended: an unknown kind,
// a bad cron expression, an interval below MinIntervalMs, or an `at` time that is not RFC3339.
func validateSchedule(kind, expr string, everyMs *int64) error {
	expr = strings.TrimSpace(expr)
	switch scheduler.ScheduleKind(kind) {
	case scheduler.ScheduleCron:
		if !scheduler.IsValidCronExpression(expr) {
			return fmt.Errorf("%w: invalid cron expression %q", ErrInvalidJob, expr)
		}
	case scheduler.ScheduleInterval:
		if everyMs == nil || *everyMs < MinIntervalMs {
			return fmt.Errorf("%w: interval jobs need every_ms of at least %d", ErrInvalidJob, MinIntervalMs)
		}
	case scheduler.ScheduleAt:
		if _, err := time.Parse(time.RFC3339, expr); err != nil {
			return fmt.Errorf("%w: at time %q is not RFC3339", ErrInvalidJob, expr)
		}
	default:
		return fmt.Errorf("%w: unknown schedule_kind %q", ErrInvalidJob, kind)
	}
	return nil
}

// logJobCreated records who a job's runs are capped by, at the moment that is decided.
func logJobCreated(id, name string, creator core.AuthorityLevel) {
	log.Info().Str("job_id", id).Str("job", name).
		Str("creator_authority", core.AuthorityName(creator)).
		Msg("cron job created; runs are capped at the creator's authority")
}

func UpdateJobRecord(ctx context.Context, store db.Querier, id string, input JobUpdate) error {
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
	if input.ScheduleKind != nil || input.ScheduleExpr != nil {
		// The worker trusts a stored next_run_at before it reads the expression, so a slot computed
		// from the old schedule would fire once more. Clear it: the new schedule decides the next run.
		setClauses = append(setClauses, "next_run_at = NULL")
	}
	if input.Silent != nil {
		setClauses = append(setClauses, "silent = ?")
		args = append(args, *input.Silent)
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
	// Any change lowers the stored creator authority to the updater's, in the same statement.
	lowerClause, lowerArgs := db.CronCreatorAuthorityLowerClause(input.UpdaterAuthority)
	setClauses = append(setClauses, lowerClause)
	args = append(args, lowerArgs...)
	id = strings.TrimSpace(id)
	repo := db.NewCronRepository(store)
	if err := repo.UpdateJob(ctx, id, setClauses, args); err != nil {
		return err
	}
	event := log.Info().Str("job_id", id).Str("updater_authority", core.AuthorityName(input.UpdaterAuthority))
	if stored, err := repo.CreatorAuthority(ctx, id); err == nil {
		event = event.Str("creator_authority", core.AuthorityName(stored))
	} else {
		event = event.AnErr("creator_authority_read_error", err)
	}
	event.Msg("cron job updated; creator authority lowered to min(stored, updater)")
	return nil
}

func DeleteJob(ctx context.Context, store db.Querier, id string) error {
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
