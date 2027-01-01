package api

import (
	"context"

	"roboticus/internal/agencystate"
	"roboticus/internal/agentstate"
	"roboticus/internal/api/routes"
	"roboticus/internal/catalogstate"
	"roboticus/internal/channel"
	"roboticus/internal/channelstate"
	"roboticus/internal/configstate"
	"roboticus/internal/core"
	"roboticus/internal/cronstate"
	"roboticus/internal/db"
	"roboticus/internal/memorystate"
	"roboticus/internal/skillstate"
	"roboticus/internal/statsview"
	"roboticus/internal/tracestate"
	"roboticus/internal/walletstate"
)

// buildSubagentsSnapshot returns the snapshot generator for the subagents topic.
func buildSubagentsSnapshot(state *AppState) TopicSnapshotFunc {
	return func() any {
		payload, err := agentstate.ReadSubagents(context.Background(), state.Store)
		if err != nil {
			return map[string]any{"error": err.Error(), "agents": []any{}}
		}
		return payload
	}
}

// buildTaskBoardSnapshot returns the snapshot generator for the agent task board
// topic. It groups the durable tasks table into lanes (Agent Work | Durable) x
// status columns, bounded to BoardServerWindowDays of terminal history so the
// live payload stays small; finer age + source filtering happens client-side.
func buildTaskBoardSnapshot(state *AppState) TopicSnapshotFunc {
	return func() any {
		repo := db.NewTaskBoardRepository(state.Store)
		snap, err := repo.BoardSnapshot(context.Background(), db.BoardFilters{
			CompletedMaxAgeDays: db.BoardServerWindowDays,
		})
		if err != nil {
			return db.BoardSnapshot{Lanes: []db.BoardLane{}, Sources: []string{}}
		}
		return snap
	}
}

// buildAgencySnapshot returns the snapshot generator for the agency topic.
func buildAgencySnapshot(state *AppState) TopicSnapshotFunc {
	return func() any {
		snapshot, err := agencystate.BuildSnapshot(context.Background(), state.Store, state.CurrentConfig())
		if err != nil {
			return map[string]any{"error": err.Error(), "recent_decisions": []any{}}
		}
		return snapshot
	}
}

// buildWorkspaceSnapshot returns the snapshot generator for the workspace topic.
func buildWorkspaceSnapshot(state *AppState) TopicSnapshotFunc {
	return func() any {
		payload, err := routes.BuildWorkspaceStatePayload(
			context.Background(),
			state.Store,
			state.CurrentConfig(),
		)
		if err != nil {
			payload["compatibility_status"] = "degraded"
			payload["error"] = err.Error()
		}
		return payload
	}
}

// buildSessionsSnapshot returns the snapshot generator for the sessions topic.
func buildSessionsSnapshot(state *AppState) TopicSnapshotFunc {
	return func() any {
		payload, err := routes.BuildSessionsPayload(context.Background(), state.Store, routes.SessionListOptions{})
		if err != nil {
			return map[string]any{"error": err.Error(), "sessions": []any{}}
		}
		return payload
	}
}

// buildSkillsSnapshot returns the snapshot generator for the skills topic.
func buildSkillsSnapshot(state *AppState) TopicSnapshotFunc {
	return func() any {
		skills, err := skillstate.List(context.Background(), state.Store)
		if err != nil {
			return map[string]any{"error": err.Error(), "skills": []any{}}
		}
		return map[string]any{
			"skills":  skills,
			"catalog": catalogstate.ReadSkillsCatalog(context.Background(), state.Store, state.Plugins, state.CurrentConfig()),
		}
	}
}

// buildCronSnapshot returns the snapshot generator for the cron topic.
func buildCronSnapshot(state *AppState) TopicSnapshotFunc {
	return func() any {
		jobs, err := cronstate.ReadJobs(context.Background(), state.Store)
		if err != nil {
			jobs = map[string]any{"error": err.Error(), "jobs": []any{}}
		}
		runs, err := cronstate.ReadRuns(context.Background(), db.QuerierOrNil(state.Store), 5000)
		if err != nil {
			runs = map[string]any{"error": err.Error(), "runs": []any{}}
		}
		return map[string]any{
			"jobs":        jobs["jobs"],
			"runs":        runs["runs"],
			"system_jobs": configstate.EnumerateSystemJobs(state.CurrentConfig()),
		}
	}
}

