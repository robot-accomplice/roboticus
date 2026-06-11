package api

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/rs/zerolog/log"

	"roboticus/internal/agent/tools"
	"roboticus/internal/agentstate"
	"roboticus/internal/api/routes"
	"roboticus/internal/channel"
	"roboticus/internal/channelstate"
	"roboticus/internal/core"
	"roboticus/internal/cronstate"
	"roboticus/internal/db"
	"roboticus/internal/llm"
	"roboticus/internal/mcp"
	"roboticus/internal/mcpstate"
	"roboticus/internal/mediaegress"
	"roboticus/internal/mediaingress"
	"roboticus/internal/pipeline"
	"roboticus/internal/plugin"
	"roboticus/internal/pluginstate"
	"roboticus/internal/schedule"
	"roboticus/internal/sessionstate"
	"roboticus/internal/skillstate"
	"roboticus/internal/statsstate"
	"roboticus/internal/themestate"
	"roboticus/internal/turnstate"
	"roboticus/internal/walletstate"
	"roboticus/internal/workspacestate"
)

// EventBus is a publish/subscribe hub for real-time events over WebSocket.
type EventBus struct {
	mu          sync.RWMutex
	subscribers map[chan string]struct{}
	capacity    int
}

// NewEventBus creates an event bus with the given subscriber buffer capacity.
func NewEventBus(capacity int) *EventBus {
	return &EventBus{
		subscribers: make(map[chan string]struct{}),
		capacity:    capacity,
	}
}

// Publish sends an event to all subscribers. Non-blocking: drops if subscriber is full.
func (eb *EventBus) Publish(event string) {
	eb.mu.RLock()
	defer eb.mu.RUnlock()
	for ch := range eb.subscribers {
		select {
		case ch <- event:
		default:
			// Drop if subscriber can't keep up.
		}
	}
}

// Subscribe returns a channel that receives events. Call Unsubscribe when done.
func (eb *EventBus) Subscribe() chan string {
	ch := make(chan string, eb.capacity)
	eb.mu.Lock()
	eb.subscribers[ch] = struct{}{}
	eb.mu.Unlock()
	return ch
}

// Unsubscribe removes a subscriber channel.
func (eb *EventBus) Unsubscribe(ch chan string) {
	eb.mu.Lock()
	delete(eb.subscribers, ch)
	eb.mu.Unlock()
	close(ch)
}

// TopicSnapshotFunc returns a JSON-serializable snapshot for a topic.
// Used to push initial state when a client subscribes.
type TopicSnapshotFunc func() any

// WSHandlerDeps bundles dependencies for the WebSocket handler.
type WSHandlerDeps struct {
	Bus                      *EventBus
	APIKey                   string
	Tickets                  *TicketStore
	Store                    *db.Store
	Config                   *core.Config
	ConfigPath               string
	Keystore                 *core.Keystore
	LLM                      *llm.Service
	Pipeline                 pipeline.Runner
	AgentName                string
	Plugins                  *plugin.Registry
	Tools                    *tools.Registry
	Embeddings               *llm.EmbeddingClient
	ReprovisionEmbedder      func(context.Context) (llm.EmbeddingTier, error)
	MCP                      *mcp.ConnectionManager
	MCPSurface               mcpstate.ToolSurface
	ReloadSkills             func(context.Context) error
	ApplyAgencyRuntimeConfig func(context.Context, core.AgencyConfig) (map[string]any, error)
	Snapshots                map[string]TopicSnapshotFunc // topic → snapshot generator
}

func effectiveWSConfigPath(deps WSHandlerDeps) string {
	if strings.TrimSpace(deps.ConfigPath) != "" {
		return deps.ConfigPath
	}
	return core.ConfigFilePath()
}

const (
	base64ExpansionRatio                  = 4.0 / 3.0
	websocketReadLimitOverheadBytes int64 = 256 << 10
)

func websocketReadLimitBytes(cfg *core.Config) int64 {
	effective := core.DefaultConfig()
	if cfg != nil {
		effective = *cfg
	}
	mediaBytes := effective.Multimodal.MaxImageSizeBytes +
		effective.Multimodal.MaxAudioSizeBytes +
		effective.Multimodal.MaxVideoSizeBytes +
		effective.Multimodal.MaxDocumentSizeBytes
	if mediaBytes <= 0 {
		return int64(core.MaxUserMessageBytes) + websocketReadLimitOverheadBytes
	}
	return int64(float64(mediaBytes)*base64ExpansionRatio) + websocketReadLimitOverheadBytes
}

func websocketControlAccessAllowed(apiKey, remoteAddr string) bool {
	if apiKey != "" {
		return true
	}
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		host = remoteAddr
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func websocketOriginPatterns() []string {
	return []string{"localhost:*", "127.0.0.1:*", "[::1]:*"}
}

// HandleWebSocket upgrades an HTTP connection to a WebSocket and streams events.
// Supports topic-based subscriptions: clients send {"type":"subscribe","topics":["workspace","stats"]}
// and only receive events matching their subscribed topics. Unfiltered events (like pipeline
// lifecycle events) are always delivered.
func HandleWebSocket(deps WSHandlerDeps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !websocketControlAccessAllowed(deps.APIKey, r.RemoteAddr) {
			http.Error(w, "websocket control requires loopback when no API key is configured", http.StatusForbidden)
			return
		}

		// Ticket validation: if API key is configured, require a valid ticket.
		if deps.APIKey != "" && deps.Tickets != nil {
			ticket := r.URL.Query().Get("ticket")
			if ticket == "" || !deps.Tickets.Validate(ticket) {
				http.Error(w, "invalid or expired ticket", http.StatusUnauthorized)
				return
			}
		}

		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
			OriginPatterns: websocketOriginPatterns(),
		})
		if err != nil {
			log.Warn().Err(err).Msg("websocket upgrade failed")
			return
		}
		conn.SetReadLimit(websocketReadLimitBytes(deps.Config))
		defer func() { _ = conn.CloseNow() }()

		ctx := r.Context()
		topics := NewTopicRegistry()

		// Send welcome message.
		welcome, _ := json.Marshal(map[string]string{
			"type":      "connected",
			"timestamp": time.Now().UTC().Format(time.RFC3339),
		})
		_ = conn.Write(ctx, websocket.MessageText, welcome)

		// Subscribe to EventBus.
		sub := deps.Bus.Subscribe()
		defer deps.Bus.Unsubscribe(sub)

		// Ping tickers for keepalive.
		pingTicker := time.NewTicker(30 * time.Second)
		defer pingTicker.Stop()

		jsonPingTicker := time.NewTicker(30 * time.Second)
		defer jsonPingTicker.Stop()

		// Idle timeout.
		idleTimeout := 90 * time.Second
		idleTimer := time.NewTimer(idleTimeout)
		defer idleTimer.Stop()

		// writeLock serializes writes to the WebSocket connection.
		var writeLock sync.Mutex
		writeJSON := func(data []byte) error {
			writeLock.Lock()
			defer writeLock.Unlock()
			return conn.Write(ctx, websocket.MessageText, data)
		}

		// pushSnapshot sends the current state for a topic.
		pushSnapshot := func(topic string) {
			if deps.Snapshots == nil {
				return
			}
			fn, ok := deps.Snapshots[topic]
			if !ok {
				return
			}
			snap := fn()
			if snap == nil {
				return
			}
			payload, err := json.Marshal(ServerMessage{
				Type:      topic + ".snapshot",
				Data:      snap,
				Timestamp: time.Now().UTC().Format(time.RFC3339),
			})
			if err != nil {
				return
			}
			_ = writeJSON(payload)
		}

		// Read pump — parses client messages and routes them.
		clientDone := make(chan struct{})
		go func() {
			defer close(clientDone)
			for {
				_, msg, err := conn.Read(ctx)
				if err != nil {
					return
				}
				// Reset idle timer on any client message.
				if !idleTimer.Stop() {
					select {
					case <-idleTimer.C:
					default:
					}
				}
				idleTimer.Reset(idleTimeout)

				// Parse client message.
				var cm ClientMessage
				if err := json.Unmarshal(msg, &cm); err != nil {
					continue // ignore malformed messages
				}

				switch cm.Type {
				case MsgSubscribe:
					topics.Subscribe(cm.Topics)
					// Push initial snapshot for each newly subscribed topic.
					for _, t := range cm.Topics {
						pushSnapshot(t)
					}
					ack, _ := json.Marshal(map[string]any{
						"type": "subscribed", "topics": cm.Topics,
					})
					_ = writeJSON(ack)

				case MsgUnsubscribe:
					topics.Unsubscribe(cm.Topics)
					ack, _ := json.Marshal(map[string]any{
						"type": "unsubscribed", "topics": cm.Topics,
					})
					_ = writeJSON(ack)

				case MsgControl:
					reply := handleWebSocketControl(ctx, deps, cm.Data)
					payload, _ := json.Marshal(reply)
					_ = writeJSON(payload)

				default:
					// Unknown message type — ack and ignore.
					ack, _ := json.Marshal(map[string]string{"type": "ack"})
					_ = writeJSON(ack)
				}
			}
		}()

		// Write pump — forwards EventBus events to the client.
		for {
			select {
			case <-ctx.Done():
				_ = conn.Close(websocket.StatusNormalClosure, "server shutting down")
				return
			case <-clientDone:
				return
			case <-idleTimer.C:
				_ = conn.Close(websocket.StatusNormalClosure, "idle timeout")
				return
			case <-pingTicker.C:
				_ = conn.Ping(ctx)
			case <-jsonPingTicker.C:
				jsonPing, _ := json.Marshal(map[string]string{
					"type":      "ping",
					"timestamp": time.Now().UTC().Format(time.RFC3339),
				})
				_ = writeJSON(jsonPing)
			case event := <-sub:
				// Filter: only deliver events matching subscribed topics.
				// Pipeline lifecycle events (agent_working, stream_start, etc.) are always delivered.
				if shouldDeliverEvent(event, topics) {
					if err := writeJSON([]byte(event)); err != nil {
						return
					}
				}
			}
		}
	}
}

