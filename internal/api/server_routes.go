package api

import (
	"context"
	"net/http"

	"github.com/go-chi/chi/v5"

	"roboticus/internal/api/routes"
	"roboticus/internal/core"
	"roboticus/internal/llm"
)

// registerPublicRoutes registers the unauthenticated routes (health, agent
// card, webhooks).
//
// There is deliberately no /mcp route here. An unauthenticated /mcp gateway served the agent's
// whole tool surface to any caller that could reach the port. No production code ever set it, so
// the route was never live. Add an /mcp route again only behind authentication, and only when a
// client needs it.
func registerPublicRoutes(r chi.Router, state *AppState) {
	r.Group(func(r chi.Router) {
		r.Get("/api/health", routes.Health(state.Store, state.LLM, state.Config))
		r.Get("/health", routes.Health(state.Store, state.LLM, state.Config))
		r.Get("/.well-known/agent.json", routes.AgentCard())
		r.Get("/openapi.yaml", OpenAPIHandler())
		r.Get("/api/docs", DocsHandler())
		r.Post("/api/webhooks/telegram", routes.WebhookTelegram(state.Pipeline, state.TelegramWebhook, state.TelegramWebhook, state.InboundMessages, state.ClaimFacts))
		r.Get("/api/webhooks/whatsapp", routes.WebhookWhatsAppVerify(state.WhatsAppWebhook))
		r.Post("/api/webhooks/whatsapp", routes.WebhookWhatsApp(state.Pipeline, state.WhatsAppWebhook, state.WhatsAppWebhook, state.InboundMessages, state.ClaimFacts))
	})
}

// registerAgentSessionTurnRoutes registers agent inference, session, and turn routes.
func registerAgentSessionTurnRoutes(r chi.Router, state *AppState, agentName string, analysisLimit func(http.Handler) http.Handler) {
	// Agent inference.
	r.Post("/api/agent/message", routes.AgentMessage(state.Pipeline, agentName))
	r.Post("/api/agent/message/stream", routes.AgentMessageStream(state.Pipeline, state.LLM, agentName, state.StreamFinalizer))
	r.Get("/api/agent/status", routes.AgentStatus(state.LLM, state.Config, state.CurrentEmbeddingTier))

	// Sessions.
	r.Get("/api/sessions", routes.ListSessions(state.Store))
	r.Post("/api/sessions", routes.CreateSession(state.Store))
	r.Post("/api/sessions/backfill-nicknames", routes.BackfillNicknames(state.Store))
	r.Get("/api/sessions/{id}", routes.GetSession(state.Store))
	r.Delete("/api/sessions/{id}", routes.DeleteSession(state.Store))
	r.Get("/api/sessions/{id}/messages", routes.ListMessages(state.Store))
	r.Post("/api/sessions/{id}/messages", routes.PostMessage(state.Pipeline, agentName))
	r.Get("/api/sessions/{id}/turns", routes.ListSessionTurns(state.Store))
	r.Get("/api/sessions/{id}/feedback", routes.GetSessionFeedback(state.Store))
	r.Get("/api/sessions/{id}/insights", routes.GetSessionInsights(state.Store))
	r.Post("/api/sessions/{id}/archive", routes.ArchiveSession(state.Store))
	r.With(analysisLimit).Post("/api/sessions/{id}/analyze", routes.AnalyzeSession(state.Store, state.LLM))

	// Turns.
	r.Get("/api/turns/{id}", routes.GetTurn(state.Store))
	r.Get("/api/turns/{id}/feedback", routes.GetTurnFeedback(state.Store))
	r.Post("/api/turns/{id}/feedback", routes.PostTurnFeedback(state.Store))
	r.Put("/api/turns/{id}/feedback", routes.PutTurnFeedback(state.Store))
	r.Get("/api/turns/{id}/context", routes.GetTurnContext(state.Store))
	r.Get("/api/turns/{id}/tools", routes.GetTurnTools(state.Store))
	r.Get("/api/turns/{id}/tips", routes.GetTurnTips(state.Store))
	r.Get("/api/turns/{id}/model-selection", routes.GetTurnModelSelection(state.Store))
	r.With(analysisLimit).Post("/api/turns/{id}/analyze", routes.AnalyzeTurn(state.Store, state.LLM))
}

