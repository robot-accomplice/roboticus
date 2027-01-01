package api

import (
	"context"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	chimw "github.com/go-chi/chi/v5/middleware"
	"github.com/rs/zerolog/log"

	"roboticus/internal/api/routes"
	"roboticus/internal/core"
	"roboticus/internal/teaming"
)

// wsTicketTTL bounds how long a /ws ticket stays valid after it is issued.
const wsTicketTTL = 60 * time.Second

// readHeaderTimeout bounds how long a client may take to send its request headers. It is the
// Slowloris guard (KOP-429). It stands apart from ReadTimeout, so a whole-request deadline set
// to 0 for long requests cannot also remove the header deadline.
const readHeaderTimeout = 10 * time.Second

// ServerConfig controls the HTTP server.
type ServerConfig struct {
	Port         int
	Bind         string
	ReadTimeout  time.Duration
	WriteTimeout time.Duration
	APIKey       string // empty = loopback-only
}

// Addr is the listen address. It is the one owner of the host:port form, so the listener and
// the boot banner print the same value, and an IPv6 bind such as "::" becomes "[::]:port".
func (c ServerConfig) Addr() string {
	return net.JoinHostPort(c.Bind, strconv.Itoa(c.Port))
}

// DefaultServerConfig returns sensible defaults.
func DefaultServerConfig() ServerConfig {
	return ServerConfig{
		Port:         core.DefaultServerPort,
		Bind:         core.DefaultServerBind,
		ReadTimeout:  30 * time.Second,
		WriteTimeout: 0, // No hard TCP deadline — chi middleware handles fast endpoint timeouts.
		// Long-running endpoints (inference, exercise) are exempt from chi timeout
		// and control their own deadline via client timeout + context cancellation.
	}
}

// installGlobalMiddleware wires the global middleware stack onto the router.
// The context controls the lifetime of background goroutines (rate limit
// cleanup).
func installGlobalMiddleware(ctx context.Context, r chi.Router, state *AppState, apiKey string) {
	r.Use(chimw.RequestID)
	// chimw.RealIP is deliberately NOT installed. It mutates r.RemoteAddr to a CLIENT-CONTROLLED
	// value - the leftmost X-Forwarded-For entry, or True-Client-IP / X-Real-IP - whether or not any
	// proxy actually set them, and chi deprecated it for that reason (GHSA-3fxj-6jh8-hvhx,
	// GHSA-rjr7-jggh-pgcp, GHSA-9g5q-2w5x-hmxf).
	//
	// It is NOT an authorization bypass here, and the reason is worth recording because it is luck
	// rather than design. APIKeyAuth authorizes an unauthenticated request when RemoteAddr is loopback
	// and no API key is set, which is the out-of-the-box state, and RealIP would hand it a spoofed
	// "127.0.0.1". But RealIP writes a BARE IP with no port, so net.SplitHostPort fails, the host is
	// empty, ParseIP returns nil, and the loopback test is false: the spoof fails CLOSED. Verified by
	// reinstating this middleware and watching the auth test stay green while the RemoteAddr test
	// went red.
	//
	// It is removed anyway, for two reasons that do not depend on that luck. APIKeyAuth's own comment
	// says it reads "the raw RemoteAddr (before X-Forwarded-For rewriting) to prevent header-spoofing
	// auth bypass" - true of the code and false of the request while this ran ahead of it, and a
	// security comment that describes a property the stack does not have is the defect that outlives
	// the accident protecting it. And behind a real reverse proxy that sets X-Forwarded-For, the
	// port-less rewrite breaks the loopback path for legitimate local callers.
	//
	// RemoteAddr must stay the transport's own peer address. Anything wanting a proxy-asserted client
	// IP asks for it explicitly and treats it as untrusted input, which is what the rate limiter's
	// extractIP already does; it must never silently replace the peer address authorization reads.
	r.Use(NewRequestLogger())
	r.Use(chimw.Recoverer)
	// Timeout middleware for non-streaming endpoints. WebSocket and SSE
	// connections are long-lived and must NOT be killed by this timeout.
	r.Use(func(next http.Handler) http.Handler {
		timeout := chimw.Timeout(60 * time.Second) // Fast endpoint deadline; long-running paths are exempt below.
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// Skip timeout for WebSocket upgrades, SSE streaming, and inference
			// endpoints — inference can legitimately take 30-120s with slow
			// models or cold-start local providers. The client controls its
			// own deadline via http.Client.Timeout.
			if isLongRunningInferencePath(r.URL.Path) {
				next.ServeHTTP(w, r)
				return
			}
			timeout(next).ServeHTTP(w, r)
		})
	})
	// Refuse cross-origin browser requests (drive-by RCE) before any route; honors the operator's
	// explicit cors.allowed_origins. Must precede CORS/auth.
	r.Use(SameOriginGuard(state.Config.CORS.AllowedOrigins))
	r.Use(SecurityHeaders)
	r.Use(CORSMiddleware(state.Config.CORS.AllowedOrigins, state.Config.CORS.MaxAgeSeconds))
	r.Use(BodyLimit(1 << 20)) // 1MB
	r.Use(RateLimitMiddleware(ctx,
		state.Config.RateLimit.Enabled,
		state.Config.RateLimit.RequestsPerWindow,
		state.Config.RateLimit.WindowSeconds,
		trustedProxies(state.Config.Server.TrustedProxyCIDRs),
		apiKey,
	))
}

