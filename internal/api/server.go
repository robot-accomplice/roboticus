package api

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	chimw "github.com/go-chi/chi/v5/middleware"

	"roboticus/internal/core"
)

// ServerConfig controls the HTTP server.
type ServerConfig struct {
	Port         int
	Bind         string
	ReadTimeout  time.Duration
	WriteTimeout time.Duration
	APIKey       string // empty = loopback-only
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
func installGlobalMiddleware(ctx context.Context, r chi.Router, state *AppState) {
	r.Use(chimw.RequestID)
	r.Use(chimw.RealIP)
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
	))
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
	r := chi.NewRouter()
	mcpToolSurface := newMCPToolSurface(state.Tools, state.Embeddings)

	installGlobalMiddleware(ctx, r, state)

	// Public routes (no auth).
	registerPublicRoutes(r, state)

	// Concurrency semaphore for heavy analysis routes.
	analysisLimit := newAnalysisLimiter()

	// Authenticated routes.
	r.Group(func(r chi.Router) {
		r.Use(APIKeyAuth(cfg.APIKey))

		agentName := "Roboticus"
		if state.Config != nil && state.Config.Agent.Name != "" {
			agentName = state.Config.Agent.Name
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
		registerWebSocketRoutes(r, ctx, cfg, state, mcpToolSurface)
	})

	return &http.Server{
		Addr:         fmt.Sprintf("%s:%d", cfg.Bind, cfg.Port),
		Handler:      r,
		ReadTimeout:  cfg.ReadTimeout,
		WriteTimeout: cfg.WriteTimeout,
	}
}
