package daemoncontrol

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/coder/websocket"

	"roboticus/internal/api"
)

// TestClientRunReset pins the daemon-routed reset round-trip: the client sends a
// db.reset.run control command WITH ConfirmUnsafe (reset is destructive — the daemon
// rejects an unconfirmed command), and surfaces the daemon's completed/error reply.
// This is the path `roboticus reset` takes while the daemon is up, instead of opening
// the live DB from a second process.
func TestClientRunReset(t *testing.T) {
	var gotConfirmUnsafe bool
	var gotCommand string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
		if err != nil {
			return
		}
		defer func() { _ = conn.Close(websocket.StatusNormalClosure, "") }()

		_, data, err := conn.Read(r.Context())
		if err != nil {
			return
		}
		var cm api.ClientMessage
		if err := json.Unmarshal(data, &cm); err != nil {
			return
		}
		var cmd api.ControlCommand
		_ = json.Unmarshal(cm.Data, &cmd)
		gotCommand = cmd.Command
		gotConfirmUnsafe = cmd.ConfirmUnsafe
		requestID, _ := cmd.Patch["request_id"].(string)

		reply := api.ServerMessage{
			Type: "db.reset.completed",
			Data: map[string]any{"request_id": requestID, "status": "ok"},
		}
		payload, _ := json.Marshal(reply)
		_ = conn.Write(r.Context(), websocket.MessageText, payload)
	}))
	defer srv.Close()

	client := Client{Endpoint: srv.URL, Timeout: 2 * time.Second}
	resp, err := client.RunReset(context.Background())
	if err != nil {
		t.Fatalf("RunReset against a reachable daemon: %v", err)
	}
	if resp["status"] != "ok" {
		t.Errorf("reset response status = %v, want ok", resp["status"])
	}
	if gotCommand != dbResetCommand {
		t.Errorf("daemon received command %q, want %q", gotCommand, dbResetCommand)
	}
	// The destructive op MUST carry confirmation, or the daemon would reject it.
	if !gotConfirmUnsafe {
		t.Error("RunReset did not send ConfirmUnsafe; the daemon would reject the reset")
	}
}

// TestClientRunResetDaemonError surfaces a daemon-side reset failure as an error
// (fail-loud), rather than silently reporting success.
func TestClientRunResetDaemonError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
		if err != nil {
			return
		}
		defer func() { _ = conn.Close(websocket.StatusNormalClosure, "") }()
		_, _, err = conn.Read(r.Context())
		if err != nil {
			return
		}
		reply := api.ServerMessage{
			Type: "db.reset.error",
			Data: map[string]any{"status": "error", "detail": "store_unavailable"},
		}
		payload, _ := json.Marshal(reply)
		_ = conn.Write(r.Context(), websocket.MessageText, payload)
	}))
	defer srv.Close()

	client := Client{Endpoint: srv.URL, Timeout: 2 * time.Second}
	if _, err := client.RunReset(context.Background()); err == nil {
		t.Fatal("expected RunReset to return an error when the daemon reports db.reset.error")
	}
}