// trustedProxies builds the rate limiter's trusted-proxy set. Config validation rejects a bad
// CIDR at load, so a failure here means validation was bypassed; the limiter then trusts no
// proxy (forwarding headers ignored), which fails closed.
func trustedProxies(cidrs []string) *TrustedProxyCIDRs {
	tp := NewTrustedProxyCIDRs()
	if err := tp.SetTrustedProxyCIDRs(cidrs); err != nil {
		log.Error().Err(err).Str("event", "trusted_proxy_cidrs_invalid").Msg("ignoring server.trusted_proxy_cidrs; forwarding headers will not be trusted")
		return NewTrustedProxyCIDRs()
	}
	return tp
}

// isLongRunningInferencePath reports whether a request path is a synchronous agent
// inference endpoint that must be EXEMPT from the 60s fast-endpoint timeout — inference
// can legitimately take 30-120s on a slow or cold-start local model, bounded instead by
// the model-call (300s) and loop budgets. The session message endpoint
// (POST /api/sessions/{id}/messages) was previously missing from this list, so every
// local turn that ran past 60s was killed with a 504 before it could finish (recorded
// state: local multi-inference tool turns 504 at exactly 60s despite the 300s call budget).
func isLongRunningInferencePath(path string) bool {
	return path == "/ws" ||
		strings.HasSuffix(path, "/stream") ||
		strings.HasSuffix(path, "/messages") || // POST /api/sessions/{id}/messages — the agent chat turn
		path == "/api/agent/message" ||
		path == "/api/models/exercise"
}

// newAnalysisLimiter returns a middleware that bounds concurrent heavy analysis
// routes via a fixed-capacity semaphore, rejecting over-capacity requests with
// 503 instead of queuing them.
func newAnalysisLimiter() func(http.Handler) http.Handler {
	analysisSem := make(chan struct{}, 3)
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			select {
			case analysisSem <- struct{}{}:
				defer func() { <-analysisSem }()
				next.ServeHTTP(w, r)
			default:
				http.Error(w, `{"error":"analysis capacity exceeded, try again later"}`, http.StatusServiceUnavailable)
			}
		})
	}
}