// registerMemoryRoutes registers memory and knowledge routes.
func registerMemoryRoutes(r chi.Router, state *AppState) {
	r.Get("/api/memory/working", routes.GetWorkingMemory(state.Store))
	r.Get("/api/memory/working/{session_id}", routes.GetSessionWorkingMemory(state.Store))
	r.Get("/api/memory/episodic", routes.GetEpisodicMemory(state.Store))
	r.Get("/api/memory/semantic", routes.GetSemanticMemory(state.Store))
	r.Get("/api/memory/semantic/categories", routes.GetSemanticCategories(state.Store))
	r.Get("/api/memory/semantic/{category}", routes.GetSemanticMemoryByCategory(state.Store))
	r.Get("/api/memory/search", routes.SearchMemory(state.Store))
	r.Post("/api/memory/consolidate", routes.TriggerConsolidation(state.Store, state.Config))
	r.Get("/api/memory/review", routes.ListMemoryReview(state.Store))
	r.Post("/api/memory/review/{id}/approve", routes.ApproveMemoryReview(state.Store))
	r.Post("/api/memory/review/{id}/reject", routes.RejectMemoryReview(state.Store))
	r.Post("/api/knowledge/ingest", routes.IngestKnowledge(state.Store))
	r.Get("/api/stats/memory-analytics", routes.GetMemoryAnalytics(state.Store))
	r.Get("/api/memory/health", routes.MemoryHealth(state.Store))
}

// registerRoutingRoutes registers routing-profile and circuit-breaker routes.
func registerRoutingRoutes(r chi.Router, state *AppState) {
	var llmRouter *llm.Router
	if state.LLM != nil {
		llmRouter = state.LLM.Router()
	}
	r.Get("/api/routing/profile", routes.GetRoutingProfile(state.Store, llmRouter))
	r.Put("/api/routing/profile", routes.PutRoutingProfile(state.Store, llmRouter))

	// Circuit breaker observability and reset.
	r.Get("/api/routing/breakers", routes.GetBreakers(state.LLM))
	r.Post("/api/routing/breakers/reset", routes.ResetBreakers(state.LLM))
	r.Post("/api/routing/breakers/{provider}/reset", routes.ResetBreakerProvider(state.LLM))
}

// registerCronRoutes registers cron job and run routes.
func registerCronRoutes(r chi.Router, state *AppState, agentName string) {
	r.Get("/api/cron/jobs", routes.ListCronJobs(state.Store))
	r.Post("/api/cron/jobs", routes.CreateCronJob(state.Store, configuredAgentID(state), apiAuthority(state), cronFeatureGate(state.Store, state.Config)))
	r.Get("/api/cron/runs", routes.ListCronRuns(state.Store))
	r.Get("/api/cron/jobs/{id}", routes.GetCronJob(state.Store))
	r.Put("/api/cron/jobs/{id}", routes.UpdateCronJob(state.Store, apiAuthority(state)))
	r.Delete("/api/cron/jobs/{id}", routes.DeleteCronJob(state.Store))
	r.Post("/api/cron/jobs/{id}/run", routes.RunCronJobNow(state.Pipeline, state.Store, cronFeatureGate(state.Store, state.Config), agentName))
}

