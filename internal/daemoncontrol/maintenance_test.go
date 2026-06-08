package daemoncontrol

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func TestClientPing(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
		if err != nil {
			return
		}
		// Hold the connection until the client closes (the ping).
		_, _, _ = conn.Read(r.Context())
		_ = conn.Close(websocket.StatusNormalClosure, "")
	}))
	defer srv.Close()

	up := Client{Endpoint: srv.URL, Timeout: 2 * time.Second}
	if err := up.Ping(context.Background()); err != nil {
		t.Fatalf("Ping reachable daemon: %v", err)
	}

	down := Client{Endpoint: "http://127.0.0.1:1", Timeout: 500 * time.Millisecond}
	if err := down.Ping(context.Background()); err == nil {
		t.Fatalf("expected Ping to fail for a dead endpoint")
	}
}
