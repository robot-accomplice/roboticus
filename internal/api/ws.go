package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/rs/zerolog/log"

	"roboticus/internal/agent/tools"
	"roboticus/internal/api/routes"
	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/keystore"
	"roboticus/internal/llm"
	"roboticus/internal/mcp"
	"roboticus/internal/mcpstate"
	"roboticus/internal/pipeline"
	"roboticus/internal/plugin"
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
	// BackgroundCtx is the server-lifecycle context. Handlers that spawn work which
	// must OUTLIVE the WS request but not the daemon (e.g. the dashboard OAuth flow,
	// a browser round-trip) bind that goroutine to this ctx so daemon shutdown cancels
	// it instead of it leaking. Nil outside the daemon (tests) → callers fall back to
	// context.Background().
	BackgroundCtx       context.Context
	Bus                 *EventBus
	APIKey              string
	Tickets             *TicketStore
	Store               *db.Store
	Config              *core.Config
	ConfigHolder        *core.ConfigHolder
	ConfigPath          string
	Keystore            *keystore.Keystore
	LLM                 *llm.Service
	Pipeline            pipeline.Runner
	AgentName           string
	Plugins             *plugin.Registry
	Tools               *tools.Registry
	Approvals           routes.ApprovalService
	Embeddings          *llm.EmbeddingClient
	ReprovisionEmbedder func(context.Context) (llm.EmbeddingTier, error)
	RestartChatSidecar  func(context.Context) error
	// QuiesceRuntimeForUpgrade stops the bundled llama-server sidecars and returns
	// which it stopped; ResumeRuntimeForUpgrade relaunches them. `upgrade all` calls
	// these over the control channel to free embedder/bin (the locked DLL on
	// Windows) around an in-place runtime extract, with no manual daemon stop.
	QuiesceRuntimeForUpgrade func(context.Context) []string
	ResumeRuntimeForUpgrade  func()
	LaunchEyesWindow         func() error
	RememberFace             func(context.Context, string, *[4]float64) (string, error)
	ListFaces                func() []KnownFaceSummary
	ForgetFace               func(string) (bool, error)
	MCP                      *mcp.ConnectionManager
	MCPSurface               mcpstate.ToolSurface
	ReloadSkills             func(context.Context) error
	ApplyAgencyRuntimeConfig func(context.Context, core.AgencyConfig) (map[string]any, error)
	// AnswerAgencyDecision records the principal's confirm or decline on a decision that asked
	// for confirmation; a confirmed one runs after a re-check. nil = the control says so.
	AnswerAgencyDecision func(ctx context.Context, id string, confirm bool, reason string) (string, error)
	ChannelTester        workspacestate.ChannelTestSender // live channel "Test" round-trip sender; nil outside the daemon
	Snapshots            map[string]TopicSnapshotFunc     // topic → snapshot generator
}

func (d WSHandlerDeps) CurrentConfig() *core.Config {
	if d.ConfigHolder != nil {
		return d.ConfigHolder.Current()
	}
	return d.Config
}

