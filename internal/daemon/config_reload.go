package daemon

import (
	"context"
	"strings"

	"github.com/rs/zerolog/log"

	"roboticus/engine/events"
	"roboticus/internal/api"
	"roboticus/internal/core"
)

// newDaemonConfigWatcher wires the core config hot-reload watcher to the
// daemon's observability surfaces: config lifecycle events are logged and
// bridged onto the api.EventBus so dashboard/WebSocket clients see reloads,
// validation failures, and rollbacks as they happen. Returns nil when
// configPath is empty (embedded/test boots without a config file).
func newDaemonConfigWatcher(configPath string, eventBus *api.EventBus) *core.ConfigWatcher {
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

func (logLevelReloader) ApplyConfig(_ context.Context, old, new *core.Config) error {
	if new == nil {
		return nil
	}
	if old != nil && old.Agent.LogLevel == new.Agent.LogLevel {
		return nil
	}
	core.SetLogLevel(new.Agent.LogLevel)
	log.Info().Str("log_level", new.Agent.LogLevel).Msg("log level applied from config reload")
	return nil
}

// OwnedConfigFields declares the ONE knob this reloader live-applies. Deliberately the leaf
// path and not "agent": claiming the section would tell an operator that agent.workspace or
// agent.max_turns took effect on reload when nothing applied them.
func (logLevelReloader) OwnedConfigFields() []string { return []string{"agent.log_level"} }