// NewServer creates the HTTP server with all routes and middleware.
// The context controls the lifetime of background goroutines (rate limit cleanup, ticket cleanup).
func NewServer(ctx context.Context, cfg ServerConfig, state *AppState) *http.Server {
	if state != nil && state.ConfigHolder == nil && state.Config != nil {
		state.ConfigHolder = core.NewConfigHolder(state.Config)
	}
	r := chi.NewRouter()
	mcpToolSurface := newMCPToolSurface(state.Tools, state.Embeddings)

	installGlobalMiddleware(ctx, r, state, cfg.APIKey)

	// Public routes (no auth).
	registerPublicRoutes(r, state)

	// Peer-authenticated A2A v1 teaming routes (multi-instance collaboration).
	registerA2ATeamingRoutes(r, state)

	// One ticket store: the dashboard mints, POST /api/ws-ticket issues, /ws consumes.
	wsTickets := NewTicketStore(ctx, wsTicketTTL)

	// Loopback-only dashboard, and /ws, which decides its own access (key or ticket).
	registerDashboardRoutes(r, cfg, state, wsTickets)
	registerWebSocketRoute(r, ctx, cfg, state, mcpToolSurface, wsTickets)

	// Concurrency semaphore for heavy analysis routes.
	analysisLimit := newAnalysisLimiter()

	// Authenticated routes.
	r.Group(func(r chi.Router) {
		r.Use(APIKeyAuth(cfg.APIKey))

		agentName := "Roboticus"
		if curCfg := state.CurrentConfig(); curCfg != nil && curCfg.Agent.Name != "" {
			agentName = curCfg.Agent.Name
		}

		registerAgentSessionTurnRoutes(r, state, agentName, analysisLimit)
		registerMemoryRoutes(r, state)
		registerRoutingRoutes(r, state)
		registerCronRoutes(r, state, agentName)
		registerSkillPluginRoutes(r, state)
		registerStatsModelRoutes(r, state, agentName, analysisLimit)
		registerChannelConfigRoutes(r, state)
		registerWalletServiceRoutes(r, state)
		registerRuntimeRoutes(r, state, mcpToolSurface)
		registerTracesThemesRoutes(r, state)
		registerMCPBrowserRoutes(r, state, mcpToolSurface)
		registerAgentAdminRoutes(r, state)
		registerInterviewApprovalRoutes(r, state)
		r.Post("/api/ws-ticket", routes.IssueWSTicket(wsTickets))
	})

	return &http.Server{
		Addr:              cfg.Addr(),
		Handler:           r,
		ReadHeaderTimeout: readHeaderTimeout,
		ReadTimeout:       cfg.ReadTimeout,
		WriteTimeout:      cfg.WriteTimeout,
	}
}

func registerA2ATeamingRoutes(r chi.Router, state *AppState) {
	ttl := time.Hour
	if cur := state.CurrentConfig(); cur != nil && cur.A2A.SessionTimeoutSeconds > 0 {
		ttl = time.Duration(cur.A2A.SessionTimeoutSeconds) * time.Second
	}
	deps := routes.A2ATeamingDeps{
		Store:    state.Store,
		Pipeline: state.Pipeline,
		LLM:      state.LLM,
		Config:   state.CurrentConfig,
		Jobs:     teaming.NewJobManager(ttl),
		EmitA2A: func(peerHandle, capability, outcome string) {
			if state != nil && state.EventBus != nil {
				state.EventBus.PublishEvent("a2a_interaction", map[string]string{
					"peer":       peerHandle,
					"capability": capability,
					"outcome":    outcome,
				})
			}
		},
	}
	r.Route("/api/a2a/v1", func(r chi.Router) {
		r.Use(routes.A2APeerAuth(deps))
		r.Get("/status", routes.A2APeerStatus(deps))
		r.Post("/delegate", routes.A2APeerDelegate(deps))
		r.Get("/delegate/{id}", routes.A2APeerDelegateStatus(deps))
		r.Post("/memory/query", routes.A2APeerMemoryQuery(deps))
		r.Post("/memory/share", routes.A2APeerMemoryShare(deps))
		r.Post("/artifacts", routes.A2APeerArtifactTransfer(deps))
	})
}
