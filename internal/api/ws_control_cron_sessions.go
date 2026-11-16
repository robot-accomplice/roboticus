// Code organization: part of package api, split from ws.go by responsibility to honor the ~500-line cap.
package api

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"kopos/internal/agentstate"
	"kopos/internal/api/routes"
	"kopos/internal/channel"
	"kopos/internal/core"
	"kopos/internal/cronstate"
	"kopos/internal/db"
	"kopos/internal/mediaegress"
	"kopos/internal/mediaingress"
	"kopos/internal/pipeline"
	"kopos/internal/schedule"
	"kopos/internal/sessionstate"
	"kopos/internal/statsview"
	"kopos/internal/turnanalysis"
	"kopos/internal/turnstate"
	"kopos/internal/walletstate"
	"strings"
	"time"

	"github.com/rs/zerolog/log"
)

// controlSurfaceAuthority is what the dashboard's control channel is worth: the same authority
// its turns resolve to (pipeline.AuthorityControlSurface). Cron jobs written here record it.
func controlSurfaceAuthority() core.AuthorityLevel {
	return pipeline.SurfaceAuthority(pipeline.AuthorityControlSurface, core.DefaultClaimSecurityConfig())
}

func handleCronCreateControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID, _ := cmd.Patch["request_id"].(string)
	input := cronstate.JobCreate{
		Name:              stringFromPatch(cmd.Patch, "name"),
		Description:       stringFromPatch(cmd.Patch, "description"),
		ScheduleKind:      stringFromPatch(cmd.Patch, "schedule_kind"),
		ScheduleExpr:      stringFromPatch(cmd.Patch, "schedule_expr"),
		AgentID:           stringFromPatch(cmd.Patch, "agent_id"),
		PayloadJSON:       stringFromPatch(cmd.Patch, "payload_json"),
		DeliveryMode:      stringFromPatch(cmd.Patch, "delivery_mode"),
		DeliveryChannel:   stringFromPatch(cmd.Patch, "delivery_channel"),
		DeliveryRecipient: stringFromPatch(cmd.Patch, "delivery_recipient"),
		RequiresFeature:   stringFromPatch(cmd.Patch, "requires_feature"),
		CreatorAuthority:  controlSurfaceAuthority(),
	}
	if deps.Config != nil {
		input.ConfiguredAgentID = deps.Config.Agent.ID
	}
	if value, ok := int64FromPatch(cmd.Patch, "schedule_every_ms"); ok {
		input.ScheduleEveryMs = &value
	}
	if err := routes.CheckCronFeatureDeclared(ctx, cronFeatureGate(deps.Store, deps.Config), input.RequiresFeature); err != nil {
		return cronControlError("cron.create.error", err, requestID)
	}
	id, err := cronstate.CreateJobRecord(ctx, deps.Store, input)
	if err != nil {
		return cronControlError("cron.create.error", err, requestID)
	}
	if deps.Bus != nil {
		deps.Bus.NotifyTopicChanged(TopicCron)
	}
	return ServerMessage{
		Type:      "cron.create.response",
		Data:      map[string]any{"request_id": requestID, "id": id, "job_id": id},
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

func handleCronUpdateControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID, _ := cmd.Patch["request_id"].(string)
	id := stringFromPatch(cmd.Patch, "id")
	input := cronstate.JobUpdate{
		Name:              optionalStringFromPatch(cmd.Patch, "name"),
		Description:       optionalStringFromPatch(cmd.Patch, "description"),
		ScheduleKind:      optionalStringFromPatch(cmd.Patch, "schedule_kind"),
		ScheduleExpr:      optionalStringFromPatch(cmd.Patch, "schedule_expr"),
		Enabled:           optionalBoolFromPatch(cmd.Patch, "enabled"),
		PayloadJSON:       optionalStringFromPatch(cmd.Patch, "payload_json"),
		DeliveryMode:      optionalStringFromPatch(cmd.Patch, "delivery_mode"),
		DeliveryChannel:   optionalStringFromPatch(cmd.Patch, "delivery_channel"),
		DeliveryRecipient: optionalStringFromPatch(cmd.Patch, "delivery_recipient"),
		UpdaterAuthority:  controlSurfaceAuthority(),
	}
	if err := cronstate.UpdateJobRecord(ctx, deps.Store, id, input); err != nil {
		if errors.Is(err, cronstate.ErrNoChanges) {
			return ServerMessage{
				Type:      "cron.update.response",
				Data:      map[string]any{"request_id": requestID, "status": "no changes"},
				Timestamp: time.Now().UTC().Format(time.RFC3339),
			}
		}
		return cronControlError("cron.update.error", err, requestID)
	}
	if deps.Bus != nil {
		deps.Bus.NotifyTopicChanged(TopicCron)
	}
	return ServerMessage{
		Type:      "cron.update.response",
		Data:      map[string]any{"request_id": requestID, "status": "updated"},
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

func handleCronDeleteControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID, _ := cmd.Patch["request_id"].(string)
	id := stringFromPatch(cmd.Patch, "id")
	if err := cronstate.DeleteJob(ctx, deps.Store, id); err != nil {
		return cronControlError("cron.delete.error", err, requestID)
	}
	if deps.Bus != nil {
		deps.Bus.NotifyTopicChanged(TopicCron)
	}
	return ServerMessage{
		Type:      "cron.delete.response",
		Data:      map[string]any{"request_id": requestID, "status": "deleted"},
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

func handleCronRunControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID, _ := cmd.Patch["request_id"].(string)
	id := stringFromPatch(cmd.Patch, "id")
	agentName := strings.TrimSpace(deps.AgentName)
	if agentName == "" {
		agentName = "Kopos"
	}
	outcome, err := routes.ExecuteCronJobNow(ctx, deps.Pipeline, deps.Store, cronFeatureGate(deps.Store, deps.Config), id, agentName, "dashboard-control")
	if err != nil {
		return cronControlError("cron.run.error", err, requestID)
	}
	if outcome == nil {
		return controlErrorWithRequest("cron.run.error", "run_failed", "cron job produced no outcome", nil, requestID)
	}
	if deps.Bus != nil {
		deps.Bus.NotifyTopicChanged(TopicCron)
	}
	return ServerMessage{
		Type:      "cron.run.response",
		Data:      cronRunResponseData(requestID, outcome),
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

func cronRunResponseData(requestID string, outcome *pipeline.Outcome) map[string]any {
	return map[string]any{
		"request_id":  requestID,
		"status":      "success",
		"session_id":  outcome.SessionID,
		"message_id":  outcome.MessageID,
		"turn_id":     outcome.TurnID,
		"output_text": outcome.Content,
		"model":       outcome.Model,
		"tokens_in":   outcome.TokensIn,
		"tokens_out":  outcome.TokensOut,
	}
}

func cronControlError(messageType string, err error, requestID string) ServerMessage {
	code := "failed"
	switch {
	case errors.Is(err, sql.ErrNoRows), errors.Is(err, cronstate.ErrNotFound):
		code = "not_found"
	case errors.Is(err, cronstate.ErrInvalidJob), errors.Is(err, cronstate.ErrInvalidDeliveryTarget):
		code = "invalid_request"
	default:
		var leaseErr *schedule.LeaseError
		if errors.As(err, &leaseErr) {
			code = "lease_conflict"
		}
	}
	return controlErrorWithRequest(messageType, code, err.Error(), nil, requestID)
}

func handleAgentMessageControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	if deps.Pipeline == nil {
		requestID, _ := cmd.Patch["request_id"].(string)
		return controlErrorWithRequest("agent.message.error", "pipeline_unavailable", "agent message pipeline is unavailable", nil, requestID)
	}
	content, _ := cmd.Patch["content"].(string)
	sessionID, _ := cmd.Patch["session_id"].(string)
	agentID, _ := cmd.Patch["agent_id"].(string)
	requestID, _ := cmd.Patch["request_id"].(string)
	media, err := mediaAttachmentsFromPatch(cmd.Patch["media"])
	if err != nil {
		return controlErrorWithRequest("agent.message.error", "invalid_media", err.Error(), nil, requestID)
	}
	if strings.TrimSpace(content) == "" && len(media) == 0 {
		return controlErrorWithRequest("agent.message.error", "empty_content", "message content is required", nil, requestID)
	}
	if strings.TrimSpace(agentID) == "" {
		agentID = "default"
	}
	agentName := strings.TrimSpace(deps.AgentName)
	if agentName == "" {
		agentName = "Kopos"
	}
	cfg := core.DefaultConfig()
	if deps.Config != nil {
		cfg = *deps.Config
	}
	prepared, err := mediaingress.Prepare(ctx, cfg, content, media)
	if err != nil {
		return controlErrorWithRequest("agent.message.error", "media_ingress_failed", pipeline.UserVisibleFailureMessage(err), nil, requestID)
	}
	outcome, err := pipeline.RunPipeline(ctx, deps.Pipeline, pipeline.PresetDashboard(), pipeline.Input{
		Content:      prepared.Content,
		ContentParts: prepared.Parts,
		SessionID:    sessionID,
		AgentID:      agentID,
		AgentName:    agentName,
		Platform:     "websocket",
	})
	if err != nil {
		return controlErrorWithRequest("agent.message.error", "pipeline_failed", pipeline.UserVisibleFailureMessage(err), nil, requestID)
	}
	if deps.Bus != nil {
		deps.Bus.NotifyTopicChanged(TopicSessions)
	}
	var responseAudio map[string]any
	if synthesizeResponse, _ := cmd.Patch["synthesize_response"].(bool); synthesizeResponse {
		speech, speechErr := mediaegress.PrepareSpeech(ctx, cfg, "websocket", outcome.Content)
		if speechErr != nil {
			log.Warn().Err(speechErr).Str("session", outcome.SessionID).Msg("response speech synthesis failed")
		} else if speech != nil {
			responseAudio = map[string]any{
				"filename":     speech.Attachment.Filename,
				"content_type": speech.Attachment.ContentType,
				"data":         base64.StdEncoding.EncodeToString(speech.Attachment.Data),
				"size_bytes":   speech.Attachment.SizeBytes,
				"backend":      speech.Backend,
				"voice":        speech.Voice,
			}
		}
	}
	return ServerMessage{
		Type: "agent.message.response",
		Data: map[string]any{
			"request_id":  requestID,
			"session_id":  outcome.SessionID,
			"message_id":  outcome.MessageID,
			"turn_id":     outcome.TurnID,
			"content":     outcome.Content,
			"model":       outcome.Model,
			"tokens_in":   outcome.TokensIn,
			"tokens_out":  outcome.TokensOut,
			"react_turns": outcome.ReactTurns,
			"audio":       responseAudio,
		},
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

func mediaAttachmentsFromPatch(raw any) ([]channel.MediaAttachment, error) {
	if raw == nil {
		return nil, nil
	}
	body, err := json.Marshal(raw)
	if err != nil {
		return nil, err
	}
	var media []channel.MediaAttachment
	if err := json.Unmarshal(body, &media); err != nil {
		return nil, err
	}
	return media, nil
}

func handleSessionsCreateControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	agentID, _ := cmd.Patch["agent_id"].(string)
	scope, _ := cmd.Patch["scope"].(string)
	requestID, _ := cmd.Patch["request_id"].(string)
	session, err := routes.CreateSessionRecord(ctx, deps.Store, agentID, scope)
	if err != nil {
		return controlErrorWithRequest("sessions.create.error", "create_failed", err.Error(), nil, requestID)
	}
	if deps.Bus != nil {
		deps.Bus.NotifyTopicChanged(TopicSessions)
	}
	data := map[string]any{"request_id": requestID}
	for k, v := range session {
		data[k] = v
	}
	return ServerMessage{
		Type:      "sessions.create.response",
		Data:      data,
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

func handleSessionsDetailControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	sessionID, _ := cmd.Patch["session_id"].(string)
	requestID, _ := cmd.Patch["request_id"].(string)
	detail, err := routes.BuildSessionDetailPayload(ctx, deps.Store, sessionID)
	if err != nil {
		return controlErrorWithRequest("sessions.detail.error", "detail_failed", err.Error(), nil, requestID)
	}
	detail["request_id"] = requestID
	return ServerMessage{
		Type:      "sessions.detail.response",
		Data:      detail,
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

func handleSessionsArchiveControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	sessionID, _ := cmd.Patch["session_id"].(string)
	requestID, _ := cmd.Patch["request_id"].(string)
	result, err := routes.ArchiveSessionRecord(ctx, deps.Store, sessionID)
	if err != nil {
		return controlErrorWithRequest("sessions.archive.error", "archive_failed", err.Error(), nil, requestID)
	}
	if deps.Bus != nil {
		deps.Bus.NotifyTopicChanged(TopicSessions)
	}
	data := map[string]any{"request_id": requestID}
	for k, v := range result {
		data[k] = v
	}
	return ServerMessage{
		Type:      "sessions.archive.response",
		Data:      data,
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

func handleSessionsDeleteControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	sessionID, _ := cmd.Patch["session_id"].(string)
	requestID, _ := cmd.Patch["request_id"].(string)
	result, err := routes.DeleteSessionRecord(ctx, deps.Store, sessionID)
	if err != nil {
		return controlErrorWithRequest("sessions.delete.error", "delete_failed", err.Error(), nil, requestID)
	}
	if deps.Bus != nil {
		deps.Bus.NotifyTopicChanged(TopicSessions)
	}
	data := map[string]any{"request_id": requestID}
	for k, v := range result {
		data[k] = v
	}
	return ServerMessage{
		Type:      "sessions.delete.response",
		Data:      data,
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

func handleTurnFeedbackControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID, _ := cmd.Patch["request_id"].(string)
	turnID := stringFromPatch(cmd.Patch, "turn_id")
	sessionID := stringFromPatch(cmd.Patch, "session_id")
	comment := stringFromPatch(cmd.Patch, "comment")
	grade, ok := intFromPatch(cmd.Patch, "grade")
	if !ok {
		return controlErrorWithRequest("turn.feedback.error", "invalid_request", "grade is required", nil, requestID)
	}
	input := sessionstate.TurnFeedbackInput{
		TurnID:    turnID,
		SessionID: sessionID,
		Grade:     grade,
		Comment:   comment,
	}
	var data map[string]any
	if update, _ := cmd.Patch["update"].(bool); update {
		if err := sessionstate.UpdateTurnFeedback(ctx, deps.Store, input); err != nil {
			return turnFeedbackError(err, requestID)
		}
		data = map[string]any{"request_id": requestID, "status": "updated", "turn_id": turnID}
	} else {
		result, err := sessionstate.CreateTurnFeedback(ctx, deps.Store, input)
		if err != nil {
			return turnFeedbackError(err, requestID)
		}
		data = map[string]any{"request_id": requestID, "status": "created", "id": result.ID, "turn_id": turnID}
	}
	if deps.Bus != nil {
		deps.Bus.NotifyTopicChanged(TopicSessions)
	}
	return ServerMessage{
		Type:      "turn.feedback.response",
		Data:      data,
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

func handleTurnAnalyzeControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID, _ := cmd.Patch["request_id"].(string)
	turnID := stringFromPatch(cmd.Patch, "turn_id")
	result, err := turnanalysis.Analyze(ctx, deps.Store, deps.LLM, turnID)
	if errors.Is(err, turnstate.ErrNotFound) {
		return controlErrorWithRequest("turn.analyze.error", "not_found", "turn not found", nil, requestID)
	}
	if err != nil {
		return controlErrorWithRequest("turn.analyze.error", "analyze_failed", err.Error(), nil, requestID)
	}
	return ServerMessage{
		Type:      "turn.analyze.response",
		Data:      controlResponseData(requestID, result),
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

func handleTurnDetailControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID, _ := cmd.Patch["request_id"].(string)
	turnID := stringFromPatch(cmd.Patch, "turn_id")
	result, err := turnstate.Detail(ctx, deps.Store, turnID)
	if errors.Is(err, turnstate.ErrNotFound) {
		return controlErrorWithRequest("turn.detail.error", "not_found", "turn not found", nil, requestID)
	}
	if err != nil {
		return controlErrorWithRequest("turn.detail.error", "detail_failed", err.Error(), nil, requestID)
	}
	return ServerMessage{
		Type:      "turn.detail.response",
		Data:      controlResponseData(requestID, result),
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

func turnFeedbackError(err error, requestID string) ServerMessage {
	code := "feedback_failed"
	if errors.Is(err, sessionstate.ErrInvalidFeedback) {
		code = "invalid_feedback"
	} else if errors.Is(err, sessionstate.ErrNotFound) {
		code = "not_found"
	}
	return controlErrorWithRequest("turn.feedback.error", code, err.Error(), nil, requestID)
}

func handleRecommendationsGenerateControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID, _ := cmd.Patch["request_id"].(string)
	period := stringFromPatch(cmd.Patch, "period")
	result, err := statsview.GenerateRecommendationAnalysis(ctx, deps.Store, period)
	if err != nil {
		return controlErrorWithRequest("recommendations.generate.error", "generate_failed", err.Error(), nil, requestID)
	}
	return ServerMessage{
		Type:      "recommendations.generate.response",
		Data:      controlResponseData(requestID, result),
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

func handleServiceTaskTransitionControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID, _ := cmd.Patch["request_id"].(string)
	id := stringFromPatch(cmd.Patch, "id")
	status := stringFromPatch(cmd.Patch, "status")
	result, err := walletstate.TransitionServiceTask(ctx, deps.Store, id, status, serviceTransitionFromPatch(cmd.Patch))
	if errors.Is(err, db.ErrNoRowsAffected) {
		return controlErrorWithRequest("service_task.transition.error", "not_found", "service task not found", nil, requestID)
	}
	if errors.Is(err, walletstate.ErrTransitionRefused) || errors.Is(err, db.ErrStatusChanged) {
		return controlErrorWithRequest("service_task.transition.error", "refused", err.Error(), nil, requestID)
	}
	if err != nil {
		return controlErrorWithRequest("service_task.transition.error", "transition_failed", err.Error(), nil, requestID)
	}
	if deps.Bus != nil {
		deps.Bus.NotifyTopicChanged(TopicServices)
	}
	return ServerMessage{
		Type:      "service_task.transition.response",
		Data:      controlResponseData(requestID, result),
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

func handleRosterModelControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	agent, _ := cmd.Patch["agent"].(string)
	model, _ := cmd.Patch["model"].(string)
	fallbacks := stringSliceFromAny(cmd.Patch["fallbacks"])
	result, err := agentstate.PatchRosterModel(ctx, deps.Store, deps.Config, agentstate.ModelPatchRequest{
		Agent:      agent,
		Model:      model,
		Fallbacks:  fallbacks,
		ConfigPath: effectiveWSConfigPath(deps),
	})
	if err != nil {
		return controlError("roster.model.error", "apply_failed", err.Error(), nil)
	}
	if deps.Bus != nil {
		deps.Bus.NotifyTopicChanged(TopicRoster)
		deps.Bus.NotifyTopicChanged(TopicConfig)
	}
	return ServerMessage{
		Type:      "roster.model.updated",
		Data:      result,
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}
