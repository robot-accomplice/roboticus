package api

import (
	"context"

	"roboticus/internal/agentstate"
	"roboticus/internal/api/routes"
	"roboticus/internal/approvalstate"
	"roboticus/internal/breakerstate"
	"roboticus/internal/mcpstate"
	"roboticus/internal/mediadevices"
	"roboticus/internal/pluginstate"
	"roboticus/internal/providerstate"
	"roboticus/internal/routingstate"
	"roboticus/internal/statsstate"
	"roboticus/internal/statusstate"
	"roboticus/internal/themestate"
)

// BuildTopicSnapshots creates snapshot functions for each dashboard topic.
// Topic snapshots must call shared producers directly. HTTP route handlers are
// external integration surfaces, not internal state producers.
func BuildTopicSnapshots(state *AppState) map[string]TopicSnapshotFunc {
	snapshots := make(map[string]TopicSnapshotFunc, 32)

	snapshots[TopicAgentStatus] = func() any {
		return statusstate.ReadAgentStatus(state.LLM, state.Config, routes.ProcessStartTime(), state.CurrentEmbeddingTier())
	}

	snapshots[TopicModels] = func() any {
		return providerstate.ReadAvailableModels(state.LLM)
	}

	snapshots[TopicRoster] = func() any {
		return agentstate.ReadRoster(context.Background(), state.Store, state.Config)
	}

	snapshots[TopicSubagents] = buildSubagentsSnapshot(state)

	snapshots[TopicApprovals] = func() any {
		return approvalstate.ReadApprovals(state.Approvals, "")
	}

	snapshots[TopicAgency] = buildAgencySnapshot(state)

	snapshots[TopicTaskBoard] = buildTaskBoardSnapshot(state)

	snapshots[TopicWorkspace] = buildWorkspaceSnapshot(state)

	snapshots[TopicSessions] = buildSessionsSnapshot(state)

	snapshots[TopicCron] = buildCronSnapshot(state)

	snapshots[TopicSkills] = buildSkillsSnapshot(state)

	snapshots[TopicMemory] = buildMemorySnapshot(state)

	snapshots[TopicPlugins] = func() any {
		return map[string]any{"plugins": pluginstate.ListRegistry(state.Plugins)}
	}

	snapshots[TopicConfig] = buildConfigSnapshot(state)

	snapshots[TopicChannels] = buildChannelsSnapshot(state)

	snapshots[TopicWallet] = buildWalletSnapshot(state)

	snapshots[TopicServices] = buildServicesSnapshot(state)

	snapshots[TopicBreakers] = func() any {
		return breakerstate.ReadStatus(state.LLM)
	}

	// Composite stats snapshot.
	snapshots[TopicStats] = buildStatsSnapshot(state)

	snapshots[TopicTraces] = buildTracesSnapshot(state)

	snapshots[TopicMCP] = func() any {
		return mcpstate.ReadServers(state.Config, state.MCP)
	}

	// Routing composite.
	snapshots[TopicRouting] = func() any {
		return map[string]any{
			"breakers":    breakerstate.ReadRoutingBreakers(state.LLM),
			"diagnostics": routingstate.ReadDiagnostics(context.Background(), state.Store, state.Config, state.LLM),
		}
	}

	snapshots[TopicThemes] = func() any {
		return map[string]any{"themes": themestate.Catalog(context.Background(), state.Store)}
	}

	snapshots[TopicMediaDevices] = func() any {
		opts := mediadevices.Options{}
		inventory, err := mediadevices.DefaultService(opts).List(context.Background(), opts)
		if err != nil {
			return map[string]any{
				"error":   err.Error(),
				"devices": []any{},
			}
		}
		selected := map[string]string{}
		if state != nil && state.Config != nil {
			selected["audio_input"] = state.Config.Voice.InputDeviceID
			selected["audio_output"] = state.Config.Voice.OutputDeviceID
			selected["video_input"] = state.Config.Camera.DefaultDeviceID
		}
		return map[string]any{
			"devices":  inventory.Devices,
			"selected": selected,
		}
	}

	snapshots[TopicRecommendations] = func() any {
		payload, err := statsstate.ReadRecommendations(context.Background(), state.Store, "")
		if err != nil {
			return map[string]any{"error": err.Error(), "recommendations": []any{}, "count": 0}
		}
		return payload
	}

	return snapshots
}
