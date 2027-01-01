// Code organization: RBAC dashboard control handlers, split from ws_control_dispatch.go
// by responsibility to honor the ~500-line cap.
package api

import (
	"context"
	"time"

	"roboticus/internal/core"
	"roboticus/internal/db"
)

// rbacDashboardActor is the audit actor recorded for RBAC writes issued from the
// dashboard. The WS control surface is already operator-gated at the connection level
// (localhost, or the API key or a valid ticket — see DecideAccess), so a
// control that reaches a handler is an operator action; this names it in the audit.
const rbacDashboardActor = "dashboard"

// rbacResponse builds a success ServerMessage of the given type, echoing request_id for
// client correlation (the dashboard correlates control replies by request_id).
func rbacResponse(msgType, requestID string, data map[string]any) ServerMessage {
	if data == nil {
		data = map[string]any{}
	}
	data[wsFieldRequestID] = requestID
	return ServerMessage{Type: msgType, Data: data, Timestamp: time.Now().UTC().Format(time.RFC3339)}
}

// handleRBACSnapshotControl returns everything the dashboard Access tab renders: managed
// users (with role, derived authority, and identity bindings), the stored per-role tool
// policies, and the packaged presets an operator can grant.
func handleRBACSnapshotControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID := stringFromPatch(cmd.Patch, wsFieldRequestID)
	if deps.Store == nil {
		return controlErrorWithRequest(wsEvtRBACAccessSnapshotError, wsErrStoreUnavailable, wsMsgIdentityStoreUnavailable, nil, requestID)
	}
	repo := db.NewRBACRepository(deps.Store)

	users, err := repo.ListUsers(ctx)
	if err != nil {
		return controlErrorWithRequest(wsEvtRBACAccessSnapshotError, wsErrListFailed, err.Error(), nil, requestID)
	}
	userViews := make([]map[string]any, 0, len(users))
	for _, u := range users {
		_, bindings, _, err := repo.ShowUser(ctx, u.ID)
		if err != nil {
			return controlErrorWithRequest(wsEvtRBACAccessSnapshotError, wsErrListFailed, err.Error(), nil, requestID)
		}
		bviews := make([]map[string]any, 0, len(bindings))
		for _, b := range bindings {
			bviews = append(bviews, map[string]any{"channel": b.Channel, "sender_id": b.SenderID})
		}
		userViews = append(userViews, map[string]any{
			"id":        u.ID,
			"name":      u.Name,
			"role":      u.Role,
			"authority": core.RoleToAuthority(u.Role).String(),
			"bindings":  bviews,
		})
	}

	policies, err := repo.ListRoleToolPolicies(ctx)
	if err != nil {
		return controlErrorWithRequest(wsEvtRBACAccessSnapshotError, wsErrListFailed, err.Error(), nil, requestID)
	}
	polViews := make([]map[string]any, 0, len(policies))
	for _, p := range policies {
		polViews = append(polViews, map[string]any{"role": p.Role, "mode": p.Mode, "tools": p.Tools})
	}

	presets := core.RolePresets()
	presetViews := make([]map[string]any, 0, len(presets))
	for _, p := range presets {
		presetViews = append(presetViews, map[string]any{
			"name":        p.Name,
			"authority":   p.Authority.String(),
			"description": p.Description,
			"mode":        p.PolicyMode,
			"tools":       p.PolicyTools,
		})
	}

	return rbacResponse("rbac.access.snapshot.response", requestID, map[string]any{
		"users":    userViews,
		"policies": polViews,
		"presets":  presetViews,
		"roles":    []string{core.RoleOperator, core.RolePeer, core.RoleExternal},
	})
}

// handleRBACGrantControl binds a (channel, sender_id) identity to a role or preset and,
// for a preset, seeds its starting tool policy (shared InstallPresetPolicy). Mirrors the
// CLI `user grant-preset` and the in-chat /grant, from the dashboard.
func handleRBACGrantControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID := stringFromPatch(cmd.Patch, wsFieldRequestID)
	if deps.Store == nil {
		return controlErrorWithRequest(wsEvtRBACGrantError, wsErrStoreUnavailable, wsMsgIdentityStoreUnavailable, nil, requestID)
	}
	channel := stringFromPatch(cmd.Patch, "channel")
	senderID := stringFromPatch(cmd.Patch, "sender_id")
	role := stringFromPatch(cmd.Patch, "role")
	if channel == "" || senderID == "" || role == "" {
		return controlErrorWithRequest(wsEvtRBACGrantError, wsErrInvalidRequest, "channel, sender_id, and role are required", nil, requestID)
	}
	if !core.IsGrantableRole(role) {
		return controlErrorWithRequest(wsEvtRBACGrantError, "unknown_role", "unknown role or preset: "+role, nil, requestID)
	}
	repo := db.NewRBACRepository(deps.Store)
	if err := repo.GrantRoleAtomic(ctx, channel, senderID, role, rbacDashboardActor); err != nil {
		return controlErrorWithRequest(wsEvtRBACGrantError, "grant_failed", err.Error(), nil, requestID)
	}
	// The grant committed; a preset-policy problem is surfaced, never swallowed.
	outcome, err := repo.InstallPresetPolicy(ctx, role, rbacDashboardActor)
	if err != nil {
		return rbacResponse("rbac.grant.response", requestID, map[string]any{
			"granted": true, "channel": channel, "sender_id": senderID, "role": role,
			"policy": "error", "warning": "role granted, but its tool policy failed to install: " + err.Error(),
		})
	}
	return rbacResponse("rbac.grant.response", requestID, map[string]any{
		"granted": true, "channel": channel, "sender_id": senderID, "role": role,
		"policy": presetPolicyLabel(outcome),
	})
}

