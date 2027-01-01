package api

import (
	"context"
	"net/http"
	"sync/atomic"

	"roboticus/internal/agent/tools"
	"roboticus/internal/api/routes"
	"roboticus/internal/browser"
	"roboticus/internal/channel"
	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/keystore"
	"roboticus/internal/llm"
	"roboticus/internal/localruntimeview"
	"roboticus/internal/mcp"
	"roboticus/internal/pipeline"
	"roboticus/internal/plugin"
	"roboticus/internal/workspacestate"
)

// AppState holds all shared state for the API server.
type AppState struct {
	Store                    *db.Store
	Pipeline                 pipeline.Runner          // connectors must depend on the interface, not *pipeline.Pipeline
	StreamFinalizer          pipeline.StreamFinalizer // post-stream work (Rule 7.2 parity)
	LLM                      *llm.Service
	Embeddings               *llm.EmbeddingClient
	embeddingTier            atomic.Pointer[llm.EmbeddingTier] // honest post-probe tier; hot-swapped on reprovision
	ReprovisionEmbedder      func(context.Context) (llm.EmbeddingTier, error)
	RestartChatSidecar       func(context.Context) error
	QuiesceRuntimeForUpgrade func(context.Context) []string
	ResumeRuntimeForUpgrade  func()
	LaunchEyesWindow         func() error
	LatestCameraFrame        func() ([]byte, bool)
	RememberFace             func(context.Context, string, *[4]float64) (string, error)
	ListFaces                func() []KnownFaceSummary
	ForgetFace               func(string) (bool, error)
	Config                   *core.Config
	ConfigHolder             *core.ConfigHolder
	ConfigPath               string
	Keystore                 *keystore.Keystore
	EventBus                 *EventBus
	Approvals                routes.ApprovalService
	Tools                    *tools.Registry
	MCP                      *mcp.ConnectionManager
	Plugins                  *plugin.Registry
	Browser                  *browser.Browser
	TelegramWebhook          routesTelegramWebhook
	WhatsAppWebhook          routesWhatsAppWebhook
	InboundMessages          routesInboundMessageClaimer
	// ClaimFacts answers the authority facts (allowlist membership, trusted/operator ids, RBAC
	// principal) for an inbound sender. Only the daemon can: it holds the config and the store.
	//
	// It exists because the webhook routes used to hardcode `SenderInAllowlist: true` -- granting
	// allowlist authority with no allowlist check -- and never set PreResolvedPrincipal, leaving the
	// per-role tool policy inert on that path. A nil ClaimFacts fails CLOSED (anonymous/External).
	ClaimFacts               routes.ClaimFactsFor
	ReloadSkills             func(context.Context) error
	InFlightTurns            func() []map[string]any
	ApplyAgencyRuntimeConfig func(context.Context, core.AgencyConfig) (map[string]any, error)
	// AnswerAgencyDecision records the principal's confirm or decline on a decision that asked
	// for confirmation; a confirmed one runs after a re-check. nil = the control says so.
	AnswerAgencyDecision func(ctx context.Context, id string, confirm bool, reason string) (string, error)
	ChannelTester        workspacestate.ChannelTestSender       // live channel "Test" round-trip sender; nil outside the daemon
	LocalRuntimeStatus   func() *localruntimeview.SidecarStatus // live bundled-sidecar supervisor state; nil outside the daemon
	LogBuf               *LogRingBuffer                         // in-process structured-log ring buffer for the Observability log tail; nil outside the daemon
}

// SetEmbeddingTier stores the post-probe embedding tier for the status surfaces.
// Safe to call at runtime (e.g. after reprovisioning) concurrently with reads.
func (s *AppState) SetEmbeddingTier(t llm.EmbeddingTier) { s.embeddingTier.Store(&t) }

// CurrentConfig returns the latest published *core.Config snapshot, falling back to
// the boot-time Config pointer when no ConfigHolder is attached (for example in unit tests).
func (s *AppState) CurrentConfig() *core.Config {
	if s == nil {
		return nil
	}
	if s.ConfigHolder != nil {
		return s.ConfigHolder.Current()
	}
	return s.Config
}

func withCurrentConfig(state *AppState, build func(*core.Config) http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		build(state.CurrentConfig())(w, r)
	}
}

// CurrentEmbeddingTier returns the live embedding tier, or a zero (fallback)
// value before one has been set. Callers must read it per-request, not capture
// it at route registration, so a reprovision is reflected immediately.
//
// The stored tier is the honest POST-PROBE tier captured at boot/reprovision; it
// cannot see a provider that goes down AFTER the probe. When the shared embedding
// client reports that it is actually serving the n-gram floor at runtime, the
// reported tier is downgraded to fallback so /api/agent/status reflects the tier
// being SERVED, not merely the one that probed healthy — the field-confirmed
// status=semantic-while-recall-on-ngram bug. The degradation is surfaced in
// Detail (no-silent-failure), not flipped silently.
func (s *AppState) CurrentEmbeddingTier() llm.EmbeddingTier {
	tier := llm.EmbeddingTier{}
	if p := s.embeddingTier.Load(); p != nil {
		tier = *p
	}
	if tier.Mode == llm.EmbedModeProvider && s.Embeddings.RuntimeFallbackActive() {
		tier.Mode = llm.EmbedModeFallback
		tier.Detail = "configured provider degraded to n-gram fallback at runtime"
	}
	return tier
}

type routesWebhookBatchParser interface {
	ProcessWebhookBatch(data []byte) ([]channel.InboundMessage, error)
}

type routesTelegramWebhook interface {
	routesWebhookBatchParser
	ValidateWebhookSecret(secret string) bool
}

type routesInboundMessageClaimer interface {
	ClaimInboundMessage(ctx context.Context, platform, chatID, messageID string) (bool, error)
}

type routesWhatsAppWebhook interface {
	routesWebhookBatchParser
	VerifyWebhook(mode, token, challenge string) (string, bool)
	ValidateWebhookSignature(body []byte, signature string) bool
}

// configuredAgentID returns the agent id the instance is configured as, used to
// normalize cron-job agent_id at creation time. Empty when config is absent
// (the normalization then leaves the supplied agent_id untouched).
func configuredAgentID(state *AppState) string {
	cfg := state.CurrentConfig()
	if cfg == nil {
		return ""
	}
	return cfg.Agent.ID
}

// apiAuthority is the authority an HTTP API turn resolves to (security.api_authority). REST
// writers that persist work for later, such as cron jobs, record it so a job written over the
// API runs with no more authority than an API turn has. Without config it uses the shipped
// default (Peer), not core.DefaultClaimSecurityConfig's Operator, so missing config cannot raise it.
func apiAuthority(state *AppState) core.AuthorityLevel {
	cfg := state.CurrentConfig()
	if cfg == nil {
		defaults := core.DefaultConfig()
		cfg = &defaults
	}
	return pipeline.SurfaceAuthority(pipeline.AuthorityAPIKey, core.ClaimSecurityConfigFromConfig(cfg))
}
