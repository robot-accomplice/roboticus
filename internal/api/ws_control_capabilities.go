// Code organization: part of package api, split from ws.go by responsibility to honor the ~500-line cap.
package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"kopos/internal/agentstate"
	"kopos/internal/channelstate"
	"kopos/internal/core"
	"kopos/internal/db"
	"kopos/internal/llm"
	"kopos/internal/mcpstate"
	"kopos/internal/skillstate"
	"kopos/internal/themestate"
	"time"

	"github.com/rs/zerolog/log"
)

func handleDeadLetterReplayControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID, _ := cmd.Patch["request_id"].(string)
	result, err := channelstate.ReplayDeadLetter(ctx, deps.Store, stringFromPatch(cmd.Patch, "id"))
	if errors.Is(err, sql.ErrNoRows) {
		return controlErrorWithRequest("dead_letter.replay.error", "not_found", "dead-letter entry not found", nil, requestID)
	}
	if err != nil {
		return controlErrorWithRequest("dead_letter.replay.error", "replay_failed", err.Error(), nil, requestID)
	}
	if deps.Bus != nil {
		deps.Bus.NotifyTopicChanged(TopicChannels)
	}
	return ServerMessage{
		Type:      "dead_letter.replay.response",
		Data:      controlResponseData(requestID, result),
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

func handleMCPCatalogListControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID, _ := cmd.Patch["request_id"].(string)
	result := mcpstate.ReadCatalog(ctx, deps.CurrentConfig())
	return ServerMessage{
		Type:      "mcp.catalog.list.response",
		Data:      controlResponseData(requestID, result),
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

func handleMCPServerTestControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID, _ := cmd.Patch["request_id"].(string)
	result, err := mcpstate.TestServer(ctx, deps.CurrentConfig(), stringFromPatch(cmd.Patch, "name"))
	if errors.Is(err, mcpstate.ErrServerNotFound) {
		return controlErrorWithRequest("mcp.server.test.error", "not_found", "MCP server not found", nil, requestID)
	}
	if err != nil {
		return controlErrorWithRequest("mcp.server.test.error", "test_failed", err.Error(), nil, requestID)
	}
	return ServerMessage{
		Type:      "mcp.server.test.response",
		Data:      controlResponseData(requestID, result),
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

func handleMCPToolsRefreshControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID, _ := cmd.Patch["request_id"].(string)
	result, err := mcpstate.RefreshTools(ctx, deps.MCP, deps.MCPSurface, stringFromPatch(cmd.Patch, "name"))
	if errors.Is(err, mcpstate.ErrMCPUnavailable) {
		return controlErrorWithRequest("mcp.tools.refresh.error", "unavailable", "MCP runtime unavailable", nil, requestID)
	}
	if errors.Is(err, mcpstate.ErrNotConnected) {
		return controlErrorWithRequest("mcp.tools.refresh.error", "not_connected", err.Error(), nil, requestID)
	}
	if err != nil {
		return controlErrorWithRequest("mcp.tools.refresh.error", "refresh_failed", err.Error(), nil, requestID)
	}
	if deps.Bus != nil {
		deps.Bus.NotifyTopicChanged(TopicMCP)
	}
	return ServerMessage{
		Type:      "mcp.tools.refresh.response",
		Data:      controlResponseData(requestID, result),
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

// handleProvisionEmbedderControl pulls the local embedding model if missing and
// rebinds the shared embedder in place, returning the new honest tier. The
// dashboard uses this WebSocket control seam instead of a direct internal-API
// fetch (which the dashboard runtime-blocks); reprovision is a potentially slow
// model pull, handled synchronously like skill.catalog.install.
func handleProvisionEmbedderControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID, _ := cmd.Patch["request_id"].(string)
	if deps.ReprovisionEmbedder == nil {
		return controlErrorWithRequest("models.provision-embedder.error", "provision_unavailable", "embedder provisioning is unavailable", nil, requestID)
	}
	tier, err := deps.ReprovisionEmbedder(ctx)
	if err != nil {
		return controlErrorWithRequest("models.provision-embedder.error", "provision_failed", err.Error(), nil, requestID)
	}
	if deps.Bus != nil {
		deps.Bus.NotifyTopicChanged(TopicAgentStatus)
	}
	return ServerMessage{
		Type:      "models.provision-embedder.response",
		Data:      map[string]any{"request_id": requestID, "embedding": tier},
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

// handleLocalChatHostSetControl enables the bundled local chat host and pins it to
// a catalog tier chosen on the Models page. It persists the SHA-pinned GGUF via the
// canonical core.SetLocalChatHostModel; the switch is effective on restart (the
// model auto-downloads + SHA-verifies then), so the response flags restart_required.
func handleLocalChatHostSetControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID, _ := cmd.Patch["request_id"].(string)
	id := stringFromPatch(cmd.Patch, "id")
	model, ok := llm.ChatModelByID(id)
	if !ok {
		return controlErrorWithRequest("local_runtime.set_model.error", "unknown_model", "unknown local chat model: "+id, nil, requestID)
	}
	if deps.Store == nil {
		return controlErrorWithRequest("local_runtime.set_model.error", "store_unavailable", "state store unavailable", nil, requestID)
	}
	if deps.CurrentConfig() == nil {
		return controlErrorWithRequest("local_runtime.set_model.error", "config_unavailable", "configuration unavailable", nil, requestID)
	}
	// Download with a progress bar, pin after SHA-verify, and activate live (no daemon
	// restart) — the same path as the catalog install, so "Enable & download" is no longer
	// a pin-and-wait-for-restart.
	gg := core.GGUFSpecConfig{
		Repo:     model.GGUF.Repo,
		Revision: model.GGUF.Revision,
		File:     model.GGUF.File,
		SHA256:   model.GGUF.SHA256,
		Size:     model.GGUF.Size,
	}
	spec := llm.GGUFSpec{Repo: gg.Repo, Revision: gg.Revision, File: gg.File, SHA256: gg.SHA256, Size: gg.Size}
	if !startChatModelInstall(deps, spec, gg) {
		return controlErrorWithRequest("local_runtime.set_model.error", "already_downloading", "a model download is already in progress", nil, requestID)
	}
	return ServerMessage{
		Type:      "local_runtime.set_model.response",
		Data:      map[string]any{"request_id": requestID, "id": model.ID, "label": model.Label, "downloading": true, "restart_required": false},
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

// handleLocalChatHostDisableControl turns the bundled local chat host OFF from the
// Models page (preserving the pinned GGUF so re-enabling restores the same model),
// via the canonical core.DisableLocalChatHost. Effective on restart (the chat host
// and router are built once at boot), so the response flags restart_required.
func handleLocalChatHostDisableControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID, _ := cmd.Patch["request_id"].(string)
	if deps.Store == nil {
		return controlErrorWithRequest("local_runtime.disable_model.error", "store_unavailable", "state store unavailable", nil, requestID)
	}
	if _, err := core.DisableLocalChatHost(ctx, deps.Store); err != nil {
		return controlErrorWithRequest("local_runtime.disable_model.error", "disable_failed", err.Error(), nil, requestID)
	}
	// Stop the chat sidecar now so disable takes effect live (no daemon restart).
	if deps.RestartChatSidecar != nil {
		if err := deps.RestartChatSidecar(ctx); err != nil {
			log.Warn().Err(err).Msg("disable chat host: live sidecar stop failed; it will stop on next restart")
		}
	}
	if deps.Bus != nil {
		deps.Bus.NotifyTopicChanged(TopicLocalRuntime)
	}
	return ServerMessage{
		Type:      "local_runtime.disable_model.response",
		Data:      map[string]any{"request_id": requestID, "restart_required": false},
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

// handleModelSetOrderControl persists a reordered routing chain (primary + ordered
// fallbacks) from the Models page via the canonical core.SetModelOrder. Model order
// is immutable at runtime (the router builds at boot), so the response flags
// restart_required.
func handleModelSetOrderControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID, _ := cmd.Patch["request_id"].(string)
	primary := stringFromPatch(cmd.Patch, "primary")
	if primary == "" {
		return controlErrorWithRequest("models.routing.set_order.error", "missing_primary", "a primary model is required", nil, requestID)
	}
	var fallbacks []string
	if arr, ok := cmd.Patch["fallbacks"].([]any); ok {
		for _, v := range arr {
			if s, ok := v.(string); ok && s != "" {
				fallbacks = append(fallbacks, s)
			}
		}
	}
	if deps.Store == nil {
		return controlErrorWithRequest("models.routing.set_order.error", "store_unavailable", "state store unavailable", nil, requestID)
	}
	if _, err := core.SetModelOrder(ctx, deps.Store, primary, fallbacks); err != nil {
		return controlErrorWithRequest("models.routing.set_order.error", "set_failed", err.Error(), nil, requestID)
	}
	if deps.Bus != nil {
		deps.Bus.NotifyTopicChanged(TopicRouting)
	}
	return ServerMessage{
		Type:      "models.routing.set_order.response",
		Data:      map[string]any{"request_id": requestID, "primary": primary, "fallbacks": fallbacks, "restart_required": true},
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

func handleSkillsReloadControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID, _ := cmd.Patch["request_id"].(string)
	if deps.ReloadSkills == nil {
		return controlErrorWithRequest("skills.reload.error", "reload_unavailable", "skills reload is unavailable", nil, requestID)
	}
	if err := deps.ReloadSkills(ctx); err != nil {
		return controlErrorWithRequest("skills.reload.error", "reload_failed", err.Error(), nil, requestID)
	}
	if deps.Bus != nil {
		deps.Bus.NotifyTopicChanged(TopicSkills)
	}
	return ServerMessage{
		Type:      "skills.reload.response",
		Data:      map[string]any{"request_id": requestID, "status": "reloaded"},
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

func handleSkillInstallControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID, _ := cmd.Patch["request_id"].(string)
	result, err := skillstate.InstallFromCatalog(ctx, deps.Store, deps.CurrentConfig(), skillstate.InstallRequest{
		Name:    stringFromPatch(cmd.Patch, "name"),
		Content: stringFromPatch(cmd.Patch, "content"),
	})
	if err != nil {
		return skillMutationError("skill.install.error", err, requestID)
	}
	notifySkillsChanged(deps)
	return ServerMessage{
		Type:      "skill.install.response",
		Data:      skillResponseData(requestID, result),
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

func handleSkillActivateControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID, _ := cmd.Patch["request_id"].(string)
	result, err := skillstate.ActivateCatalogSkill(ctx, deps.Store, stringFromPatch(cmd.Patch, "name"))
	if err != nil {
		return skillMutationError("skill.activate.error", err, requestID)
	}
	notifySkillsChanged(deps)
	return ServerMessage{
		Type:      "skill.activate.response",
		Data:      skillResponseData(requestID, result),
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

func handleSkillUpdateControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID, _ := cmd.Patch["request_id"].(string)
	result, err := skillstate.Update(ctx, deps.Store, stringFromPatch(cmd.Patch, "id"), skillstate.UpdateRequest{
		Description: optionalStringFromPatch(cmd.Patch, "description"),
		RiskLevel:   optionalStringFromPatch(cmd.Patch, "risk_level"),
		Version:     optionalStringFromPatch(cmd.Patch, "version"),
	})
	if err != nil {
		return skillMutationError("skill.update.error", err, requestID)
	}
	notifySkillsChanged(deps)
	return ServerMessage{
		Type:      "skill.update.response",
		Data:      skillResponseData(requestID, result),
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

func handleSkillSourceReadControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID, _ := cmd.Patch["request_id"].(string)
	result, err := skillstate.ReadSource(ctx, deps.Store, deps.CurrentConfig(), stringFromPatch(cmd.Patch, "id"))
	if err != nil {
		return skillMutationError("skill.source.read.error", err, requestID)
	}
	return ServerMessage{
		Type:      "skill.source.read.response",
		Data:      skillResponseData(requestID, result),
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

func handleSkillSourceUpdateControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID, _ := cmd.Patch["request_id"].(string)
	result, err := skillstate.UpdateSource(ctx, deps.Store, deps.CurrentConfig(), skillstate.SourceUpdateRequest{
		ID:      stringFromPatch(cmd.Patch, "id"),
		Content: stringFromPatch(cmd.Patch, "content"),
	})
	if err != nil {
		return skillMutationError("skill.source.update.error", err, requestID)
	}
	notifySkillsChanged(deps)
	return ServerMessage{
		Type:      "skill.source.update.response",
		Data:      skillResponseData(requestID, result),
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

func handleSkillToggleControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID, _ := cmd.Patch["request_id"].(string)
	result, err := skillstate.Toggle(ctx, deps.Store, stringFromPatch(cmd.Patch, "id"))
	if err != nil {
		return skillMutationError("skill.toggle.error", err, requestID)
	}
	notifySkillsChanged(deps)
	return ServerMessage{
		Type:      "skill.toggle.response",
		Data:      skillResponseData(requestID, result),
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

func handleSkillDeleteControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID, _ := cmd.Patch["request_id"].(string)
	result, err := skillstate.Delete(ctx, deps.Store, stringFromPatch(cmd.Patch, "id"))
	if err != nil {
		return skillMutationError("skill.delete.error", err, requestID)
	}
	notifySkillsChanged(deps)
	return ServerMessage{
		Type:      "skill.delete.response",
		Data:      skillResponseData(requestID, result),
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

func handleThemeInstallControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID, _ := cmd.Patch["request_id"].(string)
	theme, err := themestate.InstallCatalogTheme(ctx, deps.Store, deps.CurrentConfig(), stringFromPatch(cmd.Patch, "id"))
	if err != nil {
		return themeMutationError("theme.install.error", err, requestID)
	}
	notifyThemeCatalogChanged(deps)
	return ServerMessage{
		Type:      "theme.install.response",
		Data:      controlResponseData(requestID, theme),
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

func handleThemeUninstallControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID, _ := cmd.Patch["request_id"].(string)
	err := themestate.UninstallCatalogTheme(ctx, deps.Store, stringFromPatch(cmd.Patch, "id"))
	if err != nil {
		return themeMutationError("theme.uninstall.error", err, requestID)
	}
	notifyThemeCatalogChanged(deps)
	return ServerMessage{
		Type:      "theme.uninstall.response",
		Data:      map[string]any{"request_id": requestID, "status": "uninstalled"},
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

func notifyThemeCatalogChanged(deps WSHandlerDeps) {
	if deps.Bus != nil {
		deps.Bus.NotifyTopicChanged(TopicSkills)
		deps.Bus.NotifyTopicChanged(TopicThemes)
	}
}

func themeMutationError(messageType string, err error, requestID string) ServerMessage {
	code := "mutation_failed"
	if errors.Is(err, themestate.ErrInvalidThemeRequest) {
		code = "invalid_request"
	} else if errors.Is(err, themestate.ErrThemeNotFound) {
		code = "not_found"
	} else if errors.Is(err, themestate.ErrBuiltinTheme) {
		code = "builtin_theme"
	}
	return controlErrorWithRequest(messageType, code, err.Error(), nil, requestID)
}

func notifySkillsChanged(deps WSHandlerDeps) {
	if deps.Bus != nil {
		deps.Bus.NotifyTopicChanged(TopicSkills)
	}
}

func skillMutationError(messageType string, err error, requestID string) ServerMessage {
	code := "mutation_failed"
	if errors.Is(err, db.ErrNoRowsAffected) || errors.Is(err, sql.ErrNoRows) {
		code = "not_found"
	}
	return controlErrorWithRequest(messageType, code, err.Error(), nil, requestID)
}

func skillResponseData(requestID string, result any) map[string]any {
	data := map[string]any{"request_id": requestID}
	raw, _ := json.Marshal(result)
	_ = json.Unmarshal(raw, &data)
	return data
}

func handleSubagentCreateControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID, _ := cmd.Patch["request_id"].(string)
	result, err := agentstate.CreateSubagent(ctx, deps.Store, subagentRequestFromPatch(cmd.Patch))
	if err != nil {
		return subagentMutationError("subagent.create.error", err, requestID)
	}
	notifyAgentsChanged(deps)
	return ServerMessage{
		Type:      "subagent.create.response",
		Data:      controlResponseData(requestID, result),
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

func handleSubagentUpdateControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID, _ := cmd.Patch["request_id"].(string)
	name := stringFromPatch(cmd.Patch, "name")
	result, err := agentstate.UpdateSubagent(ctx, deps.Store, name, subagentRequestFromPatch(cmd.Patch))
	if err != nil {
		return subagentMutationError("subagent.update.error", err, requestID)
	}
	notifyAgentsChanged(deps)
	return ServerMessage{
		Type:      "subagent.update.response",
		Data:      controlResponseData(requestID, result),
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

func handleSubagentToggleControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID, _ := cmd.Patch["request_id"].(string)
	result, err := agentstate.ToggleSubagent(ctx, deps.Store, stringFromPatch(cmd.Patch, "name"))
	if err != nil {
		return subagentMutationError("subagent.toggle.error", err, requestID)
	}
	notifyAgentsChanged(deps)
	return ServerMessage{
		Type:      "subagent.toggle.response",
		Data:      controlResponseData(requestID, result),
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

func handleSubagentDeleteControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID, _ := cmd.Patch["request_id"].(string)
	result, err := agentstate.DeleteSubagent(ctx, deps.Store, stringFromPatch(cmd.Patch, "name"))
	if err != nil {
		return subagentMutationError("subagent.delete.error", err, requestID)
	}
	notifyAgentsChanged(deps)
	return ServerMessage{
		Type:      "subagent.delete.response",
		Data:      controlResponseData(requestID, result),
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

func subagentRequestFromPatch(patch map[string]any) agentstate.SubagentMutationRequest {
	return agentstate.SubagentMutationRequest{
		Name:           stringFromPatch(patch, "name"),
		DisplayName:    stringFromPatch(patch, "display_name"),
		Model:          stringFromPatch(patch, "model"),
		Role:           stringFromPatch(patch, "role"),
		Description:    stringFromPatch(patch, "description"),
		FixedSkills:    stringSliceFromAny(patch["fixed_skills"]),
		FallbackModels: stringSliceFromAny(patch["fallback_models"]),
		Enabled:        optionalBoolFromPatch(patch, "enabled"),
	}
}

func notifyAgentsChanged(deps WSHandlerDeps) {
	if deps.Bus != nil {
		deps.Bus.NotifyTopicChanged(TopicRoster)
		deps.Bus.NotifyTopicChanged(TopicSubagents)
	}
}

func subagentMutationError(messageType string, err error, requestID string) ServerMessage {
	code := "mutation_failed"
	if errors.Is(err, db.ErrNoRowsAffected) {
		code = "not_found"
	}
	return controlErrorWithRequest(messageType, code, err.Error(), nil, requestID)
}

func controlResponseData(requestID string, result any) map[string]any {
	data := map[string]any{"request_id": requestID}
	raw, _ := json.Marshal(result)
	_ = json.Unmarshal(raw, &data)
	return data
}