// buildMemorySnapshot returns the snapshot generator for the memory topic.
func buildMemorySnapshot(state *AppState) TopicSnapshotFunc {
	return func() any {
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
}

// buildConfigSnapshot returns the snapshot generator for the config topic.
func buildConfigSnapshot(state *AppState) TopicSnapshotFunc {
	return func() any {
		cfg := state.CurrentConfig()
		payload := map[string]any{
			"config":       configstate.ReadConfigView(cfg, state.Keystore),
			"capabilities": configstate.ReadCapabilities(),
			"schema":       configstate.BuildSchema(cfg),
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
}

// buildChannelsSnapshot returns the snapshot generator for the channels topic.
func buildChannelsSnapshot(state *AppState) TopicSnapshotFunc {
	return func() any {
		pending := channelPendingTests(state)
		deadLetters, err := channelstate.ReadDeadLetters(context.Background(), state.Store, 50)
		if err != nil {
			return map[string]any{
				"channels":      channelstate.Channels(state.CurrentConfig(), state.Keystore),
				"dead_letters":  []any{},
				"pending_tests": pending,
				"error":         err.Error(),
			}
		}
		return map[string]any{
			"channels":      channelstate.Channels(state.CurrentConfig(), state.Keystore),
			"dead_letters":  deadLetters.Entries,
			"count":         deadLetters.Count,
			"pending_tests": pending,
		}
	}
}

// channelPendingTests returns the live round-trip channel test state keyed by
// platform, so the dashboard can render the "waiting for your reply" annotation,
// the Cancel button, and the eventual confirmed/timeout/cancelled result. It is
// empty (not nil) when no tests exist or the live tester is unavailable, so the
// frontend can read it uniformly.
func channelPendingTests(state *AppState) map[string]channel.PendingTest {
	if state == nil || state.ChannelTester == nil {
		return map[string]channel.PendingTest{}
	}
	reporter, ok := state.ChannelTester.(interface {
		PendingTests() map[string]channel.PendingTest
	})
	if !ok {
		return map[string]channel.PendingTest{}
	}
	if pending := reporter.PendingTests(); pending != nil {
		return pending
	}
	return map[string]channel.PendingTest{}
}

// buildWalletSnapshot returns the snapshot generator for the wallet topic.
func buildWalletSnapshot(state *AppState) TopicSnapshotFunc {
	return func() any {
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
}

// buildServicesSnapshot returns the snapshot generator for the services topic.
func buildServicesSnapshot(state *AppState) TopicSnapshotFunc {
	return func() any {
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
}

// buildLogsSnapshot returns the recent structured-log tail for the Observability
// "Errors & Logs" live pane, backed by the in-process LogRingBuffer (captured from
// the zerolog pipeline). No /api/ fetch needed; nil-safe outside the daemon.
func buildLogsSnapshot(state *AppState) TopicSnapshotFunc {
	return func() any {
		if state.LogBuf == nil {
			return map[string]any{"entries": []any{}}
		}
		return map[string]any{"entries": state.LogBuf.Tail(200, "")}
	}
}

// buildStatsSnapshot returns the composite snapshot generator for the stats topic.
func buildStatsSnapshot(state *AppState) TopicSnapshotFunc {
	return func() any {
		costs, costErr := statsview.ReadCosts(context.Background(), state.Store, 500)
		if costErr != nil {
			costs = map[string]any{"error": costErr.Error(), "costs": []any{}}
		}
		cache, cacheErr := statsview.ReadCacheStats(context.Background(), state.Store)
		if cacheErr != nil {
			cache = map[string]any{"error": cacheErr.Error(), "cached_entries": int64(0), "hit_rate": 0.0}
		}
		timeseries, timeseriesErr := statsview.ReadTimeseries(context.Background(), state.Store, 7)
		if timeseriesErr != nil {
			timeseries = map[string]any{"error": timeseriesErr.Error(), "labels": []any{}, "series": map[string]any{}}
		}
		throttle, throttleErr := statsview.ReadThrottleStats(context.Background(), state.Store, 24)
		if throttleErr != nil {
			throttle = map[string]any{"error": throttleErr.Error(), "period_hours": 24, "total_events": int64(0)}
		}
		transactions, transactionsErr := statsview.ReadTransactions(context.Background(), state.Store, 50)
		if transactionsErr != nil {
			transactions = map[string]any{"error": transactionsErr.Error(), "transactions": []any{}}
		}
		efficiency, efficiencyErr := statsview.ReadEfficiency(context.Background(), state.Store, "")
		if efficiencyErr != nil {
			efficiency = map[string]any{"error": efficiencyErr.Error(), "cache_hit_rate": 0.0}
		}
		modelSelections, modelSelectionsErr := statsview.ReadModelSelections(context.Background(), state.Store, 50)
		if modelSelectionsErr != nil {
			modelSelections = map[string]any{"error": modelSelectionsErr.Error(), "events": []any{}}
		}
		return map[string]any{
			"costs":              costs,
			"cache":              cache,
			"timeseries":         timeseries,
			"throttle":           throttle,
			"transactions":       transactions,
			"capacity":           statsview.ReadCapacity(state.LLM),
			"efficiency":         efficiency,
			"model_selections":   modelSelections,
			"exercise_runs":      statsview.ReadExerciseRuns(context.Background(), state.Store, 20),
			"exercise_scorecard": statsview.ReadExerciseScorecard(context.Background(), state.Store),
		}
	}
}

// buildTracesSnapshot returns the composite snapshot generator for the traces topic.
func buildTracesSnapshot(state *AppState) TopicSnapshotFunc {
	return func() any {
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
		var turnStats any
		if s, turnStatsErr := tracestate.TurnDiagnosticsStats(context.Background(), state.Store, "7d"); turnStatsErr != nil {
			turnStats = map[string]any{"error": turnStatsErr.Error()}
		} else {
			turnStats = s
		}
		payload := map[string]any{
			"raw":           raw,
			"observability": observability,
			"turn_stats":    turnStats,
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
}