// registerSkillPluginRoutes registers skill and plugin routes.
func registerSkillPluginRoutes(r chi.Router, state *AppState) {
	// Skills.
	r.Get("/api/skills", routes.ListSkills(state.Store))
	r.Post("/api/skills/reload", routes.ReloadSkills(func() error {
		if state.ReloadSkills != nil {
			return state.ReloadSkills(context.Background())
		}
		return nil
	}))
	r.Delete("/api/skills/{id}", routes.DeleteSkill(state.Store))
	r.Put("/api/skills/{id}/toggle", routes.ToggleSkill(state.Store))
	r.Get("/api/skills/catalog", routes.GetSkillsCatalog(state.Store, state.Plugins, state.Config))
	r.Post("/api/skills/catalog/install", routes.InstallSkillFromCatalog(state.Config, state.Store))
	r.Post("/api/skills/catalog/activate", routes.ActivateSkillFromCatalog(state.Store))
	r.Get("/api/skills/audit", routes.AuditSkills(state.Store))
	r.Get("/api/skills/{id}", routes.GetSkill(state.Store))
	r.Put("/api/skills/{id}", routes.UpdateSkill(state.Store))

	// Plugins.
	r.Get("/api/plugins", routes.ListPlugins(state.Plugins))
	r.Get("/api/plugins/tools", routes.ListPluginTools(state.Plugins))
	r.Post("/api/plugins/{name}/enable", routes.EnablePlugin(state.Plugins, state.Tools, state.Embeddings))
	r.Post("/api/plugins/{name}/disable", routes.DisablePlugin(state.Plugins, state.Tools, state.Embeddings))
	r.Post("/api/plugins/catalog/install", routes.InstallPlugin(state.Config, state.Plugins, state.Tools, state.Embeddings))
}

// registerStatsModelRoutes registers stats, model, and recommendation routes.
func registerStatsModelRoutes(r chi.Router, state *AppState, agentName string, analysisLimit func(http.Handler) http.Handler) {
	// Stats.
	r.Get("/api/stats/costs", routes.GetCosts(state.Store))
	r.Get("/api/stats/cache", routes.GetCacheStats(state.Store))
	r.Get("/api/stats/transactions", routes.GetTransactions(state.Store))
	r.Get("/api/stats/capacity", routes.GetCapacity(state.LLM))
	r.Get("/api/stats/efficiency", routes.GetEfficiency(state.Store))
	r.Get("/api/stats/timeseries", routes.GetTimeseries(state.Store))
	r.Get("/api/stats/escalation", routes.GetEscalationStats(state.LLM))
	r.Get("/api/stats/throttle", routes.GetThrottleStats(state.Store))

	// Models.
	r.Get("/api/models/available", routes.GetAvailableModels(state.LLM))
	r.Get("/api/models/selections", routes.GetModelSelections(state.Store))
	r.Get("/api/models/routing-diagnostics", routes.GetRoutingDiagnostics(state.Store, state.Config, state.LLM))
	r.Get("/api/models/policies", routes.ListModelPolicies(state.Store, state.Config))
	r.Put("/api/models/policies", routes.UpsertModelPolicy(state.Store, state.Config, state.LLM))
	r.Delete("/api/models/policies", routes.DeleteModelPolicy(state.Store, state.Config, state.LLM))
	r.Get("/api/models/routing-dataset", routes.GetRoutingDataset(state.Store))
	r.Post("/api/models/reset", routes.ResetModelScores(state.LLM))
	r.Post("/api/models/provision-embedder", routes.ProvisionEmbedder(state.ReprovisionEmbedder))
	r.Post("/api/models/exercise", routes.ExerciseModel(state.Pipeline, state.Store, state.Config, agentName, state.EventBus))
	r.Post("/api/models/exercise/runs", routes.StartExerciseRun(state.Store, state.Config, state.EventBus))
	r.Get("/api/models/exercise/runs", routes.ListExerciseRuns(state.Store))
	r.Post("/api/models/exercise/runs/{runID}/results", routes.AppendExerciseRunResult(state.Store, state.EventBus))
	r.Post("/api/models/exercise/runs/{runID}/complete", routes.CompleteExerciseRun(state.Store, state.Config, state.EventBus))
	r.Get("/api/models/exercise/status", routes.GetExerciseStatus(state.Store))
	r.Post("/api/models/exercise/rescore", routes.RescoreExerciseResults(state.Store))
	r.Get("/api/models/exercise/scorecard", routes.GetExerciseScorecard(state.Store))
	r.Post("/api/models/routing-eval", routes.RunRoutingEval(state.LLM))

	// Recommendations.
	r.Get("/api/recommendations", routes.GetRecommendations(state.Store))
	r.With(analysisLimit).Post("/api/recommendations/generate", routes.GenerateRecommendations(state.Store))
}

