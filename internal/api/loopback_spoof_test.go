package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
	"roboticus/internal/core"
)

// A remote caller must not be able to claim loopback with a header.
//
// This currently passes for a reason that is luck, not design, and saying so is the point of the
// comment. APIKeyAuth authorizes an unauthenticated request when RemoteAddr is loopback and no API key
// is set - the out-of-the-box state. chi's RealIP middleware, installed globally ahead of it until this
// change, would rewrite RemoteAddr from a spoofed X-Forwarded-For. But RealIP writes a BARE IP with no
// port, so net.SplitHostPort fails, the host is empty, ParseIP returns nil, and the loopback test is
// false: the spoof fails CLOSED.
//
// Proven, not assumed: reinstating RealIP leaves THIS test green while
// TestGlobalMiddleware_DoesNotRewriteRemoteAddrFromHeaders goes red. So this test does not by itself
// establish that the peer address is trustworthy - it would pass either way - and the RemoteAddr test
// is the load-bearing one. It is kept because it pins the OUTCOME an operator depends on, and because
// a future change that makes the rewrite port-preserving would turn the accident into a real bypass
// and fail here.
func TestAPIKeyAuth_RemoteCallerCannotSpoofLoopback(t *testing.T) {
	spoofHeaders := map[string]string{
		"X-Forwarded-For": "127.0.0.1",
		"True-Client-IP":  "127.0.0.1",
		"X-Real-IP":       "127.0.0.1",
		// A proxy chain whose leftmost entry is loopback: RealIP took the leftmost value.
		"X-Forwarded-For-chain": "127.0.0.1, 203.0.113.9",
	}
	for name, value := range spoofHeaders {
		header := name
		if header == "X-Forwarded-For-chain" {
			header = "X-Forwarded-For"
		}

		reached := false
		// apiKey == "" is the out-of-the-box state: loopback is authorized without a key.
		handler := installGlobalMiddlewareForTest(APIKeyAuth("")(http.HandlerFunc(
			func(w http.ResponseWriter, r *http.Request) {
				reached = true
				w.WriteHeader(http.StatusOK)
			})))

		req := httptest.NewRequest(http.MethodGet, "/api/anything", nil)
		req.RemoteAddr = "203.0.113.7:54321" // a genuinely remote peer
		req.Header.Set(header, value)

		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		if reached {
			t.Errorf("%s: a remote caller reached the handler by claiming loopback in a header; "+
				"unauthenticated loopback authorization must depend on the transport peer, not on client input", name)
		}
		if rec.Code != http.StatusForbidden {
			t.Errorf("%s: status = %d, want %d", name, rec.Code, http.StatusForbidden)
		}
	}
}

// The other direction, so the fix cannot be "refuse everything": a genuine loopback peer must still be
// authorized without a key, because that is the documented local-operator path the CLI and dashboard
// rely on.
func TestAPIKeyAuth_GenuineLoopbackStillAuthorized(t *testing.T) {
	reached := false
	handler := installGlobalMiddlewareForTest(APIKeyAuth("")(http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			reached = true
			w.WriteHeader(http.StatusOK)
		})))

	req := httptest.NewRequest(http.MethodGet, "/api/anything", nil)
	req.RemoteAddr = "127.0.0.1:54321"
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if !reached {
		t.Fatalf("a genuine loopback caller was refused (status %d); the local operator path must keep working", rec.Code)
	}
}

// A spoof header must not even reach the auth decision as a rewritten RemoteAddr. Asserting the
// address itself, rather than only the outcome, pins the ROOT cause: if a future change reinstates a
// RemoteAddr-rewriting middleware, this fails immediately instead of waiting for someone to notice
// that an authorization check silently started trusting client input again.
func TestGlobalMiddleware_DoesNotRewriteRemoteAddrFromHeaders(t *testing.T) {
	var seen string
	handler := installGlobalMiddlewareForTest(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = r.RemoteAddr
	}))

	req := httptest.NewRequest(http.MethodGet, "/api/anything", nil)
	req.RemoteAddr = "203.0.113.7:54321"
	req.Header.Set("X-Forwarded-For", "127.0.0.1")
	req.Header.Set("True-Client-IP", "127.0.0.1")
	req.Header.Set("X-Real-IP", "127.0.0.1")

	handler.ServeHTTP(httptest.NewRecorder(), req)

	if seen != "203.0.113.7:54321" {
		t.Errorf("RemoteAddr = %q, want the transport peer 203.0.113.7:54321; a middleware is rewriting it from client headers", seen)
	}
}

// installGlobalMiddlewareForTest builds the REAL global stack around a handler.
//
// It calls installGlobalMiddleware rather than re-listing the middleware, so the test exercises the
// production ordering. Duplicating the list would let the two drift, and ordering is precisely what
// caused this defect: the offending middleware ran before the authorization check that trusted its
// output.
func installGlobalMiddlewareForTest(next http.Handler) http.Handler {
	cfg := core.DefaultConfig()
	// A permissive origin policy so SameOriginGuard is not the thing refusing the request; the
	// assertion under test is about RemoteAddr, and a guard firing first would mask it.
	cfg.CORS.AllowedOrigins = []string{"*"}
	cfg.RateLimit.Enabled = false

	r := chi.NewRouter()
	installGlobalMiddleware(context.Background(), r, &AppState{Config: &cfg}, "")
	r.Handle("/*", next)
	return r
}
