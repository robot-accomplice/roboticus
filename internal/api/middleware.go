package api

import (
	"crypto/subtle"
	"fmt"
	"kopos/internal/api/routes"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	chimw "github.com/go-chi/chi/v5/middleware"

	"kopos/internal/core"
)

// browserOriginLoopback reports whether an Origin header names one of the daemon's own loopback
// origins (any port), mirroring websocketOriginPatterns. A dashboard served by the daemon, or a local
// dev UI on another loopback port, matches; a page on a remote site never does.
func browserOriginLoopback(origin string) bool {
	u, err := url.Parse(strings.TrimSpace(origin))
	if err != nil || u.Host == "" {
		return false
	}
	switch u.Hostname() {
	case "localhost", "127.0.0.1", "::1":
		return true
	}
	return false
}

// SameOriginGuard REFUSES a cross-origin browser request before it reaches any route.
//
// This closes a drive-by RCE: APIKeyAuth authorizes any LOOPBACK RemoteAddr when no API key is set (the
// out-of-the-box state), and a fetch() from any website the operator has open originates from their
// browser, so it IS loopback and IS authorized. The WebSocket upgrade has always been origin-checked
// (websocketOriginPatterns); the REST surface was not, so a page on any site could POST
// plugin-install-from-url and then execute it.
//
// CORS cannot close this: on a disallowed origin CORSMiddleware still calls next (it only withholds the
// Access-Control headers), so the side effect fires and the browser merely cannot read the response.
// Only refusing the request works. A browser always sends Origin on a cross-origin fetch and cannot
// forge or omit it, so an unrecognized Origin is definitionally a remote page driving the daemon.
//
// Allowed through: requests with NO Origin (CLI, curl, MCP, not browsers); the daemon's own loopback
// origins (its dashboard, and a local dev UI on another loopback port); and any origin the operator
// EXPLICITLY allowlisted in cors.allowed_origins, including "*": an operator who opens it wide has
// made a deliberate choice, whereas the danger was that "*" used to be the silent DEFAULT.
func SameOriginGuard(allowedOrigins []string) func(http.Handler) http.Handler {
	allowed := make(map[string]bool, len(allowedOrigins))
	wildcard := false
	for _, o := range allowedOrigins {
		o = strings.TrimSpace(o)
		if o == "*" {
			wildcard = true
			continue
		}
		allowed[o] = true
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			origin := r.Header.Get("Origin")
			if origin == "" || wildcard || allowed[origin] || browserOriginLoopback(origin) {
				next.ServeHTTP(w, r)
				return
			}
			http.Error(w, `{"error":"cross-origin request refused"}`, http.StatusForbidden)
		})
	}
}

// CORSMiddleware handles cross-origin requests. If allowedOrigins is empty,
// the middleware permits same-origin requests only (no Access-Control headers).
func CORSMiddleware(allowedOrigins []string, maxAge int) func(http.Handler) http.Handler {
	allowed := make(map[string]bool, len(allowedOrigins))
	allowAll := false
	for _, o := range allowedOrigins {
		if o == "*" {
			allowAll = true
		}
		allowed[o] = true
	}
	if maxAge <= 0 {
		maxAge = 3600
	}
	maxAgeStr := fmt.Sprintf("%d", maxAge)

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			origin := r.Header.Get("Origin")
			if origin == "" {
				next.ServeHTTP(w, r)
				return
			}

			if !allowAll && !allowed[origin] {
				next.ServeHTTP(w, r)
				return
			}

			if allowAll {
				w.Header().Set("Access-Control-Allow-Origin", "*")
			} else {
				w.Header().Set("Access-Control-Allow-Origin", origin)
				w.Header().Set("Access-Control-Allow-Credentials", "true")
				w.Header().Set("Vary", "Origin")
			}

			if r.Method == http.MethodOptions {
				w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
				w.Header().Set("Access-Control-Allow-Headers", "Content-Type, x-api-key, Authorization")
				w.Header().Set("Access-Control-Max-Age", maxAgeStr)
				w.WriteHeader(http.StatusNoContent)
				return
			}

			next.ServeHTTP(w, r)
		})
	}
}