// registerChannelConfigRoutes registers channel and config routes.
func registerChannelConfigRoutes(r chi.Router, state *AppState) {
	// Channels.
	r.Get("/api/channels/status", withCurrentConfig(state, func(cfg *core.Config) http.HandlerFunc {
		return routes.GetChannelsStatus(cfg, state.Keystore)
	}))
	r.Get("/api/channels/dead-letter", routes.GetDeadLetters(state.Store))
	r.Post("/api/channels/{name}/test", withCurrentConfig(state, func(cfg *core.Config) http.HandlerFunc {
		return routes.TestChannel(cfg, state.ChannelTester)
	}))
	r.Post("/api/channels/dead-letter/{id}/replay", routes.ReplayDeadLetter(state.Store))

	// Outbound write queue. It is a separate queue from delivery: delivery sends messages to a
	// person on a channel, outbound writes to an external system on the agent's behalf.
	r.Get("/api/outbound/writes", routes.GetOutboundWrites(state.Store))
	r.Get("/api/outbound/writes/{id}/attempts", routes.GetOutboundAttempts(state.Store))
	r.Get("/api/outbound/dead-letter", routes.GetOutboundDeadLetters(state.Store))
	r.Post("/api/outbound/dead-letter/{id}/replay", routes.ReplayOutboundDeadLetter(state.Store, state.EventBus))
	r.Post("/api/outbound/prune", routes.PruneOutboundSucceeded(state.Store, state.EventBus))

	// Config.
	r.Get("/api/config", withCurrentConfig(state, func(cfg *core.Config) http.HandlerFunc {
		return routes.GetConfig(cfg, state.Keystore)
	}))
	r.Put("/api/config", routes.UpdateConfig(state.CurrentConfig(), state.Store, state.ConfigPath))
	r.Get("/api/config/capabilities", routes.GetCapabilities())
	r.Get("/api/config/status", routes.GetConfigStatus())
	r.Get("/api/config/schema", withCurrentConfig(state, func(cfg *core.Config) http.HandlerFunc {
		return routes.GetConfigSchema(cfg)
	}))
	r.Get("/api/config/raw", routes.GetConfigRaw(state.ConfigPath))
	r.Put("/api/config/raw", routes.UpdateConfigRaw(state.ConfigPath))
}

