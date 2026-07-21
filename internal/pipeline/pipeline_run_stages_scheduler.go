// Code organization: part of package pipeline, split from pipeline_run_stages.go (~500-line cap).
package pipeline

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"roboticus/internal/agent"
	"roboticus/internal/core"
	"roboticus/internal/cronstate"
	"roboticus/internal/db"
	"strings"

	"github.com/rs/zerolog/log"
)

// ── Stage 9: Delegated execution ───────────────────────────────────────

func (p *Pipeline) stageDelegation(ctx context.Context, pc *pipelineContext) (*Outcome, error) {
	// agent.delegation_enabled=false must actually STOP dispatch, not just hide the
	// advertised "delegate-tasks" capability. delegationDisabled is the zero-value-
	// preserving inversion (unset = enabled, so existing/test callers are unchanged);
	// the daemon sets it from !cfg.Agent.DelegationEnabled. A real "pause subagent
	// delegation" lever, gating the dispatch the preset's DelegatedExecution allows.
	if pc.cfg.DelegatedExecution && !p.delegationDisabled && pc.decomp.Decision == DecompDelegated && len(pc.decomp.Subtasks) > 0 {
		pc.tr.BeginSpan("delegated_execution")
		delegOutcome := p.executeDelegation(ctx, pc.session, pc.decomp)
		if delegOutcome != nil && delegOutcome.Parked {
			// A delegated subtask yielded for async approval: park the whole turn (the
			// reconciler resumes it) instead of threading a failure or an empty answer.
			pc.tr.EndSpan("suspended")
			return nil, agent.ErrTurnSuspended
		}
		if delegOutcome != nil {
			AnnotateDelegationTrace(pc.tr, pc.input.AgentID, len(pc.decomp.Subtasks), "decomposition_gate")
			if delegOutcome.Complete {
				pc.tr.Annotate("delegation_complete", true)
				pc.tr.EndSpan("ok")
				p.storeTrace(ctx, pc.tr, pc.session.ID, pc.turnID, pc.cfg.ChannelLabel)
				p.tasks.Complete(pc.taskID)
				// The delegation-complete answer is a terminal reply that returns
				// before runDirectStages/finalizeStandardResponse — so it must
				// persist + guard + instrument here, or a correct delegated answer
				// is dropped from durable history (audit Group A/E, 2026-06-17).
				out := p.guardOutcome(pc, &Outcome{
					SessionID:  pc.session.ID,
					MessageID:  pc.msgID,
					Content:    delegOutcome.Content,
					ReactTurns: delegOutcome.Turns,
				})
				p.persistDirectStageReply(ctx, pc, out, nil)
				if pc.dr != nil {
					pc.dr.SetSummaryField("session_id", pc.session.ID)
					pc.dr.SetSummaryField("turn_id", pc.turnID)
					pc.dr.RecordEvent("delegation_complete_selected", "ok",
						"delegated execution finalized the turn",
						"The decomposition gate delegated the turn to subtask execution, which completed and produced the final answer.",
						map[string]any{
							"content_head": diagSnippet(out.Content, 200),
							"content_len":  len(out.Content),
							"subtasks":     len(pc.decomp.Subtasks),
							"react_turns":  delegOutcome.Turns,
						})
					p.storeTurnDiagnostics(ctx, pc.dr)
				}
				return out, nil
			}
			pc.delegationResult = delegOutcome.Content
			pc.tr.Annotate("delegation_complete", false)
			pc.tr.Annotate("delegation_threaded", true)
			log.Debug().Str("session", pc.session.ID).Int("quality", delegOutcome.Quality.Score).Msg("delegation incomplete, threading to inference")
		}
		pc.tr.EndSpan("fallthrough")
	}
	return nil, nil
}

// ── Stage 10: Skill-first fulfillment ──────────────────────────────────

