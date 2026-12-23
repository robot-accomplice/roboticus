package daemon

import (
	"context"
	"strings"

	"github.com/rs/zerolog/log"

	"kopos/engine/events"
	"kopos/internal/agent/policy"
	"kopos/internal/api"
	"kopos/internal/core"
	"kopos/internal/llm"
)

// newDaemonConfigWatcher wires the core config hot-reload watcher to the
// daemon's observability surfaces: config lifecycle events are logged and
// bridged onto the api.EventBus so dashboard/WebSocket clients see reloads,
// validation failures, and rollbacks as they happen. Returns nil when
// configPath is empty (embedded/test boots without a config file).
func newDaemonConfigWatcher(configPath string, eventBus *api.EventBus, exec *executorAdapter, pol *policy.Engine, llmSvc *llm.Service) *core.ConfigWatcher {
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
	if exec != nil || pol != nil {
		w.Register("execution", executionReloader{exec: exec, policy: pol})
	}
	if llmSvc != nil {
		w.Register("models_and_budget", modelsAndBudgetReloader{llmSvc: llmSvc})
	}
	return w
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
