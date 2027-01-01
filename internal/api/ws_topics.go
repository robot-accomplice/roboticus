package api

import (
	"context"

	"roboticus/internal/agentstate"
	"roboticus/internal/api/routes"
	"roboticus/internal/approvalstate"
	"roboticus/internal/approvalstate/approvaldb"
	"roboticus/internal/breakerview"
	"roboticus/internal/comparisonview"
	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/llm"
	"roboticus/internal/localruntimeview"
	"roboticus/internal/mcpstate"
	"roboticus/internal/mediadevices"
	"roboticus/internal/outboundstate"
	"roboticus/internal/pluginstate"
	"roboticus/internal/providerview"
	"roboticus/internal/routingview"
	"roboticus/internal/statsview"
	"roboticus/internal/statusview"
	"roboticus/internal/themestate"
)

// BuildTopicSnapshots creates snapshot functions for each dashboard topic.
// Topic snapshots must call shared producers directly. HTTP route handlers are
// external integration surfaces, not internal state producers.
func BuildTopicSnapshots(state *AppState) map[string]TopicSnapshotFunc {
	snapshots := make(map[string]TopicSnapshotFunc, 32)

	snapshots[TopicAgentStatus] = func() any {
		return statusview.ReadAgentStatus(state.LLM, state.CurrentConfig(), routes.ProcessStartTime(), state.CurrentEmbeddingTier())
	}

	snapshots[TopicModels] = func() any {
		return providerview.ReadAvailableModels(state.LLM)
	}

	snapshots[TopicLocalRuntime] = func() any {
		var sidecar *localruntimeview.SidecarStatus
		if state.LocalRuntimeStatus != nil {
			sidecar = state.LocalRuntimeStatus()
		}
		// Read the config FRESH from disk so the chat-host card + tier rows reflect a live
		// enable / disable / model switch immediately. The daemon's in-memory config is
		// only hot-reloaded for logging, so using it left the snapshot stale ("off / not
		// set", row still "Enable") after a live activation until a daemon restart.
		cfg := state.CurrentConfig()
		if fresh, err := core.LoadConfigFromFile(core.ConfigFilePath()); err == nil {
			cfg = &fresh
		}
		// The hardware recommendation honors the operator's metascore weights (quality vs
		// speed/cost), not just "biggest that fits". Default weights -> largest fitting tier.
		weights := llm.DefaultRoutingWeights()
		if state.LLM != nil {
			if r := state.LLM.Router(); r != nil {
				weights = r.GetRoutingWeights()
			}
		}
		snap := localruntimeview.ReadLocalRuntime(context.Background(), cfg, sidecar, weights)
		// Live download state ({repo, file, pct, status, started_at, error}) so the Models
		// page shows the progress bar + elapsed time / failure.
		if dl := chatDownloads.snapshot(); dl != nil {
			snap["chat_download"] = dl
		}
		return snap
	}

	snapshots[TopicComparison] = func() any {
		// Routable candidates (provider/model) so unscored ones are still listed (visible
		// + exercisable), not hidden until benchmarked.
		var candidates []string
		if state.LLM != nil {
			if r := state.LLM.Router(); r != nil {
				for _, t := range r.Targets() {
					candidates = append(candidates, t.Provider+"/"+t.Model)
				}
			}
		}
		snap := comparisonview.ReadComparison(context.Background(), state.Store, candidates)
		// Per-model run state: {model, done, total, status, error} — drives the
		// Comparison progress bar and surfaces a failed run's reason.
		snap["running"] = exerciseRuns.snapshot()
		return snap
	}

	snapshots[TopicRoster] = func() any {
		return agentstate.ReadRoster(context.Background(), state.Store, state.CurrentConfig())
	}

	snapshots[TopicSubagents] = buildSubagentsSnapshot(state)

	snapshots[TopicApprovals] = func() any {
		// The database is the source of truth. The dashboard read memory only, so after a
		// restart it showed an empty queue while live rows counted down to timeout.
		var src approvalstate.PendingSource
		if state.Store != nil {
			src = approvaldb.New(state.Store)
		}
		return approvalstate.ReadApprovals(context.Background(), state.Approvals, src, "")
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

	// The outbound queue's operator view. It reports the dead letters, because those are the
	// writes that need a person; the counts beside them say whether the rest of the queue moves.
	snapshots[TopicOutbound] = func() any {
		view, err := outboundstate.ReadQueue(context.Background(), state.Store, db.OutboundDeadLetter, db.DefaultOutboundListLimit)
		if err != nil {
			return map[string]any{"error": err.Error(), "writes": []any{}}
		}
		return view
	}

	snapshots[TopicWallet] = buildWalletSnapshot(state)

	snapshots[TopicServices] = buildServicesSnapshot(state)

	snapshots[TopicBreakers] = func() any {
		return breakerview.ReadStatus(state.LLM)
	}

	// Composite stats snapshot.
	snapshots[TopicStats] = buildStatsSnapshot(state)

	snapshots[TopicTraces] = buildTracesSnapshot(state)

	snapshots[TopicLogs] = buildLogsSnapshot(state)

	snapshots[TopicMCP] = func() any {
		return mcpstate.ReadServers(state.CurrentConfig(), state.MCP)
	}

	// Routing composite.
	snapshots[TopicRouting] = func() any {
		return map[string]any{
			"breakers":    breakerview.ReadRoutingBreakers(state.LLM),
			"diagnostics": routingview.ReadDiagnostics(context.Background(), state.Store, state.CurrentConfig(), state.LLM),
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
		if cfg := state.CurrentConfig(); cfg != nil {
			selected["audio_input"] = cfg.Voice.InputDeviceID
			selected["audio_output"] = cfg.Voice.OutputDeviceID
			selected["video_input"] = cfg.Camera.DefaultDeviceID
		}
		return map[string]any{
			"devices":  inventory.Devices,
			"selected": selected,
		}
	}

	snapshots[TopicRecommendations] = func() any {
		payload, err := statsview.ReadRecommendations(context.Background(), state.Store, "")
		if err != nil {
			return map[string]any{"error": err.Error(), "recommendations": []any{}, "count": 0}
		}
		return payload
	}

	return snapshots
}
