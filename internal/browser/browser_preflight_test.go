// Code organization: test file split by responsibility (~500-line cap).
package browser

import (
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestCDPEndpointResponds proves the pre-flight port probe behind Start's correct-attach guard
// (QA-2): true when a CDP endpoint already answers on the configured port, false when it is closed.
func TestCDPEndpointResponds(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	port := srv.Listener.Addr().(*net.TCPAddr).Port

	if occupied := NewBrowser(BrowserConfig{CDPPort: port}); !occupied.cdpEndpointResponds() {
		t.Fatal("cdpEndpointResponds must be true when a CDP endpoint is serving the port")
	}

	// A definitely-closed port: reserve one, then release it so nothing is listening.
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closedPort := l.Addr().(*net.TCPAddr).Port
	_ = l.Close()
	if closed := NewBrowser(BrowserConfig{CDPPort: closedPort}); closed.cdpEndpointResponds() {
		t.Fatal("cdpEndpointResponds must be false when the port is closed")
	}
}

// TestStart_RefusesWhenCDPPortOccupied proves Start fails loudly instead of silently attaching to a
// pre-existing browser or orphaned daemon that already owns the CDP port (QA-2). ExecutablePath is set
// so Start reaches the port guard without depending on a real chromium install; it is never spawned
// because the guard trips first.
func TestStart_RefusesWhenCDPPortOccupied(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	port := srv.Listener.Addr().(*net.TCPAddr).Port

	b := NewBrowser(BrowserConfig{Backend: BackendNativeCDP, CDPPort: port, ExecutablePath: "/bin/true"})
	err := b.Start()
	if err == nil || !strings.Contains(err.Error(), "already serving") {
		t.Fatalf("Start must refuse when the CDP port is occupied, got %v", err)
	}
	if b.IsRunning() {
		t.Fatal("Start must not mark the browser running when it refused to attach")
	}
}