// registerWalletServiceRoutes registers wallet and revenue/service routes.
func registerWalletServiceRoutes(r chi.Router, state *AppState) {
	// Wallet.
	r.Get("/api/wallet/balance", routes.GetWalletBalance(state.Store))
	r.Get("/api/wallet/address", routes.GetWalletAddress(state.Store))
	r.Get("/api/services/swaps", routes.GetSwaps(state.Store))
	r.Post("/api/services/swaps/{id}/start", routes.TransitionServiceRequest(state.Store, "started"))
	r.Post("/api/services/swaps/{id}/submit", routes.TransitionServiceRequest(state.Store, "submitted"))
	r.Post("/api/services/swaps/{id}/reconcile", routes.TransitionServiceRequest(state.Store, "reconciled"))
	r.Post("/api/services/swaps/{id}/confirm", routes.TransitionServiceRequest(state.Store, "confirmed"))
	r.Post("/api/services/swaps/{id}/fail", routes.TransitionServiceRequest(state.Store, "failed"))
	r.Get("/api/services/tax-payouts", routes.GetTaxPayouts(state.Store))
	r.Post("/api/services/tax-payouts/{id}/start", routes.TransitionServiceRequest(state.Store, "started"))
	r.Post("/api/services/tax-payouts/{id}/submit", routes.TransitionServiceRequest(state.Store, "submitted"))
	r.Post("/api/services/tax-payouts/{id}/reconcile", routes.TransitionServiceRequest(state.Store, "reconciled"))
	r.Post("/api/services/tax-payouts/{id}/confirm", routes.TransitionServiceRequest(state.Store, "confirmed"))
	r.Post("/api/services/tax-payouts/{id}/fail", routes.TransitionServiceRequest(state.Store, "failed"))

	// Revenue / Services.
	r.Get("/api/services/catalog", routes.ListServiceCatalog(state.Store))
	r.Post("/api/services/quote", routes.CreateServiceQuote(state.Store))
	r.Get("/api/services/requests", routes.ListServiceRequests(state.Store))
	r.Get("/api/services/requests/{id}", routes.GetServiceRequest(state.Store))
	r.Post("/api/services/requests/{id}/payment/verify", routes.VerifyServicePayment(state.Store, state.Config))
	r.Post("/api/services/requests/{id}/fulfill", routes.FulfillServiceRequest(state.Store))
	r.Post("/api/services/requests/{id}/fail", routes.FailServiceRequest(state.Store))
	r.Get("/api/services/opportunities", routes.ListRevenueOpportunities(state.Store))
	r.Post("/api/services/opportunities/intake", routes.IntakeRevenueOpportunity(state.Store))
	r.Post("/api/services/opportunities/adapters/micro-bounty/intake", routes.IntakeMicroBounty(state.Store))
	r.Post("/api/services/opportunities/adapters/oracle-feed/intake", routes.IntakeOracleFeed(state.Store))
	r.Get("/api/services/opportunities/{id}", routes.GetRevenueOpportunity(state.Store))
	r.Post("/api/services/opportunities/{id}/score", routes.TransitionOpportunity(state.Store, "scored"))
	r.Post("/api/services/opportunities/{id}/qualify", routes.TransitionOpportunity(state.Store, "qualified"))
	r.Post("/api/services/opportunities/{id}/plan", routes.TransitionOpportunity(state.Store, "planned"))
	r.Post("/api/services/opportunities/{id}/fulfill", routes.TransitionOpportunity(state.Store, "fulfilled"))
	r.Post("/api/services/opportunities/{id}/settle", routes.TransitionOpportunity(state.Store, "settled"))
	r.Post("/api/services/opportunities/{id}/feedback", routes.RecordOpportunityFeedback(state.Store))
}