func (p *Pipeline) stageSkillFirst(ctx context.Context, pc *pipelineContext) (*Outcome, error) {
	pc.tr.BeginSpan("skill_dispatch")
	dispatch := p.trySkillFirst(ctx, pc.cfg, pc.secClaim.Authority, pc.session, pc.content)
	if dispatch == nil {
		pc.tr.EndSpan("skipped")
		return nil, nil
	}

	// Instruction-skill steering: inject the matched skill body as model-facing
	// guidance and FALL THROUGH to inference so the model produces the answer
	// (e.g. actually fetches), informed by the skill. The body is never returned
	// as the reply (design north-star: steer, never replace the model's
	// cognition with canned text — ghola Iran regression).
	if dispatch.Outcome == nil {
		if strings.TrimSpace(dispatch.Guidance) != "" {
			pc.session.SetSkillGuidance(dispatch.Guidance)
		}
		pc.tr.Annotate("matched", true)
		pc.tr.Annotate("mode", "steer")
		pc.tr.EndSpan("fallthrough")
		pc.dr.RecordEvent("skill_steering_injected", "ok",
			"instruction skill steered inference instead of replacing the answer",
			"A matched instruction skill's guidance was injected into the model prompt; the model still produces the user-facing answer.",
			map[string]any{"guidance_len": len(dispatch.Guidance)},
		)
		return nil, nil
	}

	// Structured (tool-chain) skill: legitimate short-circuit with a real result.
	pc.tr.Annotate("matched", true)
	pc.tr.Annotate("mode", "structured")
	pc.tr.EndSpan("ok")
	pc.dr.SetSummaryField("session_id", pc.session.ID)
	pc.dr.SetSummaryField("turn_id", pc.turnID)
	pc.dr.RecordEvent("skill_dispatch", "ok",
		"skill-first tool chain fulfilled the turn",
		"The system handled the turn through a structured skill's tool chain.",
		nil,
	)
	p.storeTrace(ctx, pc.tr, pc.session.ID, pc.turnID, pc.cfg.ChannelLabel)
	p.storeTurnDiagnostics(ctx, pc.dr)
	p.tasks.Complete(pc.taskID)
	return p.guardOutcome(pc, dispatch.Outcome), nil
}

// ── Stage 11: Shortcut dispatch ────────────────────────────────────────

func (p *Pipeline) stageShortcut(ctx context.Context, pc *pipelineContext) (*Outcome, error) {
	pc.tr.BeginSpan("shortcut_dispatch")
	if pc.cfg.ShortcutsEnabled {
		if result := p.tryShortcut(ctx, pc.session, pc.content, pc.correctionTurn, pc.cfg.ChannelLabel); result != nil {
			pc.tr.Annotate("matched", true)
			pc.tr.EndSpan("ok")
			p.recordShortcutCost(ctx, pc.turnID, pc.session.ID, pc.cfg.ChannelLabel)
			pc.dr.SetSummaryField("session_id", pc.session.ID)
			pc.dr.SetSummaryField("turn_id", pc.turnID)
			pc.dr.RecordEvent("shortcut_dispatch", "ok",
				"shortcut path fulfilled the turn",
				"The system answered through a built-in shortcut path.",
				nil,
			)
			p.storeTrace(ctx, pc.tr, pc.session.ID, pc.turnID, pc.cfg.ChannelLabel)
			p.storeTurnDiagnostics(ctx, pc.dr)
			p.tasks.Complete(pc.taskID)
			return p.guardOutcome(pc, result), nil
		}
	}
	pc.tr.EndSpan("skipped")
	return nil, nil
}

// ── Stage 10.5: Runtime-owned scheduler direct mutations ────────────────