func (d WSHandlerDeps) StoreConfig(cfg *core.Config) {
	if d.ConfigHolder != nil {
		d.ConfigHolder.Store(cfg)
	}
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

func websocketOriginPatterns() []string {
	return []string{"localhost:*", "127.0.0.1:*", "[::1]:*"}
}

// HandleWebSocket upgrades an HTTP connection to a WebSocket and streams events.
// Supports topic-based subscriptions: clients send {"type":"subscribe","topics":["workspace","stats"]}
// and only receive events matching their subscribed topics. Unfiltered events (like pipeline
// lifecycle events) are always delivered.
func HandleWebSocket(deps WSHandlerDeps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		d := DecideAccess(AccessRequest{
			Surface:       AccessSurfaceWebSocket,
			ConfiguredKey: deps.APIKey,
			RemoteAddr:    r.RemoteAddr,
			PresentedKey:  presentedAPIKey(r),
			Ticket:        r.URL.Query().Get(wsTicketQueryParam),
			Tickets:       deps.Tickets,
		})
		if !d.Allowed {
			writeAccessDenied(w, r, AccessSurfaceWebSocket, d)
			return
		}

		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
			OriginPatterns: websocketOriginPatterns(),
		})
		if err != nil {
			log.Warn().Err(err).Msg("websocket upgrade failed")
			return
		}
		conn.SetReadLimit(websocketReadLimitBytes(deps.CurrentConfig()))
		defer func() { _ = conn.CloseNow() }()

		ctx := r.Context()
		c := &wsConn{
			conn:   conn,
			ctx:    ctx,
			deps:   deps,
			topics: NewTopicRegistry(),
		}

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

		// Read pump — parses client messages and routes them.
		clientDone := make(chan struct{})
		go c.runReadPump(idleTimeout, idleTimer, clientDone)

		// Write pump — forwards EventBus events to the client.
		c.runWritePump(sub, pingTicker, jsonPingTicker, idleTimeout, idleTimer, clientDone)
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
		if i := strings.Index(envelope.Type, sep); i >= 0 && topics.Has(envelope.Type[:i]) {
			return true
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
	controlAgencyConfigPatch     = "agency.config.patch"
	controlConfigPatch           = "config.patch"
	controlConfigRawUpdate       = "config.raw.update"
	controlKeystoreUnlock        = "keystore.unlock"
	controlProviderKeySet        = "provider.key.set"
	controlProviderKeyDelete     = "provider.key.delete"
	controlWalletKeyImport       = "wallet.key.import"
	controlChannelTest           = "channel.test"
	controlChannelTestCancel     = "channel.test.cancel"
	controlDeadLetterReplay      = "dead_letter.replay"
	controlMCPCatalogList        = "mcp.catalog.list"
	controlMCPServerTest         = "mcp.server.test"
	controlMCPToolsRefresh       = "mcp.tools.refresh"
	controlBreakerReset          = "routing.breaker.reset"
	controlBreakerOpen           = "routing.breaker.open"
	controlRoutingProfileSet     = "routing.profile.set"
	controlRosterModelPatch      = "roster.model.patch"
	controlProvisionEmbedder     = "models.provision-embedder"
	controlRuntimeQuiesce        = "runtime.sidecars.quiesce"
	controlRuntimeResume         = "runtime.sidecars.resume"
	controlEyesOpen              = "eyes.open"
	controlVisionFaceRemember    = "vision.face.remember"
	controlVisionFaceList        = "vision.face.list"
	controlVisionFaceForget      = "vision.face.forget"
	controlLocalChatHostSet      = "local_runtime.set_model"
	controlLocalChatHostDisable  = "local_runtime.disable_model"
	controlModelSetOrder         = "models.routing.set_order"
	controlComparisonRunExercise = "models.comparison.run_exercise"
	controlCatalogSearch         = "models.catalog.search"
	controlCatalogFiles          = "models.catalog.files"
	controlCatalogInstall        = "models.catalog.install"
	controlCatalogInstallCancel  = "models.catalog.install.cancel"
	controlPluginInstall         = "plugin.catalog.install"
	controlAppInstall            = "app.catalog.install"
	controlSkillsReload          = "skills.reload"
	controlSkillInstall          = "skill.catalog.install"
	controlSkillActivate         = "skill.catalog.activate"
	controlSkillUpdate           = "skill.update"
	controlSkillSourceRead       = "skill.source.read"
	controlSkillSourceUpdate     = "skill.source.update"
	controlSkillToggle           = "skill.toggle"
	controlSkillDelete           = "skill.delete"
	controlThemeInstall          = "theme.catalog.install"
	controlThemeUninstall        = "theme.catalog.uninstall"
	controlSubagentCreate        = "subagent.create"
	controlSubagentUpdate        = "subagent.update"
	controlSubagentToggle        = "subagent.toggle"
	controlSubagentDelete        = "subagent.delete"
	controlAgentMessageSend      = "agent.message.send"
	controlSessionsCreate        = "sessions.create"
	controlSessionsDetail        = "sessions.detail"
	controlSessionsArchive       = "sessions.archive"
	controlSessionsDelete        = "sessions.delete"
	controlTurnDetail            = "turn.detail"
	controlTurnDiagnostics       = "turn.diagnostics"
	controlTurnFeedback          = "turn.feedback"
	controlTurnAnalyze           = "turn.analyze"
	controlRecommendations       = "recommendations.generate"
	controlServiceTask           = "service_task.transition"
	controlCronCreate            = "cron.create"
	controlCronUpdate            = "cron.update"
	controlCronDelete            = "cron.delete"
	controlCronRun               = "cron.run"
	controlDBMaintenance         = "db.maintenance.run"
	controlDBReset               = "db.reset.run"
	controlRBACSnapshot          = "rbac.access.snapshot"
	controlRBACGrant             = "rbac.grant"
	controlRBACRolePolicySet     = "rbac.role_policy.set"
	controlRBACUserRemove        = "rbac.user.remove"
	controlMemoryClustersList    = "memory.clusters.list"
	controlMemoryReviewList      = "memory.review.list"
	controlMemoryReviewApprove   = "memory.review.approve"
	controlMemoryReviewReject    = "memory.review.reject"
	controlAgencyBoundsSnapshot  = "agency.bounds.snapshot"
	controlAgencyBoundsSave      = "agency.bounds.save"
	controlAgencyIdeaDecide      = "agency.idea.decide"
	controlAgencyDecisionAnswer  = "agency.decision.answer"
	controlAgencyGrantAnswer     = "agency.grant.answer"
	controlAgencyRuleAnswer      = "agency.rule.answer"
	controlAgencyGrantRevoke     = "agency.grant.revoke"
	controlApprovalDecide        = "approvals.decide"
	controlMCPOAuthStart         = "mcp.oauth.start"
	authorityConfirmation        = "CONFIRM AGENCY AUTHORITY CHANGE"
)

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