// registerRuntimeRoutes registers roster, workspace, admin, and runtime
// discovery routes.
func registerRuntimeRoutes(r chi.Router, state *AppState, mcpToolSurface *mcpToolSurface) {
	// Roster (agents page).
	r.Get("/api/roster", routes.GetRoster(state.Store, state.Config))
	r.Put("/api/roster/{agent}/model", routes.UpdateRosterModel(state.Store))

	// Workspace.
	r.Get("/api/workspace/state", routes.GetWorkspaceState(state.Store, state.Config))
	r.Get("/api/workspace/tasks", routes.ListWorkspaceTasks(state.Store))
	r.Get("/api/workspace/tasks/board", routes.GetWorkspaceTaskBoard(state.Store))
	r.Get("/api/admin/task-events", routes.GetTaskEvents(state.Store))

	// v1.0.6: system warnings (config-defaults-used, ambient DB
	// creation, etc.). Polled by the dashboard for the
	// top-of-page warning banner. See
	// internal/core/system_warnings.go for the collector
	// surface and internal/api/routes/system_warnings.go for
	// the wire shape.
	r.Get("/api/admin/system-warnings", routes.GetSystemWarnings())

	// Runtime discovery.
	r.Get("/api/runtime/surfaces", routes.GetRuntimeSurfaces())
	r.Get("/api/runtime/discovery", routes.GetRuntimeDiscovery(state.Store))
	r.Post("/api/runtime/discovery", routes.RegisterDiscoveredAgent(state.Store))
	r.Post("/api/runtime/discovery/{id}/verify", routes.VerifyDiscoveredAgent(state.Store))
	r.Get("/api/runtime/devices", routes.GetRuntimeDevices(state.Store, state.Keystore))
	r.Get("/api/runtime/inflight", routes.GetRuntimeInFlight(state.InFlightTurns))
	r.Get("/inflight", routes.GetRuntimeInFlight(state.InFlightTurns))
	r.Post("/api/runtime/devices/pair", routes.PairRuntimeDevice(state.Store, state.Keystore))
	r.Post("/api/runtime/devices/{id}/verify", routes.VerifyPairedDevice(state.Store))
	r.Delete("/api/runtime/devices/{id}", routes.UnpairDevice(state.Store))
	r.Get("/api/runtime/mcp", routes.GetMCPRuntime(state.Config, state.MCP))
	r.Post("/api/runtime/mcp/clients/{name}/discover", routes.DiscoverMCPTools(state.MCP, mcpToolSurface))
	r.Post("/api/runtime/mcp/clients/{name}/disconnect", routes.DisconnectMCPClient(state.MCP, mcpToolSurface))

	// Provider key management.
	r.Put("/api/providers/{provider}/key", routes.SetProviderKey(state.Keystore))
	r.Delete("/api/providers/{provider}/key", routes.DeleteProviderKey(state.Keystore))
}

// registerTracesThemesRoutes registers traces and themes routes.
func registerTracesThemesRoutes(r chi.Router, state *AppState) {
	// Traces.
	r.Get("/api/traces", routes.ListTraces(state.Store))
	r.Get("/api/traces/search", routes.SearchTraces(state.Store))
	r.Get("/api/traces/{turn_id}", routes.GetTrace(state.Store))
	r.Get("/api/traces/{turn_id}/react", routes.GetReactTrace(state.Store))
	r.Get("/api/traces/{turn_id}/export", routes.ExportTrace(state.Store))
	r.Post("/api/traces/{turn_id}/replay", routes.ReplayTrace(state.Store))
	r.Get("/api/traces/{turn_id}/flow", routes.GetTraceFlow(state.Store))
	r.Get("/api/traces/{turn_id}/diagnostics", routes.GetTurnDiagnostics(state.Store))

	// Themes.
	r.Get("/api/themes", routes.GetThemesList())
	r.Get("/api/themes/catalog", routes.GetThemeCatalog(state.Store))
	r.Post("/api/themes/catalog/install", routes.InstallCatalogTheme(state.Store, state.Config))
	r.Post("/api/themes/catalog/uninstall", routes.UninstallCatalogTheme(state.Store))
	r.Get("/api/themes/{id}/textures/{filename}", routes.ServeThemeTexture())
	r.Get("/api/themes/active", routes.GetActiveTheme(state.Store))
	r.Put("/api/themes/active", routes.SetActiveTheme(state.Store))
}

