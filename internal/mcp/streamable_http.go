package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"roboticus/internal/core"
)

const (
	// DefaultMCPProtocolVersion is the MCP specification version offered during initialize (KOP-315).
	DefaultMCPProtocolVersion = "2025-11-25"
	headerMCPSessionID        = "Mcp-Session-Id"
	headerMCPProtocolVersion  = "MCP-Protocol-Version"
)

type protocolVersionSetter interface {
	setProtocolVersion(v string)
}

// StreamableHTTPTransport implements the MCP 2025-11-25 Streamable HTTP transport:
// POST JSON-RPC messages with Accept: application/json, text/event-stream, tracking
// Mcp-Session-Id and MCP-Protocol-Version across requests.
type StreamableHTTPTransport struct {
	endpoint        string
	headers         map[string]string
	client          *http.Client
	mu              sync.RWMutex
	sessionID       string
	protocolVersion string
	incoming        chan json.RawMessage
	done            chan struct{}
	closeOnce       sync.Once
}

// NewStreamableHTTPTransport creates a streamable HTTP transport for an MCP server.
func NewStreamableHTTPTransport(cfg McpServerConfig) (*StreamableHTTPTransport, error) {
	endpoint := strings.TrimSpace(cfg.URL)
	if endpoint == "" {
		return nil, fmt.Errorf("mcp streamable-http: URL is required")
	}
	connectTimeout := time.Duration(cfg.ConnectTimeoutSeconds) * time.Second
	if connectTimeout <= 0 {
		connectTimeout = time.Duration(core.DefaultMCPConnectTimeoutSeconds) * time.Second
	}
	dialer := &net.Dialer{Timeout: connectTimeout, KeepAlive: 30 * time.Second}
	tr := &http.Transport{
		DialContext:           dialer.DialContext,
		TLSHandshakeTimeout:   connectTimeout,
		ResponseHeaderTimeout: connectTimeout,
	}
	client := &http.Client{
		Transport:     tr,
		CheckRedirect: sameOriginRedirect,
	}
	return &StreamableHTTPTransport{
		endpoint:        endpoint,
		headers:         cloneStringMap(cfg.Headers),
		client:          client,
		protocolVersion: DefaultMCPProtocolVersion,
		incoming:        make(chan json.RawMessage, 64),
		done:            make(chan struct{}),
	}, nil
}

// SessionID returns the Mcp-Session-Id negotiated with the server, if any.
func (t *StreamableHTTPTransport) SessionID() string {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.sessionID
}

func (t *StreamableHTTPTransport) setProtocolVersion(v string) {
	if strings.TrimSpace(v) == "" {
		return
	}
	t.mu.Lock()
	t.protocolVersion = strings.TrimSpace(v)
	t.mu.Unlock()
}

func (t *StreamableHTTPTransport) Send(ctx context.Context, msg json.RawMessage) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.endpoint, bytes.NewReader(msg))
	if err != nil {
		return fmt.Errorf("mcp streamable-http: build request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	for k, v := range t.headers {
		req.Header.Set(k, v)
	}
	t.mu.RLock()
	sid := t.sessionID
	pver := t.protocolVersion
	t.mu.RUnlock()
	if sid != "" {
		req.Header.Set(headerMCPSessionID, sid)
	}
	if pver != "" {
		req.Header.Set(headerMCPProtocolVersion, pver)
	}

	resp, err := t.client.Do(req)
	if err != nil {
		return fmt.Errorf("mcp streamable-http: post: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if newSID := strings.TrimSpace(resp.Header.Get(headerMCPSessionID)); newSID != "" {
		t.mu.Lock()
		t.sessionID = newSID
		t.mu.Unlock()
	}

	if resp.StatusCode == http.StatusAccepted || resp.StatusCode == http.StatusNoContent {
		return nil
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("mcp streamable-http: HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	if strings.Contains(ct, "text/event-stream") {
		return t.readSSEBody(ctx, resp.Body)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("mcp streamable-http: read body: %w", err)
	}
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return nil
	}
	return t.enqueue(ctx, json.RawMessage(trimmed))
}

func (t *StreamableHTTPTransport) readSSEBody(ctx context.Context, r io.Reader) error {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	var dataLines []string
	flush := func() error {
		if len(dataLines) == 0 {
			return nil
		}
		payload := strings.TrimSpace(strings.Join(dataLines, "\n"))
		dataLines = dataLines[:0]
		if payload == "" {
			return nil
		}
		return t.enqueue(ctx, json.RawMessage(payload))
	}
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			if err := flush(); err != nil {
				return err
			}
			continue
		}
		if strings.HasPrefix(line, "data:") {
			dataLines = append(dataLines, strings.TrimSpace(strings.TrimPrefix(line, "data:")))
		}
	}
	if err := scanner.Err(); err != nil {
		return fmt.Errorf("mcp streamable-http: read event stream: %w", err)
	}
	return flush()
}

func (t *StreamableHTTPTransport) enqueue(ctx context.Context, msg json.RawMessage) error {
	select {
	case t.incoming <- msg:
		return nil
	case <-t.done:
		return fmt.Errorf("mcp streamable-http: transport closed")
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (t *StreamableHTTPTransport) Receive(ctx context.Context) (json.RawMessage, error) {
	select {
	case msg := <-t.incoming:
		return msg, nil
	case <-t.done:
		return nil, io.EOF
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (t *StreamableHTTPTransport) Close() error {
	t.closeOnce.Do(func() {
		close(t.done)
	})
	return nil
}

// ConnectStreamableHTTPWithConfig connects to an MCP server using Streamable HTTP,
// negotiates the protocol version, and lists available tools.
func ConnectStreamableHTTPWithConfig(ctx context.Context, cfg McpServerConfig) (*Connection, error) {
	transport, err := NewStreamableHTTPTransport(cfg)
	if err != nil {
		return nil, err
	}
	conn := newConnection(cfg.Name, transport)
	if err := conn.initialize(ctx); err != nil {
		_ = transport.Close()
		return nil, fmt.Errorf("mcp: initialize failed: %w", err)
	}
	if err := conn.listTools(ctx); err != nil {
		_ = transport.Close()
		return nil, fmt.Errorf("mcp: list tools failed: %w", err)
	}
	return conn, nil
}
