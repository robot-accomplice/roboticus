// Code organization: part of package cronstate, split from state.go (~500-line cap).
package cronstate

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"roboticus/internal/db"
	scheduler "roboticus/internal/schedule"
)

func CreateJob(ctx context.Context, store *db.Store, name, expr, configuredAgentID string) (map[string]any, error) {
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
	if err := db.NewCronRepository(store).CreateJob(ctx, id, name, "", "cron", expr, nil, agentID, "{}", "none", "", ""); err != nil {
		return nil, err
	}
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
	if db.CronPayloadGeneratesOutput(input.PayloadJSON) &&
		strings.EqualFold(strings.TrimSpace(input.DeliveryMode), "none") {
		return "", fmt.Errorf("%w: this job produces output but has no delivery channel, so its report would be silently dropped; give it a delivery channel and recipient", ErrInvalidDeliveryTarget)
	}
	if issue := ValidateDeliveryTarget(input.DeliveryMode, input.DeliveryChannel, input.DeliveryRecipient); issue != "" {
		return "", fmt.Errorf("%w: %s", ErrInvalidDeliveryTarget, issue)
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
	if err := repo.CreateJob(ctx, id,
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