// registerMCPBrowserRoutes registers MCP server, browser, log, and breaker
// admin routes.
func registerMCPBrowserRoutes(r chi.Router, state *AppState, mcpToolSurface *mcpToolSurface) {
	// MCP.
	r.Get("/api/mcp/servers", routes.ListMCPServers(state.Config, state.MCP))
	r.Get("/api/mcp/servers/{name}", routes.GetMCPServer(state.Config, state.MCP))
	r.Post("/api/mcp/servers/{name}/test", routes.TestMCPServer(state.Config))
	r.Post("/api/mcp/servers/{name}/validate-sse", routes.ValidateSSEMCPServer(state.Config))
	r.Get("/api/mcp/connections", routes.ListMCPConnections(state.MCP))
	r.Get("/api/mcp/tools", routes.ListMCPTools(state.MCP))
	r.Post("/api/mcp/connect", routes.ConnectMCPServer(state.MCP, mcpToolSurface))
	r.Post("/api/mcp/disconnect/{name}", routes.DisconnectMCPServer(state.MCP, mcpToolSurface))

	// Browser. Status is ALWAYS registered (nil-safe) so a disabled runtime reports a
	// clear "disabled" status instead of a 404 (#15); the mutating routes still require
	// a real runtime.
	r.Get("/api/browser/status", routes.BrowserStatus(state.Browser))
	if state.Browser != nil {
		r.Post("/api/browser/start", routes.BrowserStart(state.Browser))
		r.Post("/api/browser/stop", routes.BrowserStop(state.Browser))
		r.Post("/api/browser/action", routes.BrowserAction(state.Browser))
	}

	// Logs.
	r.Get("/api/logs", routes.GetLogs())

	// Circuit breaker admin.
	r.Get("/api/breaker/status", routes.BreakerStatus(state.LLM))
	r.Post("/api/breaker/reset/{provider}", routes.BreakerReset(state.LLM))
	r.Post("/api/breaker/open/{provider}", routes.BreakerForceOpen(state.LLM))
}

// registerAgentAdminRoutes registers subagent, agent, audit, observability, and
// keystore routes.
func registerAgentAdminRoutes(r chi.Router, state *AppState) {
	// Subagents.
	r.Get("/api/subagents", routes.ListSubagents(state.Store))
	r.Post("/api/subagents", routes.CreateSubagent(state.Store))
	r.Get("/api/subagents/retirement-candidates", routes.SubagentRetirementCandidates(state.Store))
	r.Post("/api/subagents/retire-unused", routes.RetireUnusedSubagents(state.Store))
	r.Put("/api/subagents/{name}", routes.UpdateSubagent(state.Store))
	r.Post("/api/subagents/{name}/toggle", routes.ToggleSubagent(state.Store))
	r.Delete("/api/subagents/{name}", routes.DeleteSubagent(state.Store))

	// Agents.
	r.Get("/api/agents", routes.ListAgents(state.Store, state.Config))
	r.Post("/api/agents/{id}/start", routes.StartAgent(state.Store))
	r.Post("/api/agents/{id}/stop", routes.StopAgent(state.Store))
	r.Post("/api/a2a/hello", routes.A2AHello())
	r.Get("/api/a2a/receipts", routes.A2AListReceipts(state.Store))

	// Audit.
	r.Get("/api/audit/policy/{turn_id}", routes.GetPolicyAudit(state.Store))
	r.Get("/api/audit/tools/{turn_id}", routes.GetToolAudit(state.Store))

	// Observability.
	r.Get("/api/observability/traces", routes.ListObservabilityTraces(state.Store))
	r.Get("/api/observability/traces/{id}/waterfall", routes.TraceWaterfall(state.Store))
	r.Get("/api/observability/delegation/outcomes", routes.DelegationOutcomes(state.Store))
	r.Get("/api/observability/delegation/stats", routes.DelegationStats(state.Store))
	r.Get("/api/observability/turns/stats", routes.TurnStats(state.Store))

	// Keystore.
	r.Get("/api/keystore/status", routes.KeystoreStatus(state.Keystore))
	r.Post("/api/keystore/unlock", routes.KeystoreUnlock(state.Keystore))
}