// shouldDeliverEvent checks if an event should be sent to this client based on topic subscriptions.
// Pipeline lifecycle events are always delivered. Topic-prefixed events (e.g., "workspace.state")
// require a matching subscription.
func shouldDeliverEvent(event string, topics *TopicRegistry) bool {
	// Fast path: try to extract the event type.
	var envelope struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal([]byte(event), &envelope); err != nil {
		return true // deliver unparseable events (defensive)
	}

	// Pipeline lifecycle events are always delivered (no topic filter).
	switch envelope.Type {
	case "connected", "ping", "ack",
		"agent_working", "agent_idle", "agent_moved",
		"agent_started", "agent_stopped", "agent_error",
		"stream_start", "stream_chunk", "stream_end",
		"model_selection", "model_shift",
		"skill_activated", "a2a_interaction",
		"agent.reply":
		return true
	}

	// Topic-prefixed events: match "workspace.state" against "workspace" subscription.
	for _, sep := range []string{"."} {
		for i := 0; i < len(envelope.Type); i++ {
			if string(envelope.Type[i]) == sep {
				topicPrefix := envelope.Type[:i]
				if topics.Has(topicPrefix) {
					return true
				}
				break
			}
		}
	}

	// Exact topic match.
	if topics.Has(envelope.Type) {
		return true
	}

	// If no topics subscribed at all, deliver everything (backward compat).
	if len(topics.All()) == 0 {
		return true
	}

	return false
}

const (
	controlAgencyConfigPatch = "agency.config.patch"
	controlConfigPatch       = "config.patch"
	controlConfigRawUpdate   = "config.raw.update"
	controlKeystoreUnlock    = "keystore.unlock"
	controlProviderKeySet    = "provider.key.set"
	controlProviderKeyDelete = "provider.key.delete"
	controlChannelTest       = "channel.test"
	controlDeadLetterReplay  = "dead_letter.replay"
	controlMCPCatalogList    = "mcp.catalog.list"
	controlMCPServerTest     = "mcp.server.test"
	controlMCPToolsRefresh   = "mcp.tools.refresh"
	controlBreakerReset      = "routing.breaker.reset"
	controlRosterModelPatch  = "roster.model.patch"
	controlProvisionEmbedder = "models.provision-embedder"
	controlPluginInstall     = "plugin.catalog.install"
	controlSkillsReload      = "skills.reload"
	controlSkillInstall      = "skill.catalog.install"
	controlSkillActivate     = "skill.catalog.activate"
	controlSkillUpdate       = "skill.update"
	controlSkillSourceRead   = "skill.source.read"
	controlSkillSourceUpdate = "skill.source.update"
	controlSkillToggle       = "skill.toggle"
	controlSkillDelete       = "skill.delete"
	controlThemeInstall      = "theme.catalog.install"
	controlThemeUninstall    = "theme.catalog.uninstall"
	controlSubagentCreate    = "subagent.create"
	controlSubagentUpdate    = "subagent.update"
	controlSubagentToggle    = "subagent.toggle"
	controlSubagentDelete    = "subagent.delete"
	controlAgentMessageSend  = "agent.message.send"
	controlSessionsCreate    = "sessions.create"
	controlSessionsDetail    = "sessions.detail"
	controlSessionsArchive   = "sessions.archive"
	controlSessionsDelete    = "sessions.delete"
	controlTurnDetail        = "turn.detail"
	controlTurnFeedback      = "turn.feedback"
	controlTurnAnalyze       = "turn.analyze"
	controlRecommendations   = "recommendations.generate"
	controlServiceTask       = "service_task.transition"
	controlCronCreate        = "cron.create"
	controlCronUpdate        = "cron.update"
	controlCronDelete        = "cron.delete"
	controlCronRun           = "cron.run"
	controlDBMaintenance     = "db.maintenance.run"
	authorityConfirmation    = "CONFIRM AGENCY AUTHORITY CHANGE"
)

func handleWebSocketControl(ctx context.Context, deps WSHandlerDeps, data json.RawMessage) ServerMessage {
	var cmd ControlCommand
	if err := json.Unmarshal(data, &cmd); err != nil {
		return controlError("control.error", "invalid_request", "invalid control payload", nil)
	}
	switch strings.TrimSpace(cmd.Command) {
	case controlAgencyConfigPatch:
		return handleAgencyConfigControl(ctx, deps, cmd)
	case controlConfigPatch:
		return handleConfigPatchControl(ctx, deps, cmd)
	case controlConfigRawUpdate:
		return handleConfigRawUpdateControl(deps, cmd)
	case controlKeystoreUnlock:
		return handleKeystoreUnlockControl(cmd)
	case controlProviderKeySet:
		return handleProviderKeySetControl(deps, cmd)
	case controlProviderKeyDelete:
		return handleProviderKeyDeleteControl(deps, cmd)
	case controlChannelTest:
		return handleChannelTestControl(deps, cmd)
	case controlDeadLetterReplay:
		return handleDeadLetterReplayControl(ctx, deps, cmd)
	case controlMCPCatalogList:
		return handleMCPCatalogListControl(ctx, deps, cmd)
	case controlMCPServerTest:
		return handleMCPServerTestControl(ctx, deps, cmd)
	case controlMCPToolsRefresh:
		return handleMCPToolsRefreshControl(ctx, deps, cmd)
	case controlBreakerReset:
		return handleBreakerResetControl(deps, cmd)
	case controlRosterModelPatch:
		return handleRosterModelControl(ctx, deps, cmd)
	case controlProvisionEmbedder:
		return handleProvisionEmbedderControl(ctx, deps, cmd)
	case controlDBMaintenance:
		return handleDBMaintenanceControl(ctx, deps, cmd)
	case controlPluginInstall:
		return handlePluginInstallControl(ctx, deps, cmd)
	case controlSkillsReload:
		return handleSkillsReloadControl(ctx, deps, cmd)
	case controlSkillInstall:
		return handleSkillInstallControl(ctx, deps, cmd)
	case controlSkillActivate:
		return handleSkillActivateControl(ctx, deps, cmd)
	case controlSkillUpdate:
		return handleSkillUpdateControl(ctx, deps, cmd)
	case controlSkillSourceRead:
		return handleSkillSourceReadControl(ctx, deps, cmd)
	case controlSkillSourceUpdate:
		return handleSkillSourceUpdateControl(ctx, deps, cmd)
	case controlSkillToggle:
		return handleSkillToggleControl(ctx, deps, cmd)
	case controlSkillDelete:
		return handleSkillDeleteControl(ctx, deps, cmd)
	case controlThemeInstall:
		return handleThemeInstallControl(ctx, deps, cmd)
	case controlThemeUninstall:
		return handleThemeUninstallControl(ctx, deps, cmd)
	case controlSubagentCreate:
		return handleSubagentCreateControl(ctx, deps, cmd)
	case controlSubagentUpdate:
		return handleSubagentUpdateControl(ctx, deps, cmd)
	case controlSubagentToggle:
		return handleSubagentToggleControl(ctx, deps, cmd)
	case controlSubagentDelete:
		return handleSubagentDeleteControl(ctx, deps, cmd)
	case controlSessionsCreate:
		return handleSessionsCreateControl(ctx, deps, cmd)
	case controlSessionsDetail:
		return handleSessionsDetailControl(ctx, deps, cmd)
	case controlSessionsArchive:
		return handleSessionsArchiveControl(ctx, deps, cmd)
	case controlSessionsDelete:
		return handleSessionsDeleteControl(ctx, deps, cmd)
	case controlTurnDetail:
		return handleTurnDetailControl(ctx, deps, cmd)
	case controlTurnFeedback:
		return handleTurnFeedbackControl(ctx, deps, cmd)
	case controlTurnAnalyze:
		return handleTurnAnalyzeControl(ctx, deps, cmd)
	case controlRecommendations:
		return handleRecommendationsGenerateControl(ctx, deps, cmd)
	case controlServiceTask:
		return handleServiceTaskTransitionControl(ctx, deps, cmd)
	case controlCronCreate:
		return handleCronCreateControl(ctx, deps, cmd)
	case controlCronUpdate:
		return handleCronUpdateControl(ctx, deps, cmd)
	case controlCronDelete:
		return handleCronDeleteControl(ctx, deps, cmd)
	case controlCronRun:
		return handleCronRunControl(ctx, deps, cmd)
	case controlAgentMessageSend:
		return handleAgentMessageControl(ctx, deps, cmd)
	default:
		return controlError("control.error", "unknown_command", "unknown control command", nil)
	}
}

