package api

import (
	"context"

	"roboticus/internal/agencystate"
	"roboticus/internal/agentstate"
	"roboticus/internal/api/routes"
	"roboticus/internal/approvalstate"
	"roboticus/internal/breakerstate"
	"roboticus/internal/catalogstate"
	"roboticus/internal/channelstate"
	"roboticus/internal/configstate"
	"roboticus/internal/core"
	"roboticus/internal/cronstate"
	"roboticus/internal/mcpstate"
	"roboticus/internal/mediadevices"
	"roboticus/internal/memorystate"
	"roboticus/internal/pluginstate"
	"roboticus/internal/providerstate"
	"roboticus/internal/routingstate"
	"roboticus/internal/skillstate"
	"roboticus/internal/statsstate"
	"roboticus/internal/statusstate"
	"roboticus/internal/themestate"
	"roboticus/internal/tracestate"
	"roboticus/internal/walletstate"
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

	snapshots[TopicSubagents] = func() any {
		payload, err := agentstate.ReadSubagents(context.Background(), state.Store)
		if err != nil {
			return map[string]any{"error": err.Error(), "agents": []any{}}
		}
		return payload
	}

	snapshots[TopicApprovals] = func() any {
		return approvalstate.ReadApprovals(state.Approvals, "")
	}

	snapshots[TopicAgency] = func() any {
		snapshot, err := agencystate.BuildSnapshot(context.Background(), state.Store, state.Config)
		if err != nil {
			return map[string]any{"error": err.Error(), "recent_decisions": []any{}}
		}
		return snapshot
	}

	snapshots[TopicWorkspace] = func() any {
		payload, err := routes.BuildWorkspaceStatePayload(
			context.Background(),
			state.Store,
			state.Config,
		)
		if err != nil {
			payload["compatibility_status"] = "degraded"
			payload["error"] = err.Error()
		}
		return payload
	}

	snapshots[TopicSessions] = func() any {
		payload, err := routes.BuildSessionsPayload(context.Background(), state.Store, routes.SessionListOptions{})
		if err != nil {
			return map[string]any{"error": err.Error(), "sessions": []any{}}
		}
		return payload
	}

	snapshots[TopicCron] = func() any {
		jobs, err := cronstate.ReadJobs(context.Background(), state.Store)
		if err != nil {
			jobs = map[string]any{"error": err.Error(), "jobs": []any{}}
		}
		runs, err := cronstate.ReadRuns(context.Background(), state.Store, 5000)
		if err != nil {
			runs = map[string]any{"error": err.Error(), "runs": []any{}}
		}
		return map[string]any{
			"jobs": jobs["jobs"],
			"runs": runs["runs"],
		}
	}

	snapshots[TopicSkills] = func() any {
		skills, err := skillstate.List(context.Background(), state.Store)
		if err != nil {
			return map[string]any{"error": err.Error(), "skills": []any{}}
		}
		return map[string]any{
			"skills":  skills,
			"catalog": catalogstate.ReadSkillsCatalog(context.Background(), state.Store, state.Plugins, state.Config),
		}
	}

	snapshots[TopicMemory] = func() any {
		ctx := context.Background()
		payload := map[string]any{}
		analytics, err := memorystate.Analytics(ctx, state.Store, 24)
		if err != nil {
			payload["analytics_error"] = err.Error()
			analytics = map[string]any{}
		}
		working, err := memorystate.ReadWorking(ctx, state.Store, "", 100)
		if err != nil {
			payload["working_error"] = err.Error()
			working = map[string]any{"entries": []any{}}
		}
		episodic, err := memorystate.ReadEpisodic(ctx, state.Store, 100)
		if err != nil {
			payload["episodic_error"] = err.Error()
			episodic = map[string]any{"entries": []any{}}
		}
		semantic, err := memorystate.ReadSemantic(ctx, state.Store, "", 200)
		if err != nil {
			payload["semantic_error"] = err.Error()
			semantic = map[string]any{"entries": []any{}}
		}
		categories, err := memorystate.Categories(ctx, state.Store)
		if err != nil {
			payload["categories_error"] = err.Error()
			categories = map[string]any{"categories": []any{}}
		}
		payload["analytics"] = analytics
		payload["working"] = working
		payload["episodic"] = episodic
		payload["semantic"] = semantic
		payload["categories"] = categories["categories"]
		return payload
	}

	snapshots[TopicPlugins] = func() any {
		return map[string]any{"plugins": pluginstate.ListRegistry(state.Plugins)}
	}

	snapshots[TopicConfig] = func() any {
		payload := map[string]any{
			"config":       configstate.ReadConfigView(state.Config, state.Keystore),
			"capabilities": configstate.ReadCapabilities(),
			"schema":       configstate.BuildSchema(state.Config),
			"keystore":     configstate.ReadKeystoreStatus(state.Keystore),
		}
		raw, err := core.ReadConfigRaw()
		if err != nil {
			payload["raw_error"] = err.Error()
			payload["raw"] = ""
		} else {
			payload["raw"] = string(raw)
		}
		return payload
	}

	snapshots[TopicChannels] = func() any {
		deadLetters, err := channelstate.ReadDeadLetters(context.Background(), state.Store, 50)
		if err != nil {
			return map[string]any{
				"channels":     channelstate.Channels(state.Config, state.Keystore),
				"dead_letters": []any{},
				"error":        err.Error(),
			}
		}
		return map[string]any{
			"channels":     channelstate.Channels(state.Config, state.Keystore),
			"dead_letters": deadLetters.Entries,
			"count":        deadLetters.Count,
		}
	}

	snapshots[TopicWallet] = func() any {
		balance, balanceErr := walletstate.ReadBalance(context.Background(), state.Store)
		address, addressErr := walletstate.ReadAddress(context.Background(), state.Store)
		payload := map[string]any{
			"balance": balance,
			"address": address,
		}
		if balanceErr != nil {
			payload["balance_error"] = balanceErr.Error()
		}
		if addressErr != nil {
			payload["address_error"] = addressErr.Error()
		}
		return payload
	}

	snapshots[TopicServices] = func() any {
		swaps, swapsErr := walletstate.ReadSwaps(context.Background(), state.Store)
		if swapsErr != nil {
			swaps = map[string]any{"error": swapsErr.Error(), "swap_tasks": []any{}}
		}
		taxPayouts, taxPayoutsErr := walletstate.ReadTaxPayouts(context.Background(), state.Store)
		if taxPayoutsErr != nil {
			taxPayouts = map[string]any{"error": taxPayoutsErr.Error(), "tax_tasks": []any{}}
		}
		return map[string]any{
			"swaps":       swaps,
			"tax_payouts": taxPayouts,
		}
	}

	snapshots[TopicBreakers] = func() any {
		return breakerstate.ReadStatus(state.LLM)
	}

	// Composite stats snapshot.
	snapshots[TopicStats] = func() any {
		costs, costErr := statsstate.ReadCosts(context.Background(), state.Store, 500)
		if costErr != nil {
			costs = map[string]any{"error": costErr.Error(), "costs": []any{}}
		}
		cache, cacheErr := statsstate.ReadCacheStats(context.Background(), state.Store)
		if cacheErr != nil {
			cache = map[string]any{"error": cacheErr.Error(), "cached_entries": int64(0), "hit_rate": 0.0}
		}
		timeseries, timeseriesErr := statsstate.ReadTimeseries(context.Background(), state.Store, 7)
		if timeseriesErr != nil {
			timeseries = map[string]any{"error": timeseriesErr.Error(), "labels": []any{}, "series": map[string]any{}}
		}
		throttle, throttleErr := statsstate.ReadThrottleStats(context.Background(), state.Store, 24)
		if throttleErr != nil {
			throttle = map[string]any{"error": throttleErr.Error(), "period_hours": 24, "total_events": int64(0)}
		}
		transactions, transactionsErr := statsstate.ReadTransactions(context.Background(), state.Store, 50)
		if transactionsErr != nil {
			transactions = map[string]any{"error": transactionsErr.Error(), "transactions": []any{}}
		}
		efficiency, efficiencyErr := statsstate.ReadEfficiency(context.Background(), state.Store, "")
		if efficiencyErr != nil {
			efficiency = map[string]any{"error": efficiencyErr.Error(), "cache_hit_rate": 0.0}
		}
		modelSelections, modelSelectionsErr := statsstate.ReadModelSelections(context.Background(), state.Store, 50)
		if modelSelectionsErr != nil {
			modelSelections = map[string]any{"error": modelSelectionsErr.Error(), "events": []any{}}
		}
		return map[string]any{
			"costs":              costs,
			"cache":              cache,
			"timeseries":         timeseries,
			"throttle":           throttle,
			"transactions":       transactions,
			"capacity":           statsstate.ReadCapacity(state.LLM),
			"efficiency":         efficiency,
			"model_selections":   modelSelections,
			"exercise_runs":      statsstate.ReadExerciseRuns(context.Background(), state.Store, 20),
			"exercise_scorecard": statsstate.ReadExerciseScorecard(context.Background(), state.Store),
		}
	}

	snapshots[TopicTraces] = func() any {
		observability, observabilityErr := tracestate.ListObservabilityTraces(context.Background(), state.Store, 50, 0)
		if observabilityErr != nil {
			observability = map[string]any{"error": observabilityErr.Error(), "traces": []any{}}
		}
		raw, rawErr := tracestate.ListTraces(context.Background(), state.Store, 50)
		if rawErr != nil {
			raw = map[string]any{"error": rawErr.Error(), "traces": []any{}}
		}
		delegationOutcomes, delegationOutcomesErr := tracestate.ListDelegationOutcomes(context.Background(), state.Store, 50)
		if delegationOutcomesErr != nil {
			delegationOutcomes = map[string]any{"error": delegationOutcomesErr.Error(), "outcomes": []any{}}
		}
		delegationStats, delegationStatsErr := tracestate.DelegationStats(context.Background(), state.Store)
		if delegationStatsErr != nil {
			delegationStats = map[string]any{"error": delegationStatsErr.Error()}
		}
		payload := map[string]any{
			"raw":           raw,
			"observability": observability,
			"delegation": map[string]any{
				"outcomes": delegationOutcomes,
				"stats":    delegationStats,
			},
		}
		if traces, ok := observability["traces"]; ok {
			payload["traces"] = traces
		}
		if payload["traces"] == nil {
			payload["traces"] = raw["traces"]
		}
		return payload
	}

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
