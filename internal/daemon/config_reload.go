package daemon

import (
	"context"
	"strings"

	"github.com/rs/zerolog/log"

	"roboticus/internal/agent/policy"
	"roboticus/internal/api"
	"roboticus/internal/core"
	"roboticus/internal/events"
	"roboticus/internal/llm"
	"roboticus/internal/pipeline"
)

// Config reload classification (KOP-84):
//
// HOT (live-applied on file change without restart, with automatic rollback on invalid config):
//   - logging: agent.log_level
//   - execution & security policy: agent.autonomy_max_react_turns,
//     agent.autonomy_max_turn_duration_seconds, agent.tool_result_context_tokens,
//     agent.parallel_tool_workers, browser.receipt_retention_max_count,
//     sandbox.allowed_paths, security.allowed_paths, security.protected_paths,
//     security.extra_protected_paths, security.untrusted_taint,
//     security.threat_caution_ceiling, security.allowlist_authority,
//     security.trusted_authority, security.api_authority
//   - models & inference budgets: models.primary, models.fallbacks,
//     treasury.daily_inference_budget, budget.background_share, budget.warn_at
//   - pipeline & memory/session tuning: agent.delegation_enabled,
//     obsidian.vault_path, turn_envelopes.*, memory.turn_budget_tokens,
//     memory.complex_budget_factor, memory.long_conversation_budget_factor,
//     memory.long_conversation_turns, memory.active_context_budget_tokens,
//     memory.correction_capture.*, context.checkpoint_enabled,
//     context.checkpoint_interval_turns, sessions.history_rehydration_messages,
//     sessions.tool_work_ledger_entries
//   - tool search pruning: tool_search.top_k, tool_search.token_budget,
//     tool_search.always_include, tool_search.enabled
//   - live ConfigHolder snapshot: read by get_config, set_config, agency, /api/config
//
// RECONSTRUCT (requires rebuilding an individual subsystem; currently applied on restart):
//   - local llama-server sidecar binary/model/ctx/gpu args (models.local.*, chat_tuning.*)
//   - channel connectors (channels.telegram.*, channels.whatsapp.*, channels.slack.*, mail.*)
//   - MCP stdio/HTTP servers (mcp.servers.*) and plugins (plugins.*)
//   - managed browser launch posture / CDP endpoint (browser.actuation, browser.cdp_url)
//
// RESTART-ONLY (genuinely process-global or bound at boot):
//   - HTTP listen address / TLS / auth token (server.listen, server.tls.*) — bound socket
//   - database path / keystore path (database.path, keystore.*) — open file handles & master key
//   - agent.workspace — root directory for sandbox confinement and session workspaces
//   - OS.toml [toolset] persona surface — frozen prompt-cache tool preamble

// configReloadTargets bundles the live daemon subsystems that receive
// hot-reloaded configuration updates. Nil members are safely skipped (e.g. in
// minimal unit tests).
type configReloadTargets struct {
	cfgHolder      *core.ConfigHolder
	exec           *executorAdapter
	policy         *policy.Engine
	llmSvc         *llm.Service
	pipe           *pipeline.Pipeline
	pruner         *prunerAdapter
	access         *capabilitySummaryAdapter
	onListenReload func(*core.Config)
}

// newDaemonConfigWatcher wires the core config hot-reload watcher to the
// daemon's observability surfaces: config lifecycle events are logged and
// bridged onto the api.EventBus so dashboard/WebSocket clients see reloads,
// validation failures, and rollbacks as they happen. Returns nil when
// configPath is empty (embedded/test boots without a config file).
func newDaemonConfigWatcher(configPath string, eventBus *api.EventBus, targets configReloadTargets) *core.ConfigWatcher {
	if strings.TrimSpace(configPath) == "" {
		return nil
	}
	hub := events.NewHub()
	for _, eventType := range []string{
		events.ConfigFileChanged,
		events.ConfigChanged,
		events.ConfigChangeFailed,
		events.ConfigValidateFailed,
	} {
		hub.SubscribeFunc(eventType, func(_ context.Context, e events.Event) error {
			bridgeConfigEvent(eventBus, e)
			return nil
		})
	}
	w := core.NewConfigWatcher(configPath, hub)
	w.Register("logging", logLevelReloader{})
	if targets.cfgHolder != nil {
		w.Register("config_holder", configHolderReloader{holder: targets.cfgHolder})
	}
	if targets.exec != nil || targets.policy != nil {
		w.Register("execution", executionReloader{exec: targets.exec, policy: targets.policy})
	}
	if targets.llmSvc != nil {
		w.Register("models_and_budget", modelsAndBudgetReloader{llmSvc: targets.llmSvc})
	}
	if targets.pipe != nil || targets.access != nil {
		w.Register("pipeline", pipelineReloader{pipe: targets.pipe, access: targets.access})
	}
	if targets.pruner != nil {
		w.Register("tool_search", toolSearchReloader{pruner: targets.pruner})
	}
	if targets.onListenReload != nil {
		w.Register("listen_and_presence", listenReloader{apply: targets.onListenReload})
	}
	return w
}