func (p *Pipeline) stageSchedulerDirectMutation(ctx context.Context, pc *pipelineContext) (*Outcome, error) {
	pc.tr.BeginSpan("scheduler_direct_mutation")
	lowerContent := strings.ToLower(strings.Join(strings.Fields(pc.content), " "))
	if isSchedulerInventoryRequest(lowerContent) || isSchedulerInventoryContinuationRequest(lowerContent, pc.session) {
		return p.runDirectSchedulerInventory(ctx, pc)
	}
	intent, ok := parseDirectCronCreateIntent(pc.content)
	if !ok {
		intent, ok = parseDirectCronAliasCreateIntent(pc.content, pc.session)
	}
	if !ok {
		pc.tr.EndSpan("skipped")
		return nil, nil
	}
	if p.store == nil {
		pc.tr.EndSpan("error")
		return nil, core.NewError(core.ErrConfig, "database store not available for scheduler mutation")
	}
	payloadBytes, err := json.Marshal(map[string]string{"task": intent.Task})
	if err != nil {
		pc.tr.EndSpan("error")
		return nil, err
	}
	payload := string(payloadBytes)
	deliveryMode, deliveryChannel, deliveryRecipient := directSchedulerDelivery(pc)
	id, err := cronstate.CreateJobRecord(ctx, p.store, cronstate.JobCreate{
		Name:              intent.Name,
		ScheduleKind:      "cron",
		ScheduleExpr:      intent.Schedule,
		AgentID:           pc.input.AgentID,
		PayloadJSON:       payload,
		DeliveryMode:      deliveryMode,
		DeliveryChannel:   deliveryChannel,
		DeliveryRecipient: deliveryRecipient,
	})
	if err != nil {
		// A creation-time validation rejection (an output job with no delivery
		// channel, or a no-op briefing) is the user's to resolve, not a server
		// crash. Surface it honestly as the turn's answer (graceful 200) instead
		// of letting it propagate to a 500, and persist nothing undeliverable.
		if errors.Is(err, cronstate.ErrInvalidDeliveryTarget) || errors.Is(err, db.ErrInvalidCronJob) {
			pc.tr.EndSpan("blocked")
			p.storeTrace(ctx, pc.tr, pc.session.ID, pc.turnID, pc.cfg.ChannelLabel)
			p.storeTurnDiagnostics(ctx, pc.dr)
			p.tasks.Complete(pc.taskID)
			blocked := fmt.Sprintf("I couldn't schedule `%s`: it produces output but has no delivery channel, so its report would be silently dropped. Tell me which channel and recipient to deliver it to and I'll set it up.", intent.Name)
			return p.guardOutcome(pc, &Outcome{
				SessionID: pc.session.ID,
				MessageID: pc.msgID,
				TurnID:    pc.turnID,
				Content:   blocked,
				Model:     "runtime/scheduler",
			}), nil
		}
		pc.tr.EndSpan("error")
		return nil, err
	}
	content := fmt.Sprintf("Created cron job `%s` with schedule `%s` and task `%s`.", intent.Name, intent.Schedule, intent.Task)
	if err := p.recordSchedulerDirectMutationProof(ctx, pc, intent, id, content); err != nil {
		pc.tr.EndSpan("error")
		return nil, err
	}
	pc.tr.Annotate("matched", true)
	pc.tr.Annotate("cron_job_id", id)
	pc.tr.EndSpan("ok")
	if pc.dr != nil {
		pc.dr.RecordEvent("scheduler_direct_mutation", "ok",
			"fully specified scheduler request executed by runtime",
			"The pipeline executed a fully specified cron creation request directly through the centralized scheduler state path instead of relying on model tool selection.",
			map[string]any{
				"id":       id,
				"name":     intent.Name,
				"schedule": intent.Schedule,
				"task":     intent.Task,
			},
		)
	}
	p.storeTrace(ctx, pc.tr, pc.session.ID, pc.turnID, pc.cfg.ChannelLabel)
	p.storeTurnDiagnostics(ctx, pc.dr)
	p.tasks.Complete(pc.taskID)
	return p.guardOutcome(pc, &Outcome{
		SessionID: pc.session.ID,
		MessageID: pc.msgID,
		TurnID:    pc.turnID,
		Content:   content,
		Model:     "runtime/scheduler",
	}), nil
}

