package llm

import (
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
)

// TestBundledChatSidecarLoading pins the readiness probe the LittleLamb router gates on
// (ABORT #2): it must report loading ONLY on an HTTP 503 whose body marks a model load,
// so the router skips a stalling /completion during the load window — and must report
// NOT-loading for a healthy 200, a non-load 503, and a down sidecar, so those paths fail
// open fast. A silent drift in the 503-body match would re-open the 60s stall with
// nothing red; this test is the guard.
func TestBundledChatSidecarLoading(t *testing.T) {
	portOf := func(srv *httptest.Server) string {
		_, port, _ := net.SplitHostPort(srv.Listener.Addr().String())
		return port
	}
	withStub := func(t *testing.T, h http.HandlerFunc, want bool) {
		srv := httptest.NewServer(h)
		defer srv.Close()
		t.Setenv(EnvChatSidecarPort, portOf(srv))
		if got := BundledChatSidecarLoading(); got != want {
			t.Fatalf("BundledChatSidecarLoading = %v, want %v", got, want)
		}
	}

	t.Run("503 loading body -> loading", func(t *testing.T) {
		withStub(t, func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":{"message":"loading model","type":"unavailable_error"}}`))
		}, true)
	})
	t.Run("200 healthy -> not loading", func(t *testing.T) {
		withStub(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }, false)
	})
	t.Run("503 without a load marker -> not loading", func(t *testing.T) {
		withStub(t, func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":"internal"}`))
		}, false)
	})
	t.Run("down sidecar -> not loading (fails open fast)", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
		port := portOf(srv)
		srv.Close() // free the port: nothing is listening now
		t.Setenv(EnvChatSidecarPort, port)
		if BundledChatSidecarLoading() {
			t.Fatal("a down sidecar (connection refused) must not report loading")
		}
	})
}
