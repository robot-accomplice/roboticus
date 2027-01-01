package api

import (
	"net/http"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/testutil"
)

func newListenTestServer(t *testing.T, cfg ServerConfig) *http.Server {
	t.Helper()
	cfgVal := core.DefaultConfig()
	state := &AppState{Store: testutil.TempStore(t), Config: &cfgVal, EventBus: NewEventBus(16)}
	return NewServer(t.Context(), cfg, state)
}

// KOP-429. Without ReadHeaderTimeout, net/http bounds the header read only through ReadTimeout.
// That couples the Slowloris guard to a whole-request deadline that exists for other reasons:
// set ReadTimeout to 0 (for example, for a long upload) and a client that sends header bytes
// slowly holds a connection forever. The header deadline must stand on its own.
func TestNewServer_SetsReadHeaderTimeout(t *testing.T) {
	cfg := DefaultServerConfig()
	cfg.ReadTimeout = 0
	srv := newListenTestServer(t, cfg)
	if srv.ReadHeaderTimeout <= 0 {
		t.Fatalf("ReadHeaderTimeout = %v; with ReadTimeout 0 a slow client holds a connection forever", srv.ReadHeaderTimeout)
	}
}

// KOP-429. "%s:%d" turns the IPv6 any-address "::" into ":::18789", which net.Listen rejects,
// so a bind that config validation accepts stopped the daemon. One owner builds the address,
// so the listener and the boot banner cannot disagree.
func TestServerConfig_AddrHandlesIPv6(t *testing.T) {
	cases := map[string]string{
		"::":        "[::]:18789",
		"127.0.0.1": "127.0.0.1:18789",
		"localhost": "localhost:18789",
	}
	for bind, want := range cases {
		cfg := ServerConfig{Bind: bind, Port: 18789}
		if got := cfg.Addr(); got != want {
			t.Errorf("Addr() for bind %q = %q, want %q", bind, got, want)
		}
	}
	cfg := DefaultServerConfig()
	cfg.Bind = "::"
	if srv := newListenTestServer(t, cfg); srv.Addr != cfg.Addr() {
		t.Errorf("server Addr %q differs from cfg.Addr() %q", srv.Addr, cfg.Addr())
	}
}
