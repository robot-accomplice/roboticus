package mcp

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// A remote MCP server controls the SSE stream. Without a cap on one event's total size it can send
// endless data: lines with no blank line and grow the client's buffer until memory runs out. The
// transport must drop an event over maxSSEEventBytes and still deliver the next valid event.
func TestSSETransport_DropsOversizedEvent(t *testing.T) {
	line := "data: " + strings.Repeat("x", 1024) + "\n"
	lines := maxSSEEventBytes/1024 + 8
	small := `{"jsonrpc":"2.0","id":7,"result":{}}`

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusOK)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		for i := 0; i < lines; i++ {
			_, _ = fmt.Fprint(w, line)
		}
		_, _ = fmt.Fprintf(w, "\ndata: %s\n\n", small)
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	transport, err := NewSSETransport(ctx, srv.URL)
	if err != nil {
		t.Fatalf("NewSSETransport: %v", err)
	}
	defer func() { _ = transport.Close() }()

	got, err := transport.Receive(ctx)
	if err != nil {
		t.Fatalf("Receive: %v", err)
	}
	if string(got) != small {
		t.Fatalf("first delivered event is %d bytes; want the small event %q (oversized event must be dropped)", len(got), small)
	}
}