type listenReloader struct {
	apply func(*core.Config)
}

func (listenReloader) OwnedConfigFields() []string {
	return []string{
		"listen.enabled",
		"listen.device_id",
		"listen.wake_phrase",
		"listen.stt_backend",
		"listen.hangover_frames",
		"listen.energy_floor",
		"listen.min_zero_crossings",
		"listen.authority",
		"listen.speaker.enabled",
		"listen.speaker.unknown_authority",
		"listen.speaker.known_authority",
		"listen.speaker.min_similarity",
		"listen.speaker.embedder_bin",
		"listen.speaker.embedder_model",
		"camera.enabled",
		"voice.speech_style",
		"voice.tts_voice",
		"voice.tts_backend",
	}
}

func (r listenReloader) ApplyConfig(_ context.Context, _, next *core.Config) error {
	if r.apply != nil && next != nil {
		r.apply(next)
	}
	return nil
}

// bridgeConfigEvent logs a config lifecycle event and forwards a slim payload
// (no config snapshots — they are large and config internals don't belong on
// the WS surface wholesale) to the dashboard event bus.
func bridgeConfigEvent(eventBus *api.EventBus, e events.Event) {
	payload, _ := e.Payload.(events.ConfigChangePayload)
	evt := log.Info()
	if payload.Error != "" {
		evt = log.Warn()
	}
	evt.Str("event", e.Type).
		Str("status", string(payload.Status)).
		Strs("fields", payload.Fields).
		Str("error", payload.Error).
		Msg("config lifecycle")
	if eventBus == nil {
		return
	}
	eventBus.PublishEvent(e.Type, map[string]any{
		"status": payload.Status,
		"fields": payload.Fields,
		"error":  payload.Error,
	})
}

// logLevelReloader applies agent.log_level changes on config hot-reload. It
// is registered first and is intentionally tiny: log level is the canonical
// safe hot-reloadable setting (process-global, no subsystem reconstruction).
// Rollback works for free — the watcher re-calls ApplyConfig with swapped
// arguments, restoring the previous level.
type logLevelReloader struct{}

func (logLevelReloader) ApplyConfig(_ context.Context, old, next *core.Config) error {
	if next == nil {
		return nil
	}
	if old != nil && old.Agent.LogLevel == next.Agent.LogLevel {
		return nil
	}
	core.SetLogLevel(next.Agent.LogLevel)
	log.Info().Str("log_level", next.Agent.LogLevel).Msg("log level applied from config reload")
	return nil
}

// OwnedConfigFields declares the ONE knob this reloader live-applies. Deliberately the leaf
// path and not "agent": claiming the section would tell an operator that agent.workspace or
// agent.max_turns took effect on reload when nothing applied them.
func (logLevelReloader) OwnedConfigFields() []string { return []string{"agent.log_level"} }

// executionReloader live-applies hot-reloadable agent loop, sandbox, and
// filesystem-policy settings without restarting the daemon (KOP-84). Rollback
// works automatically when ConfigWatcher re-invokes ApplyConfig with swapped
// (next, old) arguments.
type executionReloader struct {
	exec   *executorAdapter
	policy *policy.Engine
}

func (r executionReloader) ApplyConfig(_ context.Context, _, next *core.Config) error {
	if next == nil {
		return nil
	}
	if r.exec != nil {
		r.exec.ApplyHotConfig(next)
	}
	if r.policy != nil {
		r.policy.SetAllowedPaths(next.Agent.Workspace, next.Security.AllowedPaths)
	}
	log.Info().
		Int("max_react_turns", next.Agent.AutonomyMaxReactTurns).
		Int("allowed_paths", len(next.Security.AllowedPaths)).
		Msg("execution and security policy applied from config reload")
	return nil
}

