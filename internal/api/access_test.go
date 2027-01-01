package api

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"roboticus/internal/core"
	"roboticus/internal/testutil"
)

const (
	accessTestKey      = "kop202-test-key"
	accessLoopbackAddr = "127.0.0.1:40000"
	accessRemoteAddr   = "203.0.113.10:40000"
)

// The access decision must fail closed when the caller does not say which surface it
// wants: a new gate that forgets to set Surface must deny, not inherit some default.
func TestDecideAccess_UnknownSurfaceFailsClosed(t *testing.T) {
	for _, key := range []string{"", accessTestKey} {
		d := DecideAccess(AccessRequest{ConfiguredKey: key, RemoteAddr: accessLoopbackAddr, PresentedKey: key})
		if d.Allowed {
			t.Fatalf("key=%q: unknown surface was allowed; reason=%s", key, d.Reason)
		}
		if d.Reason != AccessReasonUnknownSurface {
			t.Fatalf("key=%q: reason=%s, want %s", key, d.Reason, AccessReasonUnknownSurface)
		}
	}
}

// KOP-202 defect: with a key set, /ws used to skip the ticket check when the ticket
// store was nil, so a caller with no key and no ticket got operator control.
func TestDecideAccess_WebSocketWithKeyAndNilTicketStoreDenies(t *testing.T) {
	d := DecideAccess(AccessRequest{
		Surface:       AccessSurfaceWebSocket,
		ConfiguredKey: accessTestKey,
		RemoteAddr:    accessLoopbackAddr,
		Ticket:        "wst_anything",
	})
	if d.Allowed {
		t.Fatal("websocket with a key set and no ticket store must be denied")
	}
	if d.Reason != AccessReasonTicketStoreMissing {
		t.Fatalf("reason=%s, want %s", d.Reason, AccessReasonTicketStoreMissing)
	}
}

// HandleWebSocket must apply the decision above, not only DecideAccess in isolation.
func TestHandleWebSocket_WithKeyAndNilTicketStoreRefuses(t *testing.T) {
	h := HandleWebSocket(WSHandlerDeps{APIKey: accessTestKey, Bus: NewEventBus(1)})
	req := httptest.NewRequest(http.MethodGet, "/ws?ticket=wst_anything", nil)
	req.RemoteAddr = accessLoopbackAddr
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status=%d, want 401; body=%s", rec.Code, rec.Body.String())
	}
}

// A CLI that presents the key must not spend a ticket: the key is checked first.
func TestDecideAccess_WebSocketKeyDoesNotSpendTicket(t *testing.T) {
	store := NewTicketStore(t.Context(), time.Minute)
	ticket := store.Issue()
	d := DecideAccess(AccessRequest{
		Surface: AccessSurfaceWebSocket, ConfiguredKey: accessTestKey, RemoteAddr: accessRemoteAddr,
		PresentedKey: accessTestKey, Ticket: ticket, Tickets: store,
	})
	if !d.Allowed || d.Reason != AccessReasonKeyMatched {
		t.Fatalf("key holder refused: %+v", d)
	}
	if !store.Validate(ticket) {
		t.Fatal("presenting the key consumed the ticket")
	}
}

// newKeyedAccessServer builds the real router with server.api_key set.
func newKeyedAccessServer(t *testing.T) http.Handler {
	t.Helper()
	cfgVal := core.DefaultConfig()
	state := &AppState{Store: testutil.TempStore(t), Config: &cfgVal, EventBus: NewEventBus(16)}
	cfg := DefaultServerConfig()
	cfg.APIKey = accessTestKey
	return NewServer(t.Context(), cfg, state).Handler
}

func serveAs(h http.Handler, method, remoteAddr, path string, header http.Header) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, nil)
	req.RemoteAddr = remoteAddr
	for k, v := range header {
		req.Header[k] = v
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

var injectedTicketRE = regexp.MustCompile(`var WS_TICKET = "(wst_[0-9a-f]+)";`)

// With a key set the operator must still load the dashboard from this host, and the page
// must carry a ticket that opens /ws. Before KOP-202 the key locked the dashboard out.
func TestKeyedServer_DashboardLoadsFromLoopbackAndTicketOpensWebSocket(t *testing.T) {
	h := newKeyedAccessServer(t)
	ts := httptest.NewServer(h) // httptest listens on 127.0.0.1, so callers are loopback.
	t.Cleanup(ts.Close)

	resp, err := http.Get(ts.URL + "/")
	if err != nil {
		t.Fatalf("GET /: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET / from loopback with key set: status=%d body=%s", resp.StatusCode, body)
	}
	m := injectedTicketRE.FindSubmatch(body)
	if m == nil {
		t.Fatal("dashboard did not inject a WS ticket while a key is set")
	}

	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws?ticket=" + string(m[1])
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatalf("/ws refused the injected ticket: %v", err)
	}
	_ = conn.Close(websocket.StatusNormalClosure, "")

	// The ticket is single use: the same ticket must not open a second connection.
	if c2, _, err := websocket.Dial(ctx, wsURL, nil); err == nil {
		_ = c2.Close(websocket.StatusNormalClosure, "")
		t.Fatal("/ws accepted a spent ticket")
	}
}

