package api

import (
	"encoding/json"
	"sync"

	"roboticus/internal/api/routes"
)

// WebSocket message types — client → server.
const (
	MsgSubscribe   = "subscribe"
	MsgUnsubscribe = "unsubscribe"
	MsgControl     = "control"
)

// WebSocket topic names — correspond to dashboard data domains.
const (
	TopicAgentStatus     = "agent.status"
	TopicWorkspace       = "workspace"
	TopicModels          = "models"
	TopicLocalRuntime    = "local_runtime"
	TopicComparison      = "comparison"
	TopicSessions        = "sessions"
	TopicMemory          = "memory"
	TopicStats           = "stats"
	TopicTraces          = "traces"
	TopicSkills          = "skills"
	TopicCron            = "cron"
	TopicConfig          = "config"
	TopicPlugins         = "plugins"
	TopicChannels        = "channels"
	TopicWallet          = "wallet"
	TopicRoster          = "roster"
	TopicSubagents       = "subagents"
	TopicServices        = "services"
	TopicRecommendations = "recommendations"
	TopicMCP             = "mcp"
	TopicBreakers        = "breakers"
	TopicRouting         = "routing"
	TopicApprovals       = "approvals"
	TopicLogs            = "logs"
	TopicThemes          = "themes"
	TopicMediaDevices    = "media.devices"
	TopicAgency          = "agency"
	TopicTaskBoard       = "tasks"

	// TopicOutbound is defined by the routes package, beside the handlers that raise it.
	TopicOutbound = routes.TopicOutbound
)

// ClientMessage is a typed envelope for client → server WebSocket messages.
type ClientMessage struct {
	Type   string          `json:"type"`
	Topics []string        `json:"topics,omitempty"`
	Data   json.RawMessage `json:"data,omitempty"`
}

// ServerMessage is a typed envelope for server → client push messages.
type ServerMessage struct {
	Type      string `json:"type"`
	Data      any    `json:"data,omitempty"`
	Timestamp string `json:"timestamp,omitempty"`
}

// ControlCommand is the client payload for explicit runtime control actions.
// Control actions are not ordinary API mutations; handlers must delegate to
// the appropriate connector-agnostic service before acknowledging success.
type ControlCommand struct {
	Command          string         `json:"command"`
	Patch            map[string]any `json:"patch,omitempty"`
	ConfirmAuthority bool           `json:"confirm_authority,omitempty"`
	ConfirmUnsafe    bool           `json:"confirm_unsafe,omitempty"`
	ConfirmationText string         `json:"confirmation_text,omitempty"`
}

// TopicRegistry tracks per-connection topic subscriptions.
type TopicRegistry struct {
	mu     sync.RWMutex
	topics map[string]struct{}
}

// NewTopicRegistry creates an empty topic registry.
func NewTopicRegistry() *TopicRegistry {
	return &TopicRegistry{topics: make(map[string]struct{})}
}

// Subscribe adds topics to the registry.
func (tr *TopicRegistry) Subscribe(topics []string) {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	for _, t := range topics {
		tr.topics[t] = struct{}{}
	}
}

// Unsubscribe removes topics from the registry.
func (tr *TopicRegistry) Unsubscribe(topics []string) {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	for _, t := range topics {
		delete(tr.topics, t)
	}
}

// Has returns true if the given topic is subscribed.
func (tr *TopicRegistry) Has(topic string) bool {
	tr.mu.RLock()
	defer tr.mu.RUnlock()
	_, ok := tr.topics[topic]
	return ok
}

// All returns a copy of all subscribed topics.
func (tr *TopicRegistry) All() []string {
	tr.mu.RLock()
	defer tr.mu.RUnlock()
	out := make([]string, 0, len(tr.topics))
	for t := range tr.topics {
		out = append(out, t)
	}
	return out
}