func (executionReloader) OwnedConfigFields() []string {
	return []string{
		"agent.autonomy_max_react_turns",
		"agent.max_read_only_exploration",
		"agent.read_only_hard_cap",
		"agent.autonomy_max_turn_duration_seconds",
		"agent.tool_result_context_tokens",
		"agent.parallel_tool_workers",
		"browser.receipt_retention_max_count",
		"sandbox.allowed_paths",
		"security.allowed_paths",
		"security.protected_paths",
		"security.extra_protected_paths",
		"security.untrusted_taint",
		"security.threat_caution_ceiling",
	}
}

// modelsAndBudgetReloader live-applies primary/fallback model routes and daily
// inference budget ceilings onto llm.Service without restarting the daemon (KOP-84).
type modelsAndBudgetReloader struct {
	llmSvc *llm.Service
}

func (r modelsAndBudgetReloader) ApplyConfig(_ context.Context, _, next *core.Config) error {
	if r.llmSvc == nil || next == nil {
		return nil
	}
	r.llmSvc.ApplyHotConfig(
		next.Models.Primary,
		next.Models.Fallback,
		next.Treasury.DailyInferenceBudget,
		next.Budget.BackgroundShare,
		next.Budget.WarnAt,
	)
	log.Info().
		Str("primary", next.Models.Primary).
		Int("fallbacks", len(next.Models.Fallback)).
		Float64("daily_inference_budget", next.Treasury.DailyInferenceBudget).
		Msg("model routes and inference budget applied from config reload")
	return nil
}

func (modelsAndBudgetReloader) OwnedConfigFields() []string {
	return []string{
		"models.primary",
		"models.fallbacks",
		"treasury.daily_inference_budget",
		"budget.background_share",
		"budget.warn_at",
	}
}

// configHolderReloader keeps the daemon's live ConfigHolder synchronized with
// reloaded config so get_config, set_config, agency, and /api/config see edits
// immediately. Returns nil for OwnedConfigFields so it never falsely claims
// restart-only fields as live-applied.
type configHolderReloader struct {
	holder *core.ConfigHolder
}

func (r configHolderReloader) ApplyConfig(_ context.Context, _, next *core.Config) error {
	if r.holder == nil || next == nil {
		return nil
	}
	cp := *next
	r.holder.Store(&cp)
	return nil
}

func (configHolderReloader) OwnedConfigFields() []string { return nil }

// pipelineReloader live-applies turn envelope, memory/session tuning, delegation,
// checkpoint, authority claim, Obsidian vault, and configured-access settings
// onto the active Pipeline without restarting the daemon (KOP-84).
type pipelineReloader struct {
	pipe   *pipeline.Pipeline
	access *capabilitySummaryAdapter
}

func (r pipelineReloader) ApplyConfig(_ context.Context, _, next *core.Config) error {
	if next == nil {
		return nil
	}
	if r.pipe != nil {
		r.pipe.ApplyHotConfig(next)
	}
	if r.access != nil {
		r.access.ApplyHotConfig(next)
	}
	log.Info().
		Bool("delegation_enabled", next.Agent.DelegationEnabled).
		Int("history_rehydration_messages", next.Sessions.EffectiveHistoryRehydrationMessages()).
		Msg("pipeline settings applied from config reload")
	return nil
}

func (pipelineReloader) OwnedConfigFields() []string {
	return []string{
		"agent.delegation_enabled",
		"obsidian.vault_path",
		"security.allowlist_authority",
		"security.trusted_authority",
		"security.api_authority",
		"turn_envelopes",
		"memory.turn_budget_tokens",
		"memory.complex_budget_factor",
		"memory.long_conversation_budget_factor",
		"memory.long_conversation_turns",
		"memory.active_context_budget_tokens",
		"memory.correction_capture",
		"context.checkpoint_enabled",
		"context.checkpoint_interval_turns",
		"sessions.history_rehydration_messages",
	}
}

// toolSearchReloader live-applies tool_search pruning settings onto
// prunerAdapter without restarting the daemon (KOP-84).
type toolSearchReloader struct {
	pruner *prunerAdapter
}

func (r toolSearchReloader) ApplyConfig(_ context.Context, _, next *core.Config) error {
	if r.pruner == nil || next == nil {
		return nil
	}
	r.pruner.ApplyHotConfig(next)
	log.Info().
		Int("top_k", next.ToolSearch.TopK).
		Int("token_budget", next.ToolSearch.TokenBudget).
		Msg("tool search settings applied from config reload")
	return nil
}

func (toolSearchReloader) OwnedConfigFields() []string {
	return []string{
		"tool_search.enabled",
		"tool_search.top_k",
		"tool_search.token_budget",
		"tool_search.always_include",
	}
}
