package models

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/coder/websocket"

	"roboticus/cmd/internal/testhelp"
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

func TestCircuitCmds_DoNotUseKoposAPILoopback(t *testing.T) {
	var restCalls []string
	server := newCircuitControlTestServerWithGuard(t, &restCalls)
	defer server.Close()
	withCircuitTestConfig(t, server.URL)

	if err := circuitStatusCmd.RunE(circuitStatusCmd, nil); err != nil {
		t.Fatalf("circuit status: %v", err)
	}
	if err := circuitResetCmd.RunE(circuitResetCmd, []string{"anthropic"}); err != nil {
		t.Fatalf("circuit reset: %v", err)
	}
	if len(restCalls) > 0 {
		t.Fatalf("circuit commands called forbidden REST API loopback: %v", restCalls)
	}
}

func withCircuitTestConfig(t *testing.T, gatewayURL string) {
	t.Helper()
	testhelp.SetViper(t, "gateway.url", gatewayURL)
	testhelp.SetViper(t, "quiet", true)
}

func newCircuitControlTestServer(t *testing.T) *httptest.Server {
	return newCircuitControlTestServerWithGuard(t, nil)
}

func newCircuitControlTestServerWithGuard(t *testing.T, restCalls *[]string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if restCalls != nil && strings.HasPrefix(r.URL.Path, "/api/") {
			*restCalls = append(*restCalls, r.Method+" "+r.URL.Path)
			http.Error(w, "forbidden REST API loopback", http.StatusInternalServerError)
			return
		}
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