// presetPolicyLabel renders a PresetPolicyOutcome for the dashboard.
func presetPolicyLabel(o db.PresetPolicyOutcome) string {
	switch o {
	case db.PresetPolicyInstalled:
		return "installed"
	case db.PresetPolicyKeptExisting:
		return "kept-existing"
	default:
		return "none"
	}
}

// handleRBACRolePolicySetControl sets or clears a role's tool policy. A purely-restrictive
// overlay on authority gating (see core.RoleToolPolicy) — it can only forbid tools.
func handleRBACRolePolicySetControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID := stringFromPatch(cmd.Patch, wsFieldRequestID)
	if deps.Store == nil {
		return controlErrorWithRequest(wsEvtRBACRolePolicySetError, wsErrStoreUnavailable, wsMsgIdentityStoreUnavailable, nil, requestID)
	}
	role := stringFromPatch(cmd.Patch, "role")
	if role == "" {
		return controlErrorWithRequest(wsEvtRBACRolePolicySetError, wsErrInvalidRequest, "role is required", nil, requestID)
	}
	repo := db.NewRBACRepository(deps.Store)

	if shouldClear := optionalBoolFromPatch(cmd.Patch, "clear"); shouldClear != nil && *shouldClear {
		if err := repo.ClearRoleToolPolicy(ctx, role, rbacDashboardActor); err != nil {
			return controlErrorWithRequest(wsEvtRBACRolePolicySetError, "clear_failed", err.Error(), nil, requestID)
		}
		return rbacResponse("rbac.role_policy.set.response", requestID, map[string]any{"role": role, "cleared": true})
	}

	mode := stringFromPatch(cmd.Patch, "mode")
	if !core.ValidRoleToolPolicyMode(mode) {
		return controlErrorWithRequest(wsEvtRBACRolePolicySetError, "invalid_mode", "mode must be "+core.RoleToolPolicyDeny+" or "+core.RoleToolPolicyAllow, nil, requestID)
	}
	tools := stringSliceFromAny(cmd.Patch["tools"])
	if len(tools) == 0 {
		return controlErrorWithRequest(wsEvtRBACRolePolicySetError, wsErrInvalidRequest, "at least one tool is required (use clear to remove the policy)", nil, requestID)
	}
	if err := repo.SetRoleToolPolicy(ctx, role, mode, tools, rbacDashboardActor); err != nil {
		return controlErrorWithRequest(wsEvtRBACRolePolicySetError, "set_failed", err.Error(), nil, requestID)
	}
	return rbacResponse("rbac.role_policy.set.response", requestID, map[string]any{"role": role, "mode": mode, "tools": tools})
}

// handleRBACUserRemoveControl deletes a managed user (cascading its bindings and role).
func handleRBACUserRemoveControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID := stringFromPatch(cmd.Patch, wsFieldRequestID)
	if deps.Store == nil {
		return controlErrorWithRequest(wsEvtRBACUserRemoveError, wsErrStoreUnavailable, wsMsgIdentityStoreUnavailable, nil, requestID)
	}
	userID := stringFromPatch(cmd.Patch, "user_id")
	if userID == "" {
		return controlErrorWithRequest(wsEvtRBACUserRemoveError, wsErrInvalidRequest, "user_id is required", nil, requestID)
	}
	if err := db.NewRBACRepository(deps.Store).RemoveUser(ctx, userID, rbacDashboardActor); err != nil {
		return controlErrorWithRequest(wsEvtRBACUserRemoveError, "remove_failed", err.Error(), nil, requestID)
	}
	return rbacResponse("rbac.user.remove.response", requestID, map[string]any{"removed": true, "user_id": userID})
}
