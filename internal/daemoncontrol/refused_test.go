package daemoncontrol

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// keyedDaemon accepts the control websocket only with the right x-api-key, as /ws does when
// server.api_key is set, and answers 401 otherwise.
func keyedDaemon(t *testing.T, key string) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Api-Key") != key {
			http.Error(w, `{"error":"missing API key"}`, http.StatusUnauthorized)
			return
		}
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
		if err != nil {
			return
		}
		_, _, _ = conn.Read(r.Context())
		_ = conn.Close(websocket.StatusNormalClosure, "")
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// KOP-202: a daemon that refuses the caller is RUNNING. Running must say so, so reset and
// mechanic abort instead of writing the live database from a second process.
func TestRunning_RefusalIsRunningNotDown(t *testing.T) {
	url := keyedDaemon(t, "k")
	ctx := context.Background()

	up, err := Client{Endpoint: url, Timeout: 2 * time.Second}.Running(ctx)
	if !up || !errors.Is(err, ErrRefused) {
		t.Fatalf("no key: up=%v err=%v, want up=true ErrRefused", up, err)
	}
	up, err = Client{Endpoint: url, Timeout: 2 * time.Second, APIKey: "k"}.Running(ctx)
	if !up || err != nil {
		t.Fatalf("with key: up=%v err=%v, want up=true nil", up, err)
	}
	up, err = Client{Endpoint: "http://127.0.0.1:1", Timeout: 500 * time.Millisecond}.Running(ctx)
	if up || err != nil {
		t.Fatalf("dead endpoint: up=%v err=%v, want up=false nil", up, err)
	}
}
