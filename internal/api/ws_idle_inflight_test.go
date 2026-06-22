// Code organization: test file split by responsibility (~500-line cap).
package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// dialWSPair stands up an httptest server that accepts a single WebSocket and
// returns the server-side and client-side connections plus a cleanup func. The
// accept handler hands the server conn back over a channel so the test can drive
// the pumps directly.
func dialWSPair(t *testing.T) (server, client *websocket.Conn, cleanup func()) {
	t.Helper()
	srvCh := make(chan *websocket.Conn, 1)
	hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Errorf("accept: %v", err)
			return
		}
		srvCh <- c
		// Block until the test signals done by closing the request context; the
		// handler must stay alive so the conn is not torn down by httptest.
		<-r.Context().Done()
	}))
	url := "ws" + hs.URL[len("http"):]
	cc, _, err := websocket.Dial(context.Background(), url, nil)
	if err != nil {
		hs.Close()
		t.Fatalf("dial: %v", err)
	}
	sc := <-srvCh
	return sc, cc, func() {
		_ = cc.CloseNow()
		_ = sc.CloseNow()
		hs.Close()
	}
}

// TestWritePump_DoesNotIdleCloseWhileControlInFlight is the RED-first guard for
// the maintenance idle-timeout bug: a long-running control command (e.g.
// db.maintenance.run) blocks the read pump, so no inbound message resets the
// idle timer. Before the fix the write pump fired the idle timeout and closed
// the connection mid-op, surfacing to the client as
// `received close frame: ... idle timeout`. With the in-flight guard the write
// pump must re-arm the timer (keep the conn open) while a command is running,
// then close once the connection is genuinely idle.
func TestWritePump_DoesNotIdleCloseWhileControlInFlight(t *testing.T) {
	sc, cc, cleanup := dialWSPair(t)
	defer cleanup()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	c := &wsConn{conn: sc, ctx: ctx, topics: NewTopicRegistry()}
	// Simulate a control command that has started running on the read pump.
	c.controlInFlight.Store(true)

	const idle = 40 * time.Millisecond
	pingTicker := time.NewTicker(time.Hour) // do not interfere
	defer pingTicker.Stop()
	jsonPingTicker := time.NewTicker(time.Hour)
	defer jsonPingTicker.Stop()
	idleTimer := time.NewTimer(idle)
	defer idleTimer.Stop()
	clientDone := make(chan struct{})

	sub := make(chan string)
	pumpDone := make(chan struct{})
	go func() {
		c.runWritePump(sub, pingTicker, jsonPingTicker, idle, idleTimer, clientDone)
		close(pumpDone)
	}()

	// A single long-lived client read: coder/websocket fails the connection if a
	// Read context is canceled, so we must NOT poll-by-cancel. The read returns
	// only when the server delivers a message or a close frame. While a control
	// command is in flight the read must block past many idle windows.
	readResult := make(chan error, 1)
	go func() {
		_, _, err := cc.Read(context.Background())
		readResult <- err
	}()

	// Hold the command "in flight" across several idle windows; the read must not
	// return (no close frame) because the connection is alive and working.
	select {
	case err := <-readResult:
		if ce := websocket.CloseStatus(err); ce != -1 {
			t.Fatalf("connection idle-closed (%v) while control command in flight", ce)
		}
		t.Fatalf("unexpected read return while in flight: %v", err)
	case <-time.After(8 * idle):
		// Good: still open after 8 idle windows of in-flight work.
	}

	// Command completes: clear the flag. The next idle-timer fire must close the
	// connection with the idle-timeout close frame (protection for genuinely dead
	// connections is intact).
	c.controlInFlight.Store(false)

	select {
	case err := <-readResult:
		if websocket.CloseStatus(err) != websocket.StatusNormalClosure {
			t.Fatalf("expected StatusNormalClosure idle close after completion, got %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("expected idle close after command completed, read still blocked")
	}
	select {
	case <-pumpDone:
	case <-time.After(2 * time.Second):
		t.Fatalf("write pump did not exit after idle close")
	}
}