func (p *Pipeline) runDirectSchedulerInventory(ctx context.Context, pc *pipelineContext) (*Outcome, error) {
	if p.store == nil {
		pc.tr.EndSpan("error")
		return nil, core.NewError(core.ErrConfig, "database store not available for scheduler inventory")
	}
	rows, err := p.store.QueryContext(ctx,
		`SELECT name, schedule_expr, enabled, COALESCE(payload_json, ''),
		        COALESCE(last_run_at, ''), COALESCE(last_status, ''), COALESCE(next_run_at, '')
		   FROM cron_jobs
		  ORDER BY name ASC
		  LIMIT 20`)
	if err != nil {
		pc.tr.EndSpan("error")
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var b strings.Builder
	b.WriteString("Cron jobs:\n")
	count := 0
	for rows.Next() {
		var name, schedule, payload, lastRun, lastStatus, nextRun string
		var enabled bool
		if err := rows.Scan(&name, &schedule, &enabled, &payload, &lastRun, &lastStatus, &nextRun); err != nil {
			pc.tr.EndSpan("error")
			return nil, err
		}
		task := schedulerPayloadTask(payload)
		state := "disabled"
		if enabled {
			state = "enabled"
		}
		// Surface real EXECUTION status so the agent reports actual run history
		// instead of inferring "functioning as designed" from configuration.
		lastRunDisp := lastRun
		if lastRunDisp == "" {
			lastRunDisp = "never"
		}
		lastStatusDisp := lastStatus
		if lastStatusDisp == "" {
			lastStatusDisp = "unknown"
		}
		nextRunDisp := nextRun
		if nextRunDisp == "" {
			nextRunDisp = "unscheduled"
		}
		count++
		fmt.Fprintf(&b, "- `%s` schedule=%s status=%s task=%s last_run=%s last_status=%s next_run=%s\n",
			name, schedule, state, task, lastRunDisp, lastStatusDisp, nextRunDisp)
	}
	if err := rows.Err(); err != nil {
		pc.tr.EndSpan("error")
		return nil, err
	}
	if count == 0 {
		b.WriteString("No cron jobs found.")
	}
	content := strings.TrimSpace(b.String())
	if err := p.recordSchedulerDirectToolProof(ctx, pc, "list", map[string]any{
		"runtime_direct": true,
		"limit":          20,
	}, content); err != nil {
		pc.tr.EndSpan("error")
		return nil, err
	}
	pc.tr.Annotate("matched", true)
	pc.tr.Annotate("scheduler_inventory_count", count)
	pc.tr.EndSpan("ok")
	if pc.dr != nil {
		pc.dr.RecordEvent("scheduler_direct_inventory", "ok",
			"scheduler inventory request executed by runtime",
			"The pipeline read scheduler state directly through the centralized scheduler store and recorded cron evidence for RCA and soak verification.",
			map[string]any{"count": count},
		)
	}
	p.storeTrace(ctx, pc.tr, pc.session.ID, pc.turnID, pc.cfg.ChannelLabel)
	p.storeTurnDiagnostics(ctx, pc.dr)
	p.tasks.Complete(pc.taskID)
	return p.guardOutcome(pc, &Outcome{
		SessionID: pc.session.ID,
		MessageID: pc.msgID,
		TurnID:    pc.turnID,
		Content:   content,
		Model:     "runtime/scheduler",
	}), nil
}

func (p *Pipeline) recordSchedulerDirectMutationProof(ctx context.Context, pc *pipelineContext, intent directCronCreateIntent, jobID, output string) error {
	return p.recordSchedulerDirectToolProof(ctx, pc, "create", map[string]any{
		"name":     intent.Name,
		"schedule": intent.Schedule,
		"task":     intent.Task,
		"job_id":   jobID,
	}, output)
}

func (p *Pipeline) recordSchedulerDirectToolProof(ctx context.Context, pc *pipelineContext, action string, fields map[string]any, output string) error {
	if p.store == nil || pc == nil {
		return nil
	}
	if fields == nil {
		fields = map[string]any{}
	}
	fields["action"] = action
	fields["runtime_direct"] = true
	inputBytes, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	return db.NewToolsRepository(p.store).Record(ctx, db.ToolCallRow{
		ID:         pc.turnID + ":scheduler-direct:" + action,
		TurnID:     pc.turnID,
		ToolName:   "cron",
		Input:      string(inputBytes),
		Output:     output,
		Status:     "success",
		DurationMs: 0,
	})
}

func schedulerPayloadTask(payload string) string {
	var body map[string]any
	if err := json.Unmarshal([]byte(payload), &body); err == nil {
		if task, ok := body["task"].(string); ok && strings.TrimSpace(task) != "" {
			return strings.TrimSpace(task)
		}
	}
	if strings.TrimSpace(payload) == "" {
		return "(no task payload)"
	}
	return strings.TrimSpace(payload)
}
