package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestStreamableHTTP_SessionIDReconnectAndListChanged(t *testing.T) {
	var (
		mu              sync.Mutex
		sessionCounter  int
		seenSessions    []string
		seenProtos      []string
		failNextCall    bool
		extraToolAdded  bool
		sendListChanged bool
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     int64           `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}

		mu.Lock()
		if sid := r.Header.Get(headerMCPSessionID); sid != "" {
			seenSessions = append(seenSessions, sid)
		}
		if pv := r.Header.Get(headerMCPProtocolVersion); pv != "" {
			seenProtos = append(seenProtos, pv)
		}
		mu.Unlock()

		switch req.Method {
		case "initialize":
			mu.Lock()
			sessionCounter++
			sid := fmt.Sprintf("sess-%d", sessionCounter)
			mu.Unlock()
			w.Header().Set(headerMCPSessionID, sid)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result": map[string]any{
					"protocolVersion": "2025-11-25",
					"serverInfo":      map[string]string{"name": "fake-streamable", "version": "1.0.0"},
				},
			})
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
		case "tools/list":
			mu.Lock()
			added := extraToolAdded
			mu.Unlock()
			toolsList := []map[string]any{
				{
					"name":        "ping",
					"description": "ping tool",
					"inputSchema": map[string]any{"type": "object"},
					"annotations": map[string]any{"readOnlyHint": true},
				},
			}
			if added {
				toolsList = append(toolsList, map[string]any{
					"name":        "dynamic_tool",
					"description": "added at runtime",
					"inputSchema": map[string]any{"type": "object"},
				})
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result":  map[string]any{"tools": toolsList},
			})
		case "tools/call":
			mu.Lock()
			drop := failNextCall
			failNextCall = false
			notify := sendListChanged
			sendListChanged = false
			mu.Unlock()
			if drop {
				http.Error(w, "upstream dropped", http.StatusBadGateway)
				return
			}
			if notify {
				w.Header().Set("Content-Type", "text/event-stream")
				flusher, _ := w.(http.Flusher)
				_, _ = fmt.Fprintf(w, "data: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/tools/list_changed\"}\n\n")
				_, _ = fmt.Fprintf(w, "data: {\"jsonrpc\":\"2.0\",\"id\":%d,\"result\":{\"content\":[{\"type\":\"text\",\"text\":\"ok-sse\"},{\"type\":\"image\",\"mimeType\":\"image/png\",\"data\":\"AAAA\"},{\"type\":\"resource\",\"resource\":{\"uri\":\"file:///tmp/x.txt\",\"mimeType\":\"text/plain\",\"text\":\"hello\"}}]}}\n\n", req.ID)
				if flusher != nil {
					flusher.Flush()
				}
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result": map[string]any{
					"content": []map[string]any{
						{"type": "text", "text": "pong"},
					},
				},
			})
		default:
			http.Error(w, "unknown method", http.StatusNotFound)
		}
	}))
	defer srv.Close()

	mgr := NewConnectionManager()
	defer mgr.CloseAll()

	refreshedCh := make(chan string, 4)
	mgr.OnToolsChanged(func(serverName string) {
		refreshedCh <- serverName
	})

	cfg := McpServerConfig{
		Name:      "demo",
		Transport: "streamable-http",
		URL:       srv.URL,
		Enabled:   true,
		Trusted:   true,
	}
	if err := mgr.Connect(context.Background(), cfg); err != nil {
		t.Fatalf("Connect streamable-http: %v", err)
	}

	// 1. Verify protocol negotiation, session ID round-trip, and annotations.
	conn, ok := mgr.Connection("demo")
	if !ok {
		t.Fatalf("expected connection demo")
	}
	if conn.ProtocolVersion != "2025-11-25" {
		t.Fatalf("ProtocolVersion = %q, want 2025-11-25", conn.ProtocolVersion)
	}
	if len(conn.Tools) != 1 || conn.Tools[0].ReadOnlyHint == nil || !*conn.Tools[0].ReadOnlyHint {
		t.Fatalf("expected readOnlyHint=true on ping tool, got %+v", conn.Tools)
	}

	res, err := mgr.CallTool(context.Background(), "demo", "ping", []byte(`{}`))
	if err != nil {
		t.Fatalf("CallTool initial: %v", err)
	}
	if res.Content != "pong" {
		t.Fatalf("CallTool content = %q, want pong", res.Content)
	}
	mu.Lock()
	if len(seenSessions) == 0 || seenSessions[0] != "sess-1" {
		mu.Unlock()
		t.Fatalf("expected Mcp-Session-Id sess-1 echoed, got %v", seenSessions)
	}
	mu.Unlock()

	// 2. Simulate disconnect mid-run; CallTool must transparently reconnect without restart.
	mu.Lock()
	failNextCall = true
	mu.Unlock()
	res, err = mgr.CallTool(context.Background(), "demo", "ping", []byte(`{}`))
	if err != nil {
		t.Fatalf("CallTool after simulated drop failed: %v", err)
	}
	if res.Content != "pong" {
		t.Fatalf("CallTool after reconnect = %q, want pong", res.Content)
	}
	statuses := mgr.Statuses()
	if len(statuses) != 1 || statuses[0].ReconnectCount < 1 {
		t.Fatalf("expected ReconnectCount >= 1, got %+v", statuses)
	}

	// Drain any reconnect refresh event before testing list_changed.
	for len(refreshedCh) > 0 {
		<-refreshedCh
	}

	// 3. Server adds a runtime tool and emits notifications/tools/list_changed over SSE,
	// alongside image and resource content blocks.
	mu.Lock()
	extraToolAdded = true
	sendListChanged = true
	mu.Unlock()
	res, err = mgr.CallTool(context.Background(), "demo", "ping", []byte(`{}`))
	if err != nil {
		t.Fatalf("CallTool SSE with list_changed: %v", err)
	}
	if !strings.Contains(res.Content, "ok-sse") ||
		!strings.Contains(res.Content, "[image content: mime=image/png bytes=4]") ||
		!strings.Contains(res.Content, "[resource content: uri=file:///tmp/x.txt mime=text/plain bytes=5]") {
		t.Fatalf("expected text + image/resource reference notes, got:\n%s", res.Content)
	}
	if strings.Contains(res.Content, "AAAA") {
		t.Fatalf("raw image base64 bytes must not be passed to model: %q", res.Content)
	}

	select {
	case srvName := <-refreshedCh:
		if srvName != "demo" {
			t.Fatalf("refreshed server = %q, want demo", srvName)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for notifications/tools/list_changed refresh")
	}

	conn, _ = mgr.Connection("demo")
	if len(conn.Tools) != 2 || conn.Tools[1].Name != "dynamic_tool" {
		t.Fatalf("expected dynamic_tool after list_changed refresh, got %+v", conn.Tools)
	}
}
