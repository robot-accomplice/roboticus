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

// QuiesceRuntime sends the quiesce control command and returns the set of
// sidecars the daemon stopped, so `upgrade all` can log what it released before
// extracting.
func TestClientQuiesceRuntime(t *testing.T) {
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
		_ = json.Unmarshal(data, &cm)
		var cmd api.ControlCommand
		_ = json.Unmarshal(cm.Data, &cmd)
		gotCommand = cmd.Command
		requestID, _ := cmd.Patch["request_id"].(string)
		reply := api.ServerMessage{
			Type: "runtime.sidecars.quiesce.response",
			Data: map[string]any{"request_id": requestID, "quiesced": []string{"embedder"}},
		}
		payload, _ := json.Marshal(reply)
		_ = conn.Write(r.Context(), websocket.MessageText, payload)
	}))
	defer srv.Close()

	client := Client{Endpoint: srv.URL, Timeout: 2 * time.Second}
	quiesced, err := client.QuiesceRuntime(context.Background())
	if err != nil {
		t.Fatalf("QuiesceRuntime: %v", err)
	}
	if gotCommand != runtimeQuiesceCommand {
		t.Errorf("daemon received command %q, want %q", gotCommand, runtimeQuiesceCommand)
	}
	if len(quiesced) != 1 || quiesced[0] != "embedder" {
		t.Errorf("quiesced = %v, want [embedder]", quiesced)
	}
}

// A daemon-side quiesce error surfaces as an error (fail-loud), so the CLI can
// fall back to a direct extract rather than assume the DLL was freed.
func TestClientQuiesceRuntimeDaemonError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
		if err != nil {
			return
		}
		defer func() { _ = conn.Close(websocket.StatusNormalClosure, "") }()
		_, _, _ = conn.Read(r.Context())
		reply := api.ServerMessage{
			Type: "runtime.sidecars.quiesce.error",
			Data: map[string]any{"detail": "unavailable"},
		}
		payload, _ := json.Marshal(reply)
		_ = conn.Write(r.Context(), websocket.MessageText, payload)
	}))
	defer srv.Close()

	client := Client{Endpoint: srv.URL, Timeout: 2 * time.Second}
	if _, err := client.QuiesceRuntime(context.Background()); err == nil {
		t.Fatal("expected an error when the daemon reports quiesce.error")
	}
}

// ResumeRuntime sends the resume command and succeeds on the daemon's response.
func TestClientResumeRuntime(t *testing.T) {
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
		_ = json.Unmarshal(data, &cm)
		var cmd api.ControlCommand
		_ = json.Unmarshal(cm.Data, &cmd)
		gotCommand = cmd.Command
		requestID, _ := cmd.Patch["request_id"].(string)
		reply := api.ServerMessage{
			Type: "runtime.sidecars.resume.response",
			Data: map[string]any{"request_id": requestID},
		}
		payload, _ := json.Marshal(reply)
		_ = conn.Write(r.Context(), websocket.MessageText, payload)
	}))
	defer srv.Close()

	client := Client{Endpoint: srv.URL, Timeout: 2 * time.Second}
	if err := client.ResumeRuntime(context.Background()); err != nil {
		t.Fatalf("ResumeRuntime: %v", err)
	}
	if gotCommand != runtimeResumeCommand {
		t.Errorf("daemon received command %q, want %q", gotCommand, runtimeResumeCommand)
	}
}
