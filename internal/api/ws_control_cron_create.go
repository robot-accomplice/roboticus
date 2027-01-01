// Code organization: part of package api, split from ws_control_cron_sessions.go by responsibility to honor the ~500-line cap.
package api

import (
	"context"
	"time"

	"roboticus/internal/api/routes"
	"roboticus/internal/core"
	"roboticus/internal/cronstate"
	"roboticus/internal/pipeline"
)

// controlSurfaceAuthority is what the dashboard's control channel is worth: the same authority
// its turns resolve to (pipeline.AuthorityControlSurface). Cron jobs written here record it.
func controlSurfaceAuthority() core.AuthorityLevel {
	return pipeline.SurfaceAuthority(pipeline.AuthorityControlSurface, core.DefaultClaimSecurityConfig())
}

func handleCronCreateControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID, _ := cmd.Patch[wsFieldRequestID].(string)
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
		ActiveHours:       stringFromPatch(cmd.Patch, "active_hours"),
		CreatorAuthority:  controlSurfaceAuthority(),
	}
	if curCfg := deps.CurrentConfig(); curCfg != nil {
		input.ConfiguredAgentID = curCfg.Agent.ID
	}
	if value, ok := int64FromPatch(cmd.Patch, "schedule_every_ms"); ok {
		input.ScheduleEveryMs = &value
	}
	if value, ok := int64FromPatch(cmd.Patch, "late_window_ms"); ok {
		input.LateWindowMs = value
	}
	if silent := optionalBoolFromPatch(cmd.Patch, "silent"); silent != nil {
		input.Silent = *silent
	}
	if err := routes.CheckCronFeatureDeclared(ctx, cronFeatureGate(deps.Store, deps.CurrentConfig()), input.RequiresFeature); err != nil {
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
		Data:      map[string]any{wsFieldRequestID: requestID, "id": id, "job_id": id},
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}