func handleChannelTestControl(deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID, _ := cmd.Patch["request_id"].(string)
	platform := stringFromPatch(cmd.Patch, "platform")
	if strings.TrimSpace(platform) == "" {
		platform = stringFromPatch(cmd.Patch, "channel")
	}
	result, err := workspacestate.TestChannel(deps.Config, platform)
	if errors.Is(err, workspacestate.ErrUnknownChannel) {
		return controlErrorWithRequest("channel.test.error", "unknown_channel", "unknown channel platform", nil, requestID)
	}
	if err != nil {
		return controlErrorWithRequest("channel.test.error", "test_failed", err.Error(), nil, requestID)
	}
	return ServerMessage{
		Type: "channel.test.response",
		Data: map[string]any{
			"request_id": requestID,
			"result":     result,
			"platform":   result.Platform,
			"configured": result.Configured,
			"enabled":    result.Enabled,
		},
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

func handleDeadLetterReplayControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID, _ := cmd.Patch["request_id"].(string)
	result, err := channelstate.ReplayDeadLetter(ctx, deps.Store, stringFromPatch(cmd.Patch, "id"))
	if errors.Is(err, sql.ErrNoRows) {
		return controlErrorWithRequest("dead_letter.replay.error", "not_found", "dead-letter entry not found", nil, requestID)
	}
	if err != nil {
		return controlErrorWithRequest("dead_letter.replay.error", "replay_failed", err.Error(), nil, requestID)
	}
	if deps.Bus != nil {
		deps.Bus.NotifyTopicChanged(TopicChannels)
	}
	return ServerMessage{
		Type:      "dead_letter.replay.response",
		Data:      controlResponseData(requestID, result),
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

func handleMCPCatalogListControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID, _ := cmd.Patch["request_id"].(string)
	result := mcpstate.ReadCatalog(ctx, deps.Config)
	return ServerMessage{
		Type:      "mcp.catalog.list.response",
		Data:      controlResponseData(requestID, result),
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

func handleMCPServerTestControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID, _ := cmd.Patch["request_id"].(string)
	result, err := mcpstate.TestServer(ctx, deps.Config, stringFromPatch(cmd.Patch, "name"))
	if errors.Is(err, mcpstate.ErrServerNotFound) {
		return controlErrorWithRequest("mcp.server.test.error", "not_found", "MCP server not found", nil, requestID)
	}
	if err != nil {
		return controlErrorWithRequest("mcp.server.test.error", "test_failed", err.Error(), nil, requestID)
	}
	return ServerMessage{
		Type:      "mcp.server.test.response",
		Data:      controlResponseData(requestID, result),
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

func handleMCPToolsRefreshControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID, _ := cmd.Patch["request_id"].(string)
	result, err := mcpstate.RefreshTools(ctx, deps.MCP, deps.MCPSurface, stringFromPatch(cmd.Patch, "name"))
	if errors.Is(err, mcpstate.ErrMCPUnavailable) {
		return controlErrorWithRequest("mcp.tools.refresh.error", "unavailable", "MCP runtime unavailable", nil, requestID)
	}
	if errors.Is(err, mcpstate.ErrNotConnected) {
		return controlErrorWithRequest("mcp.tools.refresh.error", "not_connected", err.Error(), nil, requestID)
	}
	if err != nil {
		return controlErrorWithRequest("mcp.tools.refresh.error", "refresh_failed", err.Error(), nil, requestID)
	}
	if deps.Bus != nil {
		deps.Bus.NotifyTopicChanged(TopicMCP)
	}
	return ServerMessage{
		Type:      "mcp.tools.refresh.response",
		Data:      controlResponseData(requestID, result),
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

// handleProvisionEmbedderControl pulls the local embedding model if missing and
// rebinds the shared embedder in place, returning the new honest tier. The
// dashboard uses this WebSocket control seam instead of a direct internal-API
// fetch (which the dashboard runtime-blocks); reprovision is a potentially slow
// model pull, handled synchronously like skill.catalog.install.
func handleProvisionEmbedderControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID, _ := cmd.Patch["request_id"].(string)
	if deps.ReprovisionEmbedder == nil {
		return controlErrorWithRequest("models.provision-embedder.error", "provision_unavailable", "embedder provisioning is unavailable", nil, requestID)
	}
	tier, err := deps.ReprovisionEmbedder(ctx)
	if err != nil {
		return controlErrorWithRequest("models.provision-embedder.error", "provision_failed", err.Error(), nil, requestID)
	}
	if deps.Bus != nil {
		deps.Bus.NotifyTopicChanged(TopicAgentStatus)
	}
	return ServerMessage{
		Type:      "models.provision-embedder.response",
		Data:      map[string]any{"request_id": requestID, "embedding": tier},
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

func handleSkillsReloadControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID, _ := cmd.Patch["request_id"].(string)
	if deps.ReloadSkills == nil {
		return controlErrorWithRequest("skills.reload.error", "reload_unavailable", "skills reload is unavailable", nil, requestID)
	}
	if err := deps.ReloadSkills(ctx); err != nil {
		return controlErrorWithRequest("skills.reload.error", "reload_failed", err.Error(), nil, requestID)
	}
	if deps.Bus != nil {
		deps.Bus.NotifyTopicChanged(TopicSkills)
	}
	return ServerMessage{
		Type:      "skills.reload.response",
		Data:      map[string]any{"request_id": requestID, "status": "reloaded"},
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

func handleSkillInstallControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID, _ := cmd.Patch["request_id"].(string)
	result, err := skillstate.InstallFromCatalog(ctx, deps.Store, deps.Config, skillstate.InstallRequest{
		Name:    stringFromPatch(cmd.Patch, "name"),
		Content: stringFromPatch(cmd.Patch, "content"),
	})
	if err != nil {
		return skillMutationError("skill.install.error", err, requestID)
	}
	notifySkillsChanged(deps)
	return ServerMessage{
		Type:      "skill.install.response",
		Data:      skillResponseData(requestID, result),
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

func handleSkillActivateControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID, _ := cmd.Patch["request_id"].(string)
	result, err := skillstate.ActivateCatalogSkill(ctx, deps.Store, stringFromPatch(cmd.Patch, "name"))
	if err != nil {
		return skillMutationError("skill.activate.error", err, requestID)
	}
	notifySkillsChanged(deps)
	return ServerMessage{
		Type:      "skill.activate.response",
		Data:      skillResponseData(requestID, result),
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

func handleSkillUpdateControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID, _ := cmd.Patch["request_id"].(string)
	result, err := skillstate.Update(ctx, deps.Store, stringFromPatch(cmd.Patch, "id"), skillstate.UpdateRequest{
		Description: optionalStringFromPatch(cmd.Patch, "description"),
		RiskLevel:   optionalStringFromPatch(cmd.Patch, "risk_level"),
		Version:     optionalStringFromPatch(cmd.Patch, "version"),
	})
	if err != nil {
		return skillMutationError("skill.update.error", err, requestID)
	}
	notifySkillsChanged(deps)
	return ServerMessage{
		Type:      "skill.update.response",
		Data:      skillResponseData(requestID, result),
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

func handleSkillSourceReadControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID, _ := cmd.Patch["request_id"].(string)
	result, err := skillstate.ReadSource(ctx, deps.Store, deps.Config, stringFromPatch(cmd.Patch, "id"))
	if err != nil {
		return skillMutationError("skill.source.read.error", err, requestID)
	}
	return ServerMessage{
		Type:      "skill.source.read.response",
		Data:      skillResponseData(requestID, result),
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

func handleSkillSourceUpdateControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID, _ := cmd.Patch["request_id"].(string)
	result, err := skillstate.UpdateSource(ctx, deps.Store, deps.Config, skillstate.SourceUpdateRequest{
		ID:      stringFromPatch(cmd.Patch, "id"),
		Content: stringFromPatch(cmd.Patch, "content"),
	})
	if err != nil {
		return skillMutationError("skill.source.update.error", err, requestID)
	}
	notifySkillsChanged(deps)
	return ServerMessage{
		Type:      "skill.source.update.response",
		Data:      skillResponseData(requestID, result),
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

func handleSkillToggleControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID, _ := cmd.Patch["request_id"].(string)
	result, err := skillstate.Toggle(ctx, deps.Store, stringFromPatch(cmd.Patch, "id"))
	if err != nil {
		return skillMutationError("skill.toggle.error", err, requestID)
	}
	notifySkillsChanged(deps)
	return ServerMessage{
		Type:      "skill.toggle.response",
		Data:      skillResponseData(requestID, result),
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

func handleSkillDeleteControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID, _ := cmd.Patch["request_id"].(string)
	result, err := skillstate.Delete(ctx, deps.Store, stringFromPatch(cmd.Patch, "id"))
	if err != nil {
		return skillMutationError("skill.delete.error", err, requestID)
	}
	notifySkillsChanged(deps)
	return ServerMessage{
		Type:      "skill.delete.response",
		Data:      skillResponseData(requestID, result),
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

func handleThemeInstallControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID, _ := cmd.Patch["request_id"].(string)
	theme, err := themestate.InstallCatalogTheme(ctx, deps.Store, stringFromPatch(cmd.Patch, "id"))
	if err != nil {
		return themeMutationError("theme.install.error", err, requestID)
	}
	notifyThemeCatalogChanged(deps)
	return ServerMessage{
		Type:      "theme.install.response",
		Data:      controlResponseData(requestID, theme),
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

func handleThemeUninstallControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID, _ := cmd.Patch["request_id"].(string)
	err := themestate.UninstallCatalogTheme(ctx, deps.Store, stringFromPatch(cmd.Patch, "id"))
	if err != nil {
		return themeMutationError("theme.uninstall.error", err, requestID)
	}
	notifyThemeCatalogChanged(deps)
	return ServerMessage{
		Type:      "theme.uninstall.response",
		Data:      map[string]any{"request_id": requestID, "status": "uninstalled"},
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

func notifyThemeCatalogChanged(deps WSHandlerDeps) {
	if deps.Bus != nil {
		deps.Bus.NotifyTopicChanged(TopicSkills)
		deps.Bus.NotifyTopicChanged(TopicThemes)
	}
}

func themeMutationError(messageType string, err error, requestID string) ServerMessage {
	code := "mutation_failed"
	if errors.Is(err, themestate.ErrInvalidThemeRequest) {
		code = "invalid_request"
	} else if errors.Is(err, themestate.ErrThemeNotFound) {
		code = "not_found"
	} else if errors.Is(err, themestate.ErrBuiltinTheme) {
		code = "builtin_theme"
	}
	return controlErrorWithRequest(messageType, code, err.Error(), nil, requestID)
}

func notifySkillsChanged(deps WSHandlerDeps) {
	if deps.Bus != nil {
		deps.Bus.NotifyTopicChanged(TopicSkills)
	}
}

func skillMutationError(messageType string, err error, requestID string) ServerMessage {
	code := "mutation_failed"
	if errors.Is(err, db.ErrNoRowsAffected) || errors.Is(err, sql.ErrNoRows) {
		code = "not_found"
	}
	return controlErrorWithRequest(messageType, code, err.Error(), nil, requestID)
}

func skillResponseData(requestID string, result any) map[string]any {
	data := map[string]any{"request_id": requestID}
	raw, _ := json.Marshal(result)
	_ = json.Unmarshal(raw, &data)
	return data
}

func handleSubagentCreateControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID, _ := cmd.Patch["request_id"].(string)
	result, err := agentstate.CreateSubagent(ctx, deps.Store, subagentRequestFromPatch(cmd.Patch))
	if err != nil {
		return subagentMutationError("subagent.create.error", err, requestID)
	}
	notifyAgentsChanged(deps)
	return ServerMessage{
		Type:      "subagent.create.response",
		Data:      controlResponseData(requestID, result),
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

func handleSubagentUpdateControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID, _ := cmd.Patch["request_id"].(string)
	name := stringFromPatch(cmd.Patch, "name")
	result, err := agentstate.UpdateSubagent(ctx, deps.Store, name, subagentRequestFromPatch(cmd.Patch))
	if err != nil {
		return subagentMutationError("subagent.update.error", err, requestID)
	}
	notifyAgentsChanged(deps)
	return ServerMessage{
		Type:      "subagent.update.response",
		Data:      controlResponseData(requestID, result),
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

func handleSubagentToggleControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID, _ := cmd.Patch["request_id"].(string)
	result, err := agentstate.ToggleSubagent(ctx, deps.Store, stringFromPatch(cmd.Patch, "name"))
	if err != nil {
		return subagentMutationError("subagent.toggle.error", err, requestID)
	}
	notifyAgentsChanged(deps)
	return ServerMessage{
		Type:      "subagent.toggle.response",
		Data:      controlResponseData(requestID, result),
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

func handleSubagentDeleteControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID, _ := cmd.Patch["request_id"].(string)
	result, err := agentstate.DeleteSubagent(ctx, deps.Store, stringFromPatch(cmd.Patch, "name"))
	if err != nil {
		return subagentMutationError("subagent.delete.error", err, requestID)
	}
	notifyAgentsChanged(deps)
	return ServerMessage{
		Type:      "subagent.delete.response",
		Data:      controlResponseData(requestID, result),
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

func subagentRequestFromPatch(patch map[string]any) agentstate.SubagentMutationRequest {
	return agentstate.SubagentMutationRequest{
		Name:           stringFromPatch(patch, "name"),
		DisplayName:    stringFromPatch(patch, "display_name"),
		Model:          stringFromPatch(patch, "model"),
		Role:           stringFromPatch(patch, "role"),
		Description:    stringFromPatch(patch, "description"),
		FixedSkills:    stringSliceFromAny(patch["fixed_skills"]),
		FallbackModels: stringSliceFromAny(patch["fallback_models"]),
		Enabled:        optionalBoolFromPatch(patch, "enabled"),
	}
}

func notifyAgentsChanged(deps WSHandlerDeps) {
	if deps.Bus != nil {
		deps.Bus.NotifyTopicChanged(TopicRoster)
		deps.Bus.NotifyTopicChanged(TopicSubagents)
	}
}

func subagentMutationError(messageType string, err error, requestID string) ServerMessage {
	code := "mutation_failed"
	if errors.Is(err, db.ErrNoRowsAffected) {
		code = "not_found"
	}
	return controlErrorWithRequest(messageType, code, err.Error(), nil, requestID)
}

func controlResponseData(requestID string, result any) map[string]any {
	data := map[string]any{"request_id": requestID}
	raw, _ := json.Marshal(result)
	_ = json.Unmarshal(raw, &data)
	return data
}

func handleCronCreateControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID, _ := cmd.Patch["request_id"].(string)
	input := cronstate.JobCreate{
		Name:              stringFromPatch(cmd.Patch, "name"),
		Description:       stringFromPatch(cmd.Patch, "description"),
		ScheduleKind:      stringFromPatch(cmd.Patch, "schedule_kind"),
		ScheduleExpr:      stringFromPatch(cmd.Patch, "schedule_expr"),
		AgentID:           stringFromPatch(cmd.Patch, "agent_id"),
		PayloadJSON:       stringFromPatch(cmd.Patch, "payload_json"),
		DeliveryMode:      stringFromPatch(cmd.Patch, "delivery_mode"),
		DeliveryChannel:   stringFromPatch(cmd.Patch, "delivery_channel"),
		DeliveryRecipient: stringFromPatch(cmd.Patch, "delivery_recipient"),
	}
	if value, ok := int64FromPatch(cmd.Patch, "schedule_every_ms"); ok {
		input.ScheduleEveryMs = &value
	}
	id, err := cronstate.CreateJobRecord(ctx, deps.Store, input)
	if err != nil {
		return cronControlError("cron.create.error", err, requestID)
	}
	if deps.Bus != nil {
		deps.Bus.NotifyTopicChanged(TopicCron)
	}
	return ServerMessage{
		Type:      "cron.create.response",
		Data:      map[string]any{"request_id": requestID, "id": id, "job_id": id},
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

func handleCronUpdateControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID, _ := cmd.Patch["request_id"].(string)
	id := stringFromPatch(cmd.Patch, "id")
	input := cronstate.JobUpdate{
		Name:              optionalStringFromPatch(cmd.Patch, "name"),
		Description:       optionalStringFromPatch(cmd.Patch, "description"),
		ScheduleKind:      optionalStringFromPatch(cmd.Patch, "schedule_kind"),
		ScheduleExpr:      optionalStringFromPatch(cmd.Patch, "schedule_expr"),
		Enabled:           optionalBoolFromPatch(cmd.Patch, "enabled"),
		PayloadJSON:       optionalStringFromPatch(cmd.Patch, "payload_json"),
		DeliveryMode:      optionalStringFromPatch(cmd.Patch, "delivery_mode"),
		DeliveryChannel:   optionalStringFromPatch(cmd.Patch, "delivery_channel"),
		DeliveryRecipient: optionalStringFromPatch(cmd.Patch, "delivery_recipient"),
	}
	if err := cronstate.UpdateJobRecord(ctx, deps.Store, id, input); err != nil {
		if errors.Is(err, cronstate.ErrNoChanges) {
			return ServerMessage{
				Type:      "cron.update.response",
				Data:      map[string]any{"request_id": requestID, "status": "no changes"},
				Timestamp: time.Now().UTC().Format(time.RFC3339),
			}
		}
		return cronControlError("cron.update.error", err, requestID)
	}
	if deps.Bus != nil {
		deps.Bus.NotifyTopicChanged(TopicCron)
	}
	return ServerMessage{
		Type:      "cron.update.response",
		Data:      map[string]any{"request_id": requestID, "status": "updated"},
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

func handleCronDeleteControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID, _ := cmd.Patch["request_id"].(string)
	id := stringFromPatch(cmd.Patch, "id")
	if err := cronstate.DeleteJob(ctx, deps.Store, id); err != nil {
		return cronControlError("cron.delete.error", err, requestID)
	}
	if deps.Bus != nil {
		deps.Bus.NotifyTopicChanged(TopicCron)
	}
	return ServerMessage{
		Type:      "cron.delete.response",
		Data:      map[string]any{"request_id": requestID, "status": "deleted"},
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

func handleCronRunControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID, _ := cmd.Patch["request_id"].(string)
	id := stringFromPatch(cmd.Patch, "id")
	agentName := strings.TrimSpace(deps.AgentName)
	if agentName == "" {
		agentName = "Roboticus"
	}
	outcome, err := routes.ExecuteCronJobNow(ctx, deps.Pipeline, deps.Store, id, agentName, "dashboard-control")
	if err != nil {
		return cronControlError("cron.run.error", err, requestID)
	}
	if outcome == nil {
		return controlErrorWithRequest("cron.run.error", "run_failed", "cron job produced no outcome", nil, requestID)
	}
	if deps.Bus != nil {
		deps.Bus.NotifyTopicChanged(TopicCron)
	}
	return ServerMessage{
		Type:      "cron.run.response",
		Data:      cronRunResponseData(requestID, outcome),
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

func cronRunResponseData(requestID string, outcome *pipeline.Outcome) map[string]any {
	return map[string]any{
		"request_id":  requestID,
		"status":      "success",
		"session_id":  outcome.SessionID,
		"message_id":  outcome.MessageID,
		"turn_id":     outcome.TurnID,
		"output_text": outcome.Content,
		"model":       outcome.Model,
		"tokens_in":   outcome.TokensIn,
		"tokens_out":  outcome.TokensOut,
	}
}

func cronControlError(messageType string, err error, requestID string) ServerMessage {
	code := "failed"
	switch {
	case errors.Is(err, sql.ErrNoRows), errors.Is(err, cronstate.ErrNotFound):
		code = "not_found"
	case errors.Is(err, cronstate.ErrInvalidJob), errors.Is(err, cronstate.ErrInvalidDeliveryTarget):
		code = "invalid_request"
	default:
		var leaseErr *schedule.LeaseError
		if errors.As(err, &leaseErr) {
			code = "lease_conflict"
		}
	}
	return controlErrorWithRequest(messageType, code, err.Error(), nil, requestID)
}

func handleAgentMessageControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	if deps.Pipeline == nil {
		requestID, _ := cmd.Patch["request_id"].(string)
		return controlErrorWithRequest("agent.message.error", "pipeline_unavailable", "agent message pipeline is unavailable", nil, requestID)
	}
	content, _ := cmd.Patch["content"].(string)
	sessionID, _ := cmd.Patch["session_id"].(string)
	agentID, _ := cmd.Patch["agent_id"].(string)
	requestID, _ := cmd.Patch["request_id"].(string)
	media, err := mediaAttachmentsFromPatch(cmd.Patch["media"])
	if err != nil {
		return controlErrorWithRequest("agent.message.error", "invalid_media", err.Error(), nil, requestID)
	}
	if strings.TrimSpace(content) == "" && len(media) == 0 {
		return controlErrorWithRequest("agent.message.error", "empty_content", "message content is required", nil, requestID)
	}
	if strings.TrimSpace(agentID) == "" {
		agentID = "default"
	}
	agentName := strings.TrimSpace(deps.AgentName)
	if agentName == "" {
		agentName = "Roboticus"
	}
	cfg := core.DefaultConfig()
	if deps.Config != nil {
		cfg = *deps.Config
	}
	prepared, err := mediaingress.Prepare(ctx, cfg, content, media)
	if err != nil {
		return controlErrorWithRequest("agent.message.error", "media_ingress_failed", pipeline.UserVisibleFailureMessage(err), nil, requestID)
	}
	outcome, err := pipeline.RunPipeline(ctx, deps.Pipeline, pipeline.PresetDashboard(), pipeline.Input{
		Content:      prepared.Content,
		ContentParts: prepared.Parts,
		SessionID:    sessionID,
		AgentID:      agentID,
		AgentName:    agentName,
		Platform:     "websocket",
	})
	if err != nil {
		return controlErrorWithRequest("agent.message.error", "pipeline_failed", pipeline.UserVisibleFailureMessage(err), nil, requestID)
	}
	if deps.Bus != nil {
		deps.Bus.NotifyTopicChanged(TopicSessions)
	}
	var responseAudio map[string]any
	if synthesizeResponse, _ := cmd.Patch["synthesize_response"].(bool); synthesizeResponse {
		speech, speechErr := mediaegress.PrepareSpeech(ctx, cfg, "websocket", outcome.Content)
		if speechErr != nil {
			log.Warn().Err(speechErr).Str("session", outcome.SessionID).Msg("response speech synthesis failed")
		} else if speech != nil {
			responseAudio = map[string]any{
				"filename":     speech.Attachment.Filename,
				"content_type": speech.Attachment.ContentType,
				"data":         base64.StdEncoding.EncodeToString(speech.Attachment.Data),
				"size_bytes":   speech.Attachment.SizeBytes,
				"backend":      speech.Backend,
				"voice":        speech.Voice,
			}
		}
	}
	return ServerMessage{
		Type: "agent.message.response",
		Data: map[string]any{
			"request_id":  requestID,
			"session_id":  outcome.SessionID,
			"message_id":  outcome.MessageID,
			"turn_id":     outcome.TurnID,
			"content":     outcome.Content,
			"model":       outcome.Model,
			"tokens_in":   outcome.TokensIn,
			"tokens_out":  outcome.TokensOut,
			"react_turns": outcome.ReactTurns,
			"audio":       responseAudio,
		},
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

func mediaAttachmentsFromPatch(raw any) ([]channel.MediaAttachment, error) {
	if raw == nil {
		return nil, nil
	}
	body, err := json.Marshal(raw)
	if err != nil {
		return nil, err
	}
	var media []channel.MediaAttachment
	if err := json.Unmarshal(body, &media); err != nil {
		return nil, err
	}
	return media, nil
}

func handleSessionsCreateControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	agentID, _ := cmd.Patch["agent_id"].(string)
	scope, _ := cmd.Patch["scope"].(string)
	requestID, _ := cmd.Patch["request_id"].(string)
	session, err := routes.CreateSessionRecord(ctx, deps.Store, agentID, scope)
	if err != nil {
		return controlErrorWithRequest("sessions.create.error", "create_failed", err.Error(), nil, requestID)
	}
	if deps.Bus != nil {
		deps.Bus.NotifyTopicChanged(TopicSessions)
	}
	data := map[string]any{"request_id": requestID}
	for k, v := range session {
		data[k] = v
	}
	return ServerMessage{
		Type:      "sessions.create.response",
		Data:      data,
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

func handleSessionsDetailControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	sessionID, _ := cmd.Patch["session_id"].(string)
	requestID, _ := cmd.Patch["request_id"].(string)
	detail, err := routes.BuildSessionDetailPayload(ctx, deps.Store, sessionID)
	if err != nil {
		return controlErrorWithRequest("sessions.detail.error", "detail_failed", err.Error(), nil, requestID)
	}
	detail["request_id"] = requestID
	return ServerMessage{
		Type:      "sessions.detail.response",
		Data:      detail,
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

func handleSessionsArchiveControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	sessionID, _ := cmd.Patch["session_id"].(string)
	requestID, _ := cmd.Patch["request_id"].(string)
	result, err := routes.ArchiveSessionRecord(ctx, deps.Store, sessionID)
	if err != nil {
		return controlErrorWithRequest("sessions.archive.error", "archive_failed", err.Error(), nil, requestID)
	}
	if deps.Bus != nil {
		deps.Bus.NotifyTopicChanged(TopicSessions)
	}
	data := map[string]any{"request_id": requestID}
	for k, v := range result {
		data[k] = v
	}
	return ServerMessage{
		Type:      "sessions.archive.response",
		Data:      data,
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

func handleSessionsDeleteControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	sessionID, _ := cmd.Patch["session_id"].(string)
	requestID, _ := cmd.Patch["request_id"].(string)
	result, err := routes.DeleteSessionRecord(ctx, deps.Store, sessionID)
	if err != nil {
		return controlErrorWithRequest("sessions.delete.error", "delete_failed", err.Error(), nil, requestID)
	}
	if deps.Bus != nil {
		deps.Bus.NotifyTopicChanged(TopicSessions)
	}
	data := map[string]any{"request_id": requestID}
	for k, v := range result {
		data[k] = v
	}
	return ServerMessage{
		Type:      "sessions.delete.response",
		Data:      data,
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

func handleTurnFeedbackControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID, _ := cmd.Patch["request_id"].(string)
	turnID := stringFromPatch(cmd.Patch, "turn_id")
	sessionID := stringFromPatch(cmd.Patch, "session_id")
	comment := stringFromPatch(cmd.Patch, "comment")
	grade, ok := intFromPatch(cmd.Patch, "grade")
	if !ok {
		return controlErrorWithRequest("turn.feedback.error", "invalid_request", "grade is required", nil, requestID)
	}
	input := sessionstate.TurnFeedbackInput{
		TurnID:    turnID,
		SessionID: sessionID,
		Grade:     grade,
		Comment:   comment,
	}
	var data map[string]any
	if update, _ := cmd.Patch["update"].(bool); update {
		if err := sessionstate.UpdateTurnFeedback(ctx, deps.Store, input); err != nil {
			return turnFeedbackError(err, requestID)
		}
		data = map[string]any{"request_id": requestID, "status": "updated", "turn_id": turnID}
	} else {
		result, err := sessionstate.CreateTurnFeedback(ctx, deps.Store, input)
		if err != nil {
			return turnFeedbackError(err, requestID)
		}
		data = map[string]any{"request_id": requestID, "status": "created", "id": result.ID, "turn_id": turnID}
	}
	if deps.Bus != nil {
		deps.Bus.NotifyTopicChanged(TopicSessions)
	}
	return ServerMessage{
		Type:      "turn.feedback.response",
		Data:      data,
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

func handleTurnAnalyzeControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID, _ := cmd.Patch["request_id"].(string)
	turnID := stringFromPatch(cmd.Patch, "turn_id")
	result, err := turnstate.Analyze(ctx, deps.Store, deps.LLM, turnID)
	if errors.Is(err, turnstate.ErrNotFound) {
		return controlErrorWithRequest("turn.analyze.error", "not_found", "turn not found", nil, requestID)
	}
	if err != nil {
		return controlErrorWithRequest("turn.analyze.error", "analyze_failed", err.Error(), nil, requestID)
	}
	return ServerMessage{
		Type:      "turn.analyze.response",
		Data:      controlResponseData(requestID, result),
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

func handleTurnDetailControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID, _ := cmd.Patch["request_id"].(string)
	turnID := stringFromPatch(cmd.Patch, "turn_id")
	result, err := turnstate.Detail(ctx, deps.Store, turnID)
	if errors.Is(err, turnstate.ErrNotFound) {
		return controlErrorWithRequest("turn.detail.error", "not_found", "turn not found", nil, requestID)
	}
	if err != nil {
		return controlErrorWithRequest("turn.detail.error", "detail_failed", err.Error(), nil, requestID)
	}
	return ServerMessage{
		Type:      "turn.detail.response",
		Data:      controlResponseData(requestID, result),
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

func turnFeedbackError(err error, requestID string) ServerMessage {
	code := "feedback_failed"
	if errors.Is(err, sessionstate.ErrInvalidFeedback) {
		code = "invalid_feedback"
	} else if errors.Is(err, sessionstate.ErrNotFound) {
		code = "not_found"
	}
	return controlErrorWithRequest("turn.feedback.error", code, err.Error(), nil, requestID)
}

func handleRecommendationsGenerateControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID, _ := cmd.Patch["request_id"].(string)
	period := stringFromPatch(cmd.Patch, "period")
	result, err := statsstate.GenerateRecommendationAnalysis(ctx, deps.Store, period)
	if err != nil {
		return controlErrorWithRequest("recommendations.generate.error", "generate_failed", err.Error(), nil, requestID)
	}
	return ServerMessage{
		Type:      "recommendations.generate.response",
		Data:      controlResponseData(requestID, result),
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

func handleServiceTaskTransitionControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID, _ := cmd.Patch["request_id"].(string)
	id := stringFromPatch(cmd.Patch, "id")
	status := stringFromPatch(cmd.Patch, "status")
	result, err := walletstate.TransitionServiceTask(ctx, deps.Store, id, status, walletstate.ServiceTaskTransition{
		PaymentTxHash: stringFromPatch(cmd.Patch, "payment_tx_hash"),
		FailureReason: stringFromPatch(cmd.Patch, "failure_reason"),
	})
	if errors.Is(err, db.ErrNoRowsAffected) {
		return controlErrorWithRequest("service_task.transition.error", "not_found", "service task not found", nil, requestID)
	}
	if err != nil {
		return controlErrorWithRequest("service_task.transition.error", "transition_failed", err.Error(), nil, requestID)
	}
	if deps.Bus != nil {
		deps.Bus.NotifyTopicChanged(TopicServices)
	}
	return ServerMessage{
		Type:      "service_task.transition.response",
		Data:      controlResponseData(requestID, result),
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

func handleRosterModelControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	agent, _ := cmd.Patch["agent"].(string)
	model, _ := cmd.Patch["model"].(string)
	fallbacks := stringSliceFromAny(cmd.Patch["fallbacks"])
	result, err := agentstate.PatchRosterModel(ctx, deps.Store, deps.Config, agentstate.ModelPatchRequest{
		Agent:      agent,
		Model:      model,
		Fallbacks:  fallbacks,
		ConfigPath: effectiveWSConfigPath(deps),
	})
	if err != nil {
		return controlError("roster.model.error", "apply_failed", err.Error(), nil)
	}
	if deps.Bus != nil {
		deps.Bus.NotifyTopicChanged(TopicRoster)
		deps.Bus.NotifyTopicChanged(TopicConfig)
	}
	return ServerMessage{
		Type:      "roster.model.updated",
		Data:      result,
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

func handlePluginInstallControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID, _ := cmd.Patch["request_id"].(string)
	name, _ := cmd.Patch["name"].(string)
	sourcePath, _ := cmd.Patch["source_path"].(string)
	sourceURL, _ := cmd.Patch["source_url"].(string)
	sourceSubdir, _ := cmd.Patch["source_subdir"].(string)
	content, _ := cmd.Patch["content"].(string)
	var (
		result pluginstate.InstallResult
		err    error
	)
	if strings.TrimSpace(sourcePath) != "" || strings.TrimSpace(sourceURL) != "" || strings.TrimSpace(content) != "" {
		result, err = pluginstate.InstallPlugin(ctx, deps.Config, deps.Plugins, deps.Tools, deps.Embeddings, pluginstate.InstallRequest{
			Name:         name,
			Content:      content,
			SourcePath:   sourcePath,
			SourceURL:    sourceURL,
			SourceSubdir: sourceSubdir,
		})
	} else {
		result, err = pluginstate.InstallCatalogPlugin(ctx, deps.Config, deps.Plugins, deps.Tools, deps.Embeddings, name)
	}
	if err != nil {
		return controlErrorWithRequest("plugin.install.error", "install_failed", err.Error(), nil, requestID)
	}
	if deps.Bus != nil {
		deps.Bus.NotifyTopicChanged(TopicPlugins)
		deps.Bus.NotifyTopicChanged(TopicSkills)
	}
	data := map[string]any{
		"request_id": requestID,
		"status":     result.Status,
		"name":       result.Name,
		"path":       result.Path,
	}
	return ServerMessage{
		Type:      "plugin.install.updated",
		Data:      data,
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

func handleAgencyConfigControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	if len(cmd.Patch) == 0 {
		return controlError("agency.config.error", "empty_patch", "agency control patch is empty", nil)
	}
	if _, ok := cmd.Patch["agency"]; !ok {
		return controlError("agency.config.error", "invalid_patch", "agency control patch must contain the agency section", nil)
	}
	confirmed := cmd.ConfirmAuthority && strings.TrimSpace(cmd.ConfirmationText) == authorityConfirmation
	var store core.DBExecer
	if deps.Store != nil {
		store = deps.Store
	}
	path, err := core.ApplyConfigPatchAtPathWithOptions(ctx, store, effectiveWSConfigPath(deps), cmd.Patch, core.ConfigPatchOptions{
		ConfirmUnsafe:          cmd.ConfirmUnsafe,
		AllowAuthorityMutation: confirmed,
	})
	if err != nil {
		if authorityErr, ok := core.IsAuthorityConfigChangeError(err); ok {
			return controlError("agency.config.confirmation_required", "authority_confirmation_required", "authority-bearing agency/autonomy change requires explicit confirmation", authorityErr.Warnings)
		}
		if unsafeErr, ok := core.IsUnsafeConfigChangeError(err); ok {
			return controlError("agency.config.confirmation_required", "unsafe_confirmation_required", "unsafe configuration change requires explicit confirmation", unsafeErr.Warnings)
		}
		var validationErr *core.ConfigValidationError
		if errors.As(err, &validationErr) {
			return controlError("agency.config.error", "validation_failed", validationErr.Error(), nil)
		}
		return controlError("agency.config.error", "apply_failed", err.Error(), nil)
	}
	runtimeStatus := map[string]any{
		"status":           "not_applied",
		"restart_required": true,
	}
	if deps.Config != nil {
		if loaded, loadErr := core.LoadConfigFromFile(path); loadErr == nil {
			*deps.Config = loaded
			if deps.ApplyAgencyRuntimeConfig != nil {
				runtimeStatus, err = deps.ApplyAgencyRuntimeConfig(ctx, loaded.Agency)
				if err != nil {
					return controlError("agency.config.error", "runtime_apply_failed", err.Error(), nil)
				}
			}
		}
	}
	if deps.Bus != nil {
		deps.Bus.NotifyTopicChanged(TopicConfig)
		deps.Bus.NotifyTopicChanged(TopicAgency)
	}
	return ServerMessage{
		Type: "agency.config.updated",
		Data: map[string]any{
			"status":  "patched",
			"path":    path,
			"runtime": runtimeStatus,
		},
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

func handleConfigPatchControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID, _ := cmd.Patch["request_id"].(string)
	var store core.DBExecer
	if deps.Store != nil {
		store = deps.Store
	}
	path, err := core.ApplyConfigPatchAtPathWithOptions(ctx, store, effectiveWSConfigPath(deps), cmd.Patch, core.ConfigPatchOptions{
		ConfirmUnsafe:          cmd.ConfirmUnsafe,
		AllowAuthorityMutation: false,
	})
	if err != nil {
		if unsafeErr, ok := core.IsUnsafeConfigChangeError(err); ok {
			return controlErrorWithRequest("config.patch.confirmation_required", "unsafe_confirmation_required", "unsafe configuration change requires explicit confirmation", unsafeErr.Warnings, requestID)
		}
		if authorityErr, ok := core.IsAuthorityConfigChangeError(err); ok {
			return controlErrorWithRequest("config.patch.error", "authority_surface_required", authorityErr.Error(), authorityErr.Warnings, requestID)
		}
		var validationErr *core.ConfigValidationError
		if errors.As(err, &validationErr) {
			return controlErrorWithRequest("config.patch.error", "validation_failed", validationErr.Error(), nil, requestID)
		}
		return controlErrorWithRequest("config.patch.error", "apply_failed", err.Error(), nil, requestID)
	}
	if deps.Config != nil {
		if loaded, loadErr := core.LoadConfigFromFile(path); loadErr == nil {
			*deps.Config = loaded
		}
	}
	if deps.Bus != nil {
		deps.Bus.NotifyTopicChanged(TopicConfig)
		deps.Bus.NotifyTopicChanged(TopicRouting)
		deps.Bus.NotifyTopicChanged(TopicMCP)
		deps.Bus.NotifyTopicChanged(TopicChannels)
	}
	return ServerMessage{
		Type:      "config.patch.updated",
		Data:      map[string]any{"request_id": requestID, "status": "patched", "path": path, "restart_required": true},
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

func handleConfigRawUpdateControl(deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID, _ := cmd.Patch["request_id"].(string)
	raw, _ := cmd.Patch["raw"].(string)
	path, err := core.WriteConfigRawToPathWithOptions(effectiveWSConfigPath(deps), []byte(raw), core.ConfigPatchOptions{
		ConfirmUnsafe:          cmd.ConfirmUnsafe,
		AllowAuthorityMutation: false,
	})
	if err != nil {
		if unsafeErr, ok := core.IsUnsafeConfigChangeError(err); ok {
			return controlErrorWithRequest("config.raw.confirmation_required", "unsafe_confirmation_required", "unsafe configuration change requires explicit confirmation", unsafeErr.Warnings, requestID)
		}
		if authorityErr, ok := core.IsAuthorityConfigChangeError(err); ok {
			return controlErrorWithRequest("config.raw.error", "authority_surface_required", authorityErr.Error(), authorityErr.Warnings, requestID)
		}
		return controlErrorWithRequest("config.raw.error", "apply_failed", err.Error(), nil, requestID)
	}
	if deps.Config != nil {
		if loaded, loadErr := core.LoadConfigFromFile(path); loadErr == nil {
			*deps.Config = loaded
		}
	}
	if deps.Bus != nil {
		deps.Bus.NotifyTopicChanged(TopicConfig)
	}
	return ServerMessage{
		Type:      "config.raw.updated",
		Data:      map[string]any{"request_id": requestID, "status": "patched", "path": path, "restart_required": true},
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

func handleKeystoreUnlockControl(cmd ControlCommand) ServerMessage {
	requestID, _ := cmd.Patch["request_id"].(string)
	return ServerMessage{
		Type:      "keystore.unlock.response",
		Data:      map[string]any{"request_id": requestID, "unlocked": true, "action": "already_unlocked"},
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

func handleProviderKeySetControl(deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID, _ := cmd.Patch["request_id"].(string)
	provider := stringFromPatch(cmd.Patch, "provider")
	key := strings.TrimSpace(stringFromPatch(cmd.Patch, "key"))
	if deps.Keystore == nil {
		return controlErrorWithRequest("provider.key.error", "keystore_unavailable", "keystore not initialized", nil, requestID)
	}
	if strings.TrimSpace(provider) == "" || key == "" {
		return controlErrorWithRequest("provider.key.error", "invalid_request", "provider and key are required", nil, requestID)
	}
	secretName := core.CanonicalProviderKeystoreName(provider)
	if err := deps.Keystore.Set(secretName, key); err != nil {
		return controlErrorWithRequest("provider.key.error", "save_failed", err.Error(), nil, requestID)
	}
	if err := deps.Keystore.Save(); err != nil {
		return controlErrorWithRequest("provider.key.error", "persist_failed", err.Error(), nil, requestID)
	}
	if deps.Bus != nil {
		deps.Bus.NotifyTopicChanged(TopicConfig)
		deps.Bus.NotifyTopicChanged(TopicChannels)
	}
	return ServerMessage{
		Type:      "provider.key.updated",
		Data:      map[string]any{"request_id": requestID, "status": "saved", "provider": provider, "key_ref": secretName},
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

func handleProviderKeyDeleteControl(deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID, _ := cmd.Patch["request_id"].(string)
	provider := stringFromPatch(cmd.Patch, "provider")
	if deps.Keystore == nil {
		return controlErrorWithRequest("provider.key.error", "keystore_unavailable", "keystore not initialized", nil, requestID)
	}
	removed := false
	for _, name := range core.ProviderKeystoreNames(provider) {
		if err := deps.Keystore.Delete(name); err == nil {
			removed = true
		}
	}
	if !removed {
		return controlErrorWithRequest("provider.key.error", "not_found", "provider key not found", nil, requestID)
	}
	if err := deps.Keystore.Save(); err != nil {
		return controlErrorWithRequest("provider.key.error", "persist_failed", err.Error(), nil, requestID)
	}
	if deps.Bus != nil {
		deps.Bus.NotifyTopicChanged(TopicConfig)
		deps.Bus.NotifyTopicChanged(TopicChannels)
	}
	return ServerMessage{
		Type:      "provider.key.updated",
		Data:      map[string]any{"request_id": requestID, "status": "removed", "provider": provider},
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

func handleBreakerResetControl(deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID, _ := cmd.Patch["request_id"].(string)
	provider := strings.TrimSpace(stringFromPatch(cmd.Patch, "provider"))
	if deps.LLM == nil || deps.LLM.Breakers() == nil {
		return controlErrorWithRequest("routing.breaker.error", "llm_unavailable", "LLM breaker registry is unavailable", nil, requestID)
	}
	if provider == "" {
		count := deps.LLM.Breakers().ResetAll()
		if deps.Bus != nil {
			deps.Bus.NotifyTopicChanged(TopicRouting)
			deps.Bus.NotifyTopicChanged(TopicBreakers)
		}
		return ServerMessage{
			Type:      "routing.breaker.updated",
			Data:      map[string]any{"request_id": requestID, "status": "reset", "count": count},
			Timestamp: time.Now().UTC().Format(time.RFC3339),
		}
	}
	if !deps.LLM.Breakers().ResetProvider(provider) {
		return controlErrorWithRequest("routing.breaker.error", "not_found", "provider breaker not found: "+provider, nil, requestID)
	}
	if deps.Bus != nil {
		deps.Bus.NotifyTopicChanged(TopicRouting)
		deps.Bus.NotifyTopicChanged(TopicBreakers)
	}
	return ServerMessage{
		Type:      "routing.breaker.updated",
		Data:      map[string]any{"request_id": requestID, "status": "reset", "provider": provider},
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

func controlError(messageType, code, detail string, warnings []string) ServerMessage {
	return controlErrorWithRequest(messageType, code, detail, warnings, "")
}

func controlErrorWithRequest(messageType, code, detail string, warnings []string, requestID string) ServerMessage {
	data := map[string]any{
		"status":   "error",
		"code":     code,
		"detail":   detail,
		"warnings": warnings,
	}
	if strings.TrimSpace(requestID) != "" {
		data["request_id"] = requestID
	}
	return ServerMessage{
		Type:      messageType,
		Data:      data,
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

func stringSliceFromAny(value any) []string {
	switch typed := value.(type) {
	case []string:
		return typed
	case []any:
		out := make([]string, 0, len(typed))
		for _, item := range typed {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
		return out
	default:
		return nil
	}
}

func stringFromPatch(patch map[string]any, key string) string {
	value, _ := patch[key].(string)
	return value
}

func intFromPatch(patch map[string]any, key string) (int, bool) {
	switch value := patch[key].(type) {
	case int:
		return value, true
	case float64:
		return int(value), true
	case json.Number:
		n, err := value.Int64()
		return int(n), err == nil
	default:
		return 0, false
	}
}

func optionalStringFromPatch(patch map[string]any, key string) *string {
	value, ok := patch[key]
	if !ok || value == nil {
		return nil
	}
	if str, ok := value.(string); ok {
		return &str
	}
	return nil
}

func optionalBoolFromPatch(patch map[string]any, key string) *bool {
	value, ok := patch[key]
	if !ok || value == nil {
		return nil
	}
	if b, ok := value.(bool); ok {
		return &b
	}
	return nil
}

func int64FromPatch(patch map[string]any, key string) (int64, bool) {
	value, ok := patch[key]
	if !ok || value == nil {
		return 0, false
	}
	switch typed := value.(type) {
	case int64:
		return typed, true
	case int:
		return int64(typed), true
	case float64:
		return int64(typed), true
	default:
		return 0, false
	}
}

// PublishEvent is a convenience to publish a typed event.
func (eb *EventBus) PublishEvent(eventType string, data any) {
	payload, err := json.Marshal(map[string]any{
		"type":      eventType,
		"data":      data,
		"timestamp": time.Now().UTC().Format(time.RFC3339),
	})
	if err != nil {
		return
	}
	eb.Publish(string(payload))
}

// PublishF publishes a formatted string event.
func (eb *EventBus) PublishF(eventType, format string, args ...any) {
	eb.PublishEvent(eventType, fmt.Sprintf(format, args...))
}

// NotifyTopicChanged publishes a lightweight change notification for a topic.
// Dashboard clients subscribed to this topic will receive a "<topic>.changed"
// event and can request a fresh snapshot.
func (eb *EventBus) NotifyTopicChanged(topic string) {
	eb.PublishEvent(topic+".changed", nil)
}
