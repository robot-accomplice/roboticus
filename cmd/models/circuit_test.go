package models

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/coder/websocket"
	"github.com/spf13/viper"

	"roboticus/internal/api"
)

func TestCircuitStatusCmd_UsesDaemonControlWebSocket(t *testing.T) {
	server := newCircuitControlTestServer(t)
	defer server.Close()
	withCircuitTestConfig(t, server.URL)

	err := circuitStatusCmd.RunE(circuitStatusCmd, nil)
	if err != nil {
		t.Fatalf("circuit status: %v", err)
	}
}

func TestCircuitResetCmd_UsesDaemonControlWebSocket(t *testing.T) {
	server := newCircuitControlTestServer(t)
	defer server.Close()
	withCircuitTestConfig(t, server.URL)

	err := circuitResetCmd.RunE(circuitResetCmd, []string{"anthropic"})
	if err != nil {
		t.Fatalf("circuit reset: %v", err)
	}
}

func TestCircuitCmds_DoNotUseRoboticusAPILoopback(t *testing.T) {
	raw, err := os.ReadFile("circuit.go")
	if err != nil {
		t.Fatalf("read circuit.go: %v", err)
	}
	for _, banned := range []string{`"/api/`, `"NonRESTControlUnavailable"`} {
		if strings.Contains(string(raw), banned) {
			t.Fatalf("circuit command retained forbidden marker %q", banned)
		}
	}
}

func withCircuitTestConfig(t *testing.T, gatewayURL string) {
	t.Helper()
	oldURL := viper.GetString("gateway.url")
	oldQuiet := viper.GetBool("quiet")
	viper.Set("gateway.url", gatewayURL)
	viper.Set("quiet", true)
	t.Cleanup(func() {
		viper.Set("gateway.url", oldURL)
		viper.Set("quiet", oldQuiet)
	})
}

func newCircuitControlTestServer(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Fatalf("accept websocket: %v", err)
		}
		defer func() { _ = conn.Close(websocket.StatusNormalClosure, "done") }()
		writeServerMessage(t, r.Context(), conn, api.ServerMessage{Type: "connected"})
		for {
			_, raw, err := conn.Read(r.Context())
			if err != nil {
				return
			}
			var msg api.ClientMessage
			if err := json.Unmarshal(raw, &msg); err != nil {
				t.Fatalf("unmarshal client message: %v", err)
			}
			switch msg.Type {
			case api.MsgSubscribe:
				writeServerMessage(t, r.Context(), conn, api.ServerMessage{
					Type: api.TopicBreakers + ".snapshot",
					Data: map[string]any{
						"breakers": map[string]any{
							"anthropic": map[string]any{
								"state":    "closed",
								"failures": 0,
							},
						},
					},
				})
			case api.MsgControl:
				var control api.ControlCommand
				if err := json.Unmarshal(msg.Data, &control); err != nil {
					t.Fatalf("unmarshal control command: %v", err)
				}
				if control.Command != "routing.breaker.reset" {
					t.Fatalf("control command = %q", control.Command)
				}
				writeServerMessage(t, r.Context(), conn, api.ServerMessage{
					Type: "routing.breaker.updated",
					Data: map[string]any{"status": "reset", "provider": "anthropic"},
				})
			}
		}
	}))
}

func writeServerMessage(t *testing.T, ctx context.Context, conn *websocket.Conn, msg api.ServerMessage) {
	t.Helper()
	raw, err := json.Marshal(msg)
	if err != nil {
		t.Fatalf("marshal server message: %v", err)
	}
	if err := conn.Write(ctx, websocket.MessageText, raw); err != nil {
		t.Fatalf("write server message: %v", err)
	}
}