// RemoteAddrIsLoopback reports whether a request came from this host.
//
// It reads the RAW RemoteAddr, never a forwarded-for header, so a reverse proxy cannot be made to
// vouch for a remote caller. Every loopback decision in this package calls it, so there is one
// answer to "is this caller local" rather than one per gate.
func RemoteAddrIsLoopback(remoteAddr string) bool {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		host = remoteAddr
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// APIKeyAuth is middleware that validates the API key from x-api-key header
// or Authorization: Bearer token. Empty apiKey means loopback-only access.
func APIKeyAuth(apiKey string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// If no API key configured, allow loopback only.
			if apiKey == "" {
				if RemoteAddrIsLoopback(r.RemoteAddr) {
					r = r.WithContext(routes.WithUnauthenticatedLoopback(r.Context()))
					next.ServeHTTP(w, r)
					return
				}
				http.Error(w, `{"error":"no API key configured, loopback only"}`, http.StatusForbidden)
				return
			}

			key := presentedAPIKey(r)
			if key == "" {
				http.Error(w, `{"error":"missing API key"}`, http.StatusUnauthorized)
				return
			}

			// Constant-time comparison to prevent timing attacks.
			if subtle.ConstantTimeCompare([]byte(key), []byte(apiKey)) != 1 {
				http.Error(w, `{"error":"invalid API key"}`, http.StatusUnauthorized)
				return
			}

			next.ServeHTTP(w, r)
		})
	}
}

// presentedAPIKey returns the key a request presents in x-api-key or Authorization: Bearer.
// APIKeyAuth and the rate limiter share it, so both read the same credential the same way.
func presentedAPIKey(r *http.Request) string {
	if key := r.Header.Get("x-api-key"); key != "" {
		return key
	}
	if auth := r.Header.Get("Authorization"); strings.HasPrefix(auth, "Bearer ") {
		return strings.TrimPrefix(auth, "Bearer ")
	}
	return ""
}

// SecurityHeaders adds security headers to every response.
func SecurityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Security-Policy",
			"default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data: https://kopos.ai; connect-src 'self' ws: wss: https://kopos.ai; frame-ancestors 'none'")
		next.ServeHTTP(w, r)
	})
}

// BodyLimit restricts request body size.
func BodyLimit(maxBytes int64) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Body != nil {
				r.Body = http.MaxBytesReader(w, r.Body, maxBytes)
			}
			next.ServeHTTP(w, r)
		})
	}
}

// NewRequestLogger returns zerolog-based request logging middleware.
func NewRequestLogger() func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()

			// Bridge chi's per-request ID into the core context so the
			// request log line — and any downstream LogCtx call on this
			// request's context — carries request_id for end-to-end
			// forensics. chi's own ID lives under a private key, so this
			// is the one place it crosses into the core correlation seam.
			ctx := core.WithRequestID(r.Context(), chimw.GetReqID(r.Context()))
			r = r.WithContext(ctx)

			ww := &responseWriter{ResponseWriter: w, status: http.StatusOK}
			next.ServeHTTP(ww, r)
			duration := time.Since(start)

			ev := core.LogCtx(ctx).Debug()
			switch {
			case ww.status >= 500:
				ev = core.LogCtx(ctx).Warn()
			case ww.status >= 400:
				ev = core.LogCtx(ctx).Info()
			}
			ev.Str("method", r.Method).
				Str("path", r.URL.Path).
				Int("status", ww.status).
				Dur("duration", duration).
				Msg("request")
		})
	}
}

// responseWriter wraps http.ResponseWriter to capture the status code.
type responseWriter struct {
	http.ResponseWriter
	status int
}

func (rw *responseWriter) WriteHeader(code int) {
	rw.status = code
	rw.ResponseWriter.WriteHeader(code)
}

// Flush implements http.Flusher for SSE streaming support.
func (rw *responseWriter) Flush() {
	if f, ok := rw.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// Unwrap allows middleware to access the underlying ResponseWriter.
func (rw *responseWriter) Unwrap() http.ResponseWriter {
	return rw.ResponseWriter
}