// registerInterviewApprovalRoutes registers interview and approval routes.
func registerInterviewApprovalRoutes(r chi.Router, state *AppState) {
	// Interview.
	interviewWorkspace := ""
	if state.Config != nil {
		interviewWorkspace = state.Config.Agent.Workspace
	}
	interviewMgr := routes.NewInterviewManager(state.LLM, interviewWorkspace)
	r.Post("/api/interview/start", routes.InterviewStart(interviewMgr))
	r.Post("/api/interview/turn", routes.InterviewTurn(interviewMgr))
	r.Post("/api/interview/finish", routes.InterviewFinish(interviewMgr))

	// Approvals.
	if state.Approvals != nil {
		r.Get("/api/approvals", routes.ListApprovals(state.Approvals, state.Store))
		r.Get("/api/approvals/{id}", routes.GetApproval(state.Approvals))
		r.Post("/api/approvals/{id}/approve", routes.ApproveRequest(state.Approvals))
		r.Post("/api/approvals/{id}/deny", routes.DenyRequest(state.Approvals))
		if state.Store != nil {
			// Yield-resume dead-letter recovery (AD-15): inspect stranded resumes and re-open one.
			r.Get("/api/approvals/stranded", routes.ListStrandedApprovals(state.Store))
			r.Post("/api/approvals/{id}/reopen", routes.ReopenStrandedApproval(state.Store))
		}
	}
}

// registerDashboardRoutes registers the dashboard page in a loopback-only group. It sits
// outside APIKeyAuth: a browser cannot send the key, so a key would lock the operator out.
// With a key set, each page load carries a fresh /ws ticket instead.
func registerDashboardRoutes(r chi.Router, cfg ServerConfig, state *AppState, wsTickets *TicketStore) {
	var mint func() string
	if cfg.APIKey != "" {
		mint = wsTickets.Issue
	}
	var latestCameraFrame func() ([]byte, bool)
	if state != nil {
		latestCameraFrame = state.LatestCameraFrame
	}
	r.Group(func(r chi.Router) {
		r.Use(DashboardLoopbackOnly(cfg.APIKey))
		r.Get("/", DashboardHandler(mint))
		r.Get("/dashboard", DashboardHandler(mint))
		r.Get("/eyes", EyesHandler(mint))
		r.Get("/vision", VisionHandler(mint))
		r.Get("/camera/stream", CameraStreamHandler(latestCameraFrame))
	})
}

// registerWebSocketRoute registers /ws outside APIKeyAuth. HandleWebSocket makes the access
// decision itself, because a browser presents a ticket, not the key.
func registerWebSocketRoute(r chi.Router, ctx context.Context, cfg ServerConfig, state *AppState, mcpToolSurface *mcpToolSurface, wsTickets *TicketStore) {
	wsAgentName := ""
	if curCfg := state.CurrentConfig(); curCfg != nil {
		wsAgentName = curCfg.Agent.Name
	}
	r.Get("/ws", HandleWebSocket(WSHandlerDeps{
		BackgroundCtx:            ctx,
		Bus:                      state.EventBus,
		APIKey:                   cfg.APIKey,
		Tickets:                  wsTickets,
		Store:                    state.Store,
		Config:                   state.Config,
		ConfigHolder:             state.ConfigHolder,
		ConfigPath:               state.ConfigPath,
		Keystore:                 state.Keystore,
		LLM:                      state.LLM,
		Pipeline:                 state.Pipeline,
		AgentName:                wsAgentName,
		Plugins:                  state.Plugins,
		Tools:                    state.Tools,
		Approvals:                state.Approvals,
		Embeddings:               state.Embeddings,
		ReprovisionEmbedder:      state.ReprovisionEmbedder,
		RestartChatSidecar:       state.RestartChatSidecar,
		QuiesceRuntimeForUpgrade: state.QuiesceRuntimeForUpgrade,
		ResumeRuntimeForUpgrade:  state.ResumeRuntimeForUpgrade,
		LaunchEyesWindow:         state.LaunchEyesWindow,
		RememberFace:             state.RememberFace,
		ListFaces:                state.ListFaces,
		ForgetFace:               state.ForgetFace,
		MCP:                      state.MCP,
		MCPSurface:               mcpToolSurface,
		ReloadSkills:             state.ReloadSkills,
		ApplyAgencyRuntimeConfig: state.ApplyAgencyRuntimeConfig,
		AnswerAgencyDecision:     state.AnswerAgencyDecision,
		ChannelTester:            state.ChannelTester,
		Snapshots:                BuildTopicSnapshots(state),
	}))
}
