package workspacestate

import (
	"context"
	"errors"
	"runtime"
	"strings"
	"time"

	"github.com/rs/zerolog/log"

	"roboticus/internal/agentstate"
	"roboticus/internal/core"
	"roboticus/internal/db"
)

var ErrUnknownChannel = errors.New("unknown channel platform")

func BuildState(ctx context.Context, store *db.Store, cfg *core.Config, processStart time.Time) (map[string]any, error) {
	dbStats := store.Stats()
	rq := db.NewRouteQueries(store)
	sessionCount, err := rq.CountActiveSessions(ctx)
	if err != nil {
		log.Warn().Err(err).Msg("failed to query active session count")
	}

	agents, registryErr := agentstate.BuildRegistryView(ctx, store, cfg)
	if registryErr != nil {
		log.Warn().Err(registryErr).Msg("failed to query agent registry")
	}

	var lastEventAt *string
	if traceTS, err := rq.LatestPipelineTraceTime(ctx); err == nil && traceTS.Valid {
		lastEventAt = &traceTS.String
	}

	var activeTaskSummary *string
	var activeTaskPercentage *int
	if goal, pct, err := rq.ActiveTaskSummary(ctx); err == nil && goal != "" {
		activeTaskSummary = &goal
		activeTaskPercentage = &pct
	}

	resp := map[string]any{
		"uptime":          time.Since(processStart).Seconds(),
		"goroutines":      runtime.NumGoroutine(),
		"connections":     dbStats.OpenConnections,
		"active_sessions": sessionCount,
		"db_in_use":       dbStats.InUse,
		"db_idle":         dbStats.Idle,
		"status":          "running",
		"agents":          agents,
		"systems":         CanvasSystems(),
		"updated_at":      time.Now().UTC().Format(time.RFC3339),
	}
	if lastEventAt != nil {
		resp["last_event_at"] = *lastEventAt
	}
	if activeTaskSummary != nil {
		resp["active_task_summary"] = *activeTaskSummary
		resp["active_task_percentage"] = *activeTaskPercentage
	}
	resp["idle_agents_count"] = CountIdleNonOrchestratorAgents(agents)
	return resp, registryErr
}

func CanvasSystems() []map[string]any {
	return []map[string]any{
		{"id": "llm", "name": "LLM Inference", "kind": "Inference", "x": 0.18, "y": 0.22},
		{"id": "memory", "name": "Memory", "kind": "Storage", "x": 0.82, "y": 0.22},
		{"id": "exec", "name": "Code Execution", "kind": "Execution", "x": 0.18, "y": 0.78},
		{"id": "blockchain", "name": "Blockchain", "kind": "Blockchain", "x": 0.82, "y": 0.78},
		{"id": "web", "name": "Web / APIs", "kind": "Tool", "x": 0.50, "y": 0.12},
		{"id": "files", "name": "File System", "kind": "Tool", "x": 0.50, "y": 0.88},
		{"id": "tools_plugins", "name": "Tools / Plugins", "kind": "Plugin", "x": 0.965, "y": 0.50},
		{"id": "shelter", "name": "Idle Subagents", "kind": "Shelter", "x": 0.035, "y": 0.50},
	}
}

func CountIdleNonOrchestratorAgents(agents []map[string]any) int {
	count := 0
	for _, agent := range agents {
		role, _ := agent["role"].(string)
		if strings.EqualFold(role, "orchestrator") {
			continue
		}
		state, _ := agent["state"].(string)
		activity, _ := agent["activity"].(string)
		if strings.EqualFold(state, "idle") || strings.EqualFold(activity, "idle") || strings.TrimSpace(activity) == "" {
			count++
		}
	}
	return count
}

type ChannelProbe struct {
	Platform   string `json:"platform"`
	Configured bool   `json:"configured"`
	Enabled    bool   `json:"enabled"`
	Sent       bool   `json:"sent"`
	Recipient  string `json:"recipient,omitempty"`
	Note       string `json:"note,omitempty"`
	// Awaiting reports that the test message was sent and the daemon is now waiting
	// for the operator's reply to confirm two-way delivery. Token tags that pending
	// test so the dashboard can correlate the eventual confirmation in the channels
	// snapshot.
	Awaiting bool   `json:"awaiting,omitempty"`
	Token    string `json:"token,omitempty"`
}

// ChannelTestSender sends a real ASYNCHRONOUS round-trip test message through a
// live channel adapter and returns the recipient it targeted plus a correlation
// token. It is implemented by the daemon (which holds the running adapters and
// credentials); the interface lives here so the state/orchestration layer can
// drive a live test without importing the channel/daemon packages. SendTestMessage
// returns immediately after sending (it does not block on a human reply); the
// reply is correlated later by the inbound poll loop and surfaced via the channels
// snapshot. CancelTest cancels an awaiting test for a platform.
type ChannelTestSender interface {
	SendTestMessage(ctx context.Context, platform string) (recipient string, token string, err error)
	CancelTest(platform string) bool
}

// TestChannelLive probes the channel config AND, when a live sender is available
// and the channel is enabled, sends a real test message and reports whether it was
// delivered. It is the shared path behind both the HTTP route and the WS control
// handler so the "Test" button actually does something instead of re-reporting
// config. It never turns a send failure into a request error: the failure is
// reported in-band (Sent=false + Note) so the user sees it in the UI (fail-loud,
// in their channel), exactly as Rule 13 intends.
func TestChannelLive(ctx context.Context, cfg *core.Config, sender ChannelTestSender, platform string) (ChannelProbe, error) {
	probe, err := TestChannel(cfg, platform)
	if err != nil {
		return probe, err
	}
	if !probe.Enabled {
		probe.Note = "channel is not enabled; nothing sent"
		return probe, nil
	}
	if sender == nil {
		probe.Note = "live test send unavailable here (run it against the running daemon)"
		return probe, nil
	}
	recipient, token, sendErr := sender.SendTestMessage(ctx, platform)
	if sendErr != nil {
		probe.Note = "test send failed: " + sendErr.Error()
		return probe, nil
	}
	probe.Sent = true
	probe.Recipient = recipient
	probe.Awaiting = true
	probe.Token = token
	probe.Note = "waiting for your reply"
	return probe, nil
}

func TestChannel(cfg *core.Config, platform string) (ChannelProbe, error) {
	platform = strings.TrimSpace(platform)
	if cfg == nil || platform == "" {
		return ChannelProbe{}, ErrUnknownChannel
	}
	var configured, enabled bool
	switch platform {
	case "telegram":
		configured = cfg.Channels.Telegram != nil
		enabled = configured && cfg.Channels.Telegram.Enabled
	case "whatsapp":
		configured = cfg.Channels.WhatsApp != nil
		enabled = configured && cfg.Channels.WhatsApp.Enabled
	case "discord":
		configured = cfg.Channels.Discord != nil
		enabled = configured && cfg.Channels.Discord.Enabled
	case "slack":
		configured = cfg.Channels.Slack != nil
		enabled = configured && cfg.Channels.Slack.Enabled
	case "signal":
		configured = cfg.Channels.Signal != nil
		enabled = configured && cfg.Channels.Signal.Enabled
	case "email":
		configured = cfg.Channels.Email != nil
		enabled = configured && cfg.Channels.Email.Enabled
	case "matrix":
		configured = cfg.Matrix.HomeserverURL != ""
		enabled = cfg.Matrix.Enabled
	default:
		return ChannelProbe{}, ErrUnknownChannel
	}
	return ChannelProbe{Platform: platform, Configured: configured, Enabled: enabled}, nil
}