func TestKeyedServer_RefusalsFailClosed(t *testing.T) {
	h := newKeyedAccessServer(t)
	keyHeader := http.Header{"X-Api-Key": []string{accessTestKey}}
	cases := []struct {
		name   string
		method string
		remote string
		path   string
		header http.Header
		want   int
	}{
		// The page hands out a ticket, so it must never reach a non-loopback caller, even one with the key.
		{"non-loopback dashboard root", http.MethodGet, accessRemoteAddr, "/", keyHeader, http.StatusForbidden},
		{"non-loopback dashboard path", http.MethodGet, accessRemoteAddr, "/dashboard", nil, http.StatusForbidden},
		// No key and no ticket: /ws must refuse even from loopback once a key is set.
		{"ws without key or ticket", http.MethodGet, accessLoopbackAddr, "/ws", nil, http.StatusUnauthorized},
		{"ws with unknown ticket", http.MethodGet, accessLoopbackAddr, "/ws?ticket=wst_00", nil, http.StatusUnauthorized},
		{"ws with wrong key", http.MethodGet, accessLoopbackAddr, "/ws", http.Header{"X-Api-Key": []string{"wrong"}}, http.StatusUnauthorized},
		// The REST API is enforced: loopback alone is no longer enough.
		{"api without key from loopback", http.MethodGet, accessLoopbackAddr, "/api/sessions", nil, http.StatusUnauthorized},
		{"ws-ticket without key", http.MethodPost, accessLoopbackAddr, "/api/ws-ticket", nil, http.StatusUnauthorized},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := serveAs(h, tc.method, tc.remote, tc.path, tc.header)
			if rec.Code != tc.want {
				t.Fatalf("status=%d, want %d; body=%s", rec.Code, tc.want, rec.Body.String())
			}
		})
	}

	rec := serveAs(h, http.MethodGet, accessLoopbackAddr, "/api/sessions", keyHeader)
	if rec.Code != http.StatusOK {
		t.Fatalf("api with key: status=%d body=%s", rec.Code, rec.Body.String())
	}
}

// Without a key the dashboard keeps its old shape: no ticket, loopback only.
func TestDashboardHandler_NoKeyInjectsNullTicket(t *testing.T) {
	rec := httptest.NewRecorder()
	DashboardHandler(nil).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if !strings.Contains(rec.Body.String(), "var WS_TICKET = null;") {
		t.Fatal("dashboard without a key must inject WS_TICKET = null")
	}
}

// With a key set, the dashboard page hands out a ticket that opens /ws. A reverse proxy on this
// host makes every remote caller look like loopback by RemoteAddr, so a loopback peer alone must
// not get the page: the request must also name a loopback Host and carry no forwarding header.
// A remote caller behind such a proxy would otherwise take the ticket and get Operator control
// without the key.
func TestKeyedServer_DashboardRefusesProxiedRequests(t *testing.T) {
	h := newKeyedAccessServer(t)
	cases := []struct {
		name   string
		url    string
		header http.Header
		want   int
	}{
		{"loopback IPv4 host", "http://127.0.0.1:18789/", nil, http.StatusOK},
		{"localhost host", "http://localhost:18789/", nil, http.StatusOK},
		{"loopback IPv6 host", "http://[::1]:18789/", nil, http.StatusOK},
		// DNS rebinding or a proxy that keeps the public Host.
		{"public host", "http://roboticus.example:8080/", nil, http.StatusForbidden},
		{"X-Forwarded-For", "http://127.0.0.1:18789/", http.Header{"X-Forwarded-For": []string{"198.51.100.7"}}, http.StatusForbidden},
		{"Forwarded", "http://127.0.0.1:18789/", http.Header{"Forwarded": []string{"for=198.51.100.7"}}, http.StatusForbidden},
		{"X-Real-IP", "http://127.0.0.1:18789/", http.Header{"X-Real-Ip": []string{"198.51.100.7"}}, http.StatusForbidden},
		{"True-Client-IP", "http://127.0.0.1:18789/", http.Header{"True-Client-Ip": []string{"198.51.100.7"}}, http.StatusForbidden},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, tc.url, nil)
			req.RemoteAddr = accessLoopbackAddr
			for k, v := range tc.header {
				req.Header[k] = v
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != tc.want {
				t.Fatalf("status=%d, want %d; body=%s", rec.Code, tc.want, rec.Body.String())
			}
			if tc.want != http.StatusOK && injectedTicketRE.MatchString(rec.Body.String()) {
				t.Fatal("a refused dashboard response carried a WS ticket")
			}
		})
	}
}

// Without a key the dashboard hands out no ticket, so the Host and forwarding checks do not
// apply: an existing no-key install behind a local proxy keeps working.
func TestDecideAccess_DashboardNoKeyIgnoresHostAndForwarding(t *testing.T) {
	d := DecideAccess(AccessRequest{
		Surface:    AccessSurfaceDashboard,
		RemoteAddr: accessLoopbackAddr,
		Host:       "roboticus.example:8080",
		Forwarded:  true,
	})
	if !d.Allowed {
		t.Fatalf("no-key dashboard from loopback refused: %+v", d)
	}
}
