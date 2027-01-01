package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"roboticus/internal/core"
	"roboticus/internal/textutil"
	"net"
	"net/http"
	neturl "net/url"
	"strings"
	"sync"
	"time"

	"github.com/rs/zerolog/log"
)

// SSETransport communicates with an MCP server over HTTP SSE (Server-Sent
// Events). Outbound messages are POST requests; inbound messages arrive as SSE
// events.
type SSETransport struct {
	baseURL         string
	messageURL      string
	streamClient    *http.Client
	postClient      *http.Client
	headers         map[string]string
	messages        chan json.RawMessage
	cancel          context.CancelFunc
	done            chan struct{}
	streamReady     chan struct{}
	streamReadyOnce sync.Once
	mu              sync.RWMutex
}

const ssePostTimeout = 30 * time.Second

// maxSSEEventBytes caps the total data of one SSE event (and of one line), so a remote server cannot
// grow the client buffer without bound. An event over the cap is dropped and logged.
const maxSSEEventBytes = 1 << 20

// maxSSERedirects is net/http's own default redirect limit. A custom CheckRedirect replaces
// that default, so sameOriginRedirect restates it rather than lifting the limit.
const maxSSERedirects = 10

// connectTimeout is the connect, TLS and response-header limit of the server entry
// (connect_timeout_seconds, 0 = core.DefaultMCPConnectTimeoutSeconds).
func (c McpServerConfig) connectTimeout() time.Duration {
	s := c.ConnectTimeoutSeconds
	if s <= 0 {
		s = core.DefaultMCPConnectTimeoutSeconds
	}
	return time.Duration(s) * time.Second
}

// sseTransport bounds each phase before the first response byte: a server that accepts the
// connection and never answers would otherwise hold the event stream open with no events, and the
// connection would look up while every request waits for a reply that cannot come. The stream
// body has no limit: it is meant to stay open.
//
// It is not httpx.GuardedHTTPClient: that client refuses loopback and private addresses, and an
// MCP server the operator configures is often local. The SSRF risk it guards against is closed
// here by origin: the endpoint event and every redirect must stay on the configured origin
// (resolveSSEEndpoint, sameOriginRedirect).
func sseTransport(connect time.Duration) *http.Transport {
	return &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           (&net.Dialer{Timeout: connect}).DialContext,
		TLSHandshakeTimeout:   connect,
		ResponseHeaderTimeout: connect,
		ForceAttemptHTTP2:     true,
	}
}

// validateSSEURL parses and validates an MCP SSE endpoint URL, requiring an
// explicit http or https scheme and a non-empty host.
func validateSSEURL(raw string) (*neturl.URL, error) {
	u, err := neturl.Parse(strings.TrimSpace(raw))
	if err != nil {
		return nil, fmt.Errorf("mcp sse: invalid URL: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, fmt.Errorf("mcp sse: unsupported URL scheme %q (expected http or https)", u.Scheme)
	}
	if u.Host == "" || u.Hostname() == "" {
		return nil, fmt.Errorf("mcp sse: URL missing host")
	}
	return u, nil
}

// NewSSETransportWithConfig connects to an MCP SSE server using the runtime
// configuration contract, including auth-bearing headers when configured.
func NewSSETransportWithConfig(ctx context.Context, cfg McpServerConfig) (*SSETransport, error) {
	parsedURL, err := validateSSEURL(cfg.URL)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(ctx)

	baseURL := strings.TrimSuffix(parsedURL.String(), "/")
	transport := sseTransport(cfg.connectTimeout())
	t := &SSETransport{
		baseURL:         baseURL,
		messageURL:      baseURL,
		streamClient:    &http.Client{Transport: transport, CheckRedirect: sameOriginRedirect},
		postClient:      &http.Client{Transport: transport, Timeout: ssePostTimeout, CheckRedirect: sameOriginRedirect},
		headers:         cloneStringMap(cfg.Headers),
		messages:        make(chan json.RawMessage, 64),
		cancel:          cancel,
		done:            make(chan struct{}),
		streamReady:     make(chan struct{}),
		streamReadyOnce: sync.Once{},
	}

	go t.listenSSE(ctx)

	return t, nil
}

func (t *SSETransport) listenSSE(ctx context.Context) {
	defer close(t.done)
	defer close(t.messages)

	parsedURL, err := validateSSEURL(t.baseURL)
	if err != nil {
		return
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, parsedURL.String(), nil)
	if err != nil {
		return
	}
	req.Header.Set("Accept", "text/event-stream")
	t.applyHeaders(req)

	resp, err := t.streamClient.Do(req)
	if err != nil {
		log.Warn().AnErr("error", withoutURL(err)).Str("server", originOf(t.baseURL)).Msg("mcp sse: event stream did not open")
		return
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		log.Warn().Int("status", resp.StatusCode).Str("server", originOf(t.baseURL)).Msg("mcp sse: event stream refused")
		return
	}

	t.markStreamReady()

	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 64*1024), maxSSEEventBytes)

	var eventName string
	var dataLines []string
	eventBytes, oversized := 0, false
	dispatch := func() {
		eventBytes = 0
		if oversized {
			oversized = false
			eventName = ""
			return
		}
		if len(dataLines) == 0 {
			eventName = ""
			return
		}
		payload := strings.Join(dataLines, "\n")
		t.handleSSEEvent(ctx, eventName, payload)
		eventName = ""
		dataLines = nil
	}

	for scanner.Scan() {
		line := scanner.Text()
		switch {
		case line == "":
			dispatch()
		case strings.HasPrefix(line, ":"):
			continue
		case strings.HasPrefix(line, "event:"):
			eventName = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
		case strings.HasPrefix(line, "data:"):
			data := strings.TrimPrefix(line, "data:")
			data = strings.TrimPrefix(data, " ")
			trimmed := strings.TrimSpace(data)
			if trimmed == "" || trimmed == "[DONE]" || oversized {
				continue
			}
			eventBytes += len(data) + 1
			if eventBytes > maxSSEEventBytes {
				log.Warn().Str("server", originOf(t.baseURL)).Int("max_bytes", maxSSEEventBytes).
					Msg("mcp sse: event too large; dropped")
				oversized, dataLines = true, nil
				continue
			}
			dataLines = append(dataLines, data)
		}
	}
	dispatch()
	if err := scanner.Err(); err != nil && ctx.Err() == nil {
		log.Warn().AnErr("error", withoutURL(err)).Str("server", originOf(t.baseURL)).Msg("mcp sse: event stream ended with an error")
	}
}

func (t *SSETransport) handleSSEEvent(ctx context.Context, eventName, payload string) {
	if payload == "" || payload == "[DONE]" {
		return
	}
	if eventName == "endpoint" {
		if resolved := resolveSSEEndpoint(t.baseURL, payload); resolved != "" {
			t.mu.Lock()
			t.messageURL = resolved
			t.mu.Unlock()
		}
		return
	}
	select {
	case t.messages <- json.RawMessage(payload):
	case <-ctx.Done():
	}
}

func resolveSSEEndpoint(baseURL, payload string) string {
	raw := strings.TrimSpace(payload)
	if raw == "" {
		return ""
	}

	// Accept raw path/URL, JSON strings, or small endpoint objects.
	if strings.HasPrefix(raw, "{") {
		var parsed map[string]any
		if err := json.Unmarshal([]byte(raw), &parsed); err == nil {
			for _, key := range []string{"url", "endpoint", "message_url"} {
				if value, ok := parsed[key].(string); ok {
					raw = value
					break
				}
			}
		}
	} else if strings.HasPrefix(raw, "\"") {
		var parsed string
		if err := json.Unmarshal([]byte(raw), &parsed); err == nil {
			raw = parsed
		}
	}

	base, err := neturl.Parse(baseURL)
	if err != nil {
		return ""
	}
	ref, err := neturl.Parse(raw)
	if err != nil {
		return ""
	}
	resolved := base.ResolveReference(ref)
	// The server names where Send posts, and Send attaches the configured auth headers. An
	// endpoint on another origin would send those credentials to a host the operator never
	// configured (another site, or 169.254.169.254), so only the server's own origin is accepted.
	if !sameOrigin(base, resolved) {
		return ""
	}
	return strings.TrimSuffix(resolved.String(), "/")
}

// sameOrigin reports whether a and b have the same scheme and host (with port).
func sameOrigin(a, b *neturl.URL) bool {
	return strings.EqualFold(a.Scheme, b.Scheme) && strings.EqualFold(a.Host, b.Host)
}

// sameOriginRedirect keeps an MCP SSE request, and the auth headers on it, on the origin it
// started on. Go drops Authorization on a cross-host redirect but forwards custom headers such
// as X-API-Key, so a redirect to another origin is refused.
func sameOriginRedirect(req *http.Request, via []*http.Request) error {
	if len(via) > 0 && !sameOrigin(via[0].URL, req.URL) {
		return fmt.Errorf("mcp sse: refused redirect from %s to another origin %s", via[0].URL.Host, req.URL.Host)
	}
	if len(via) >= maxSSERedirects {
		return fmt.Errorf("mcp sse: too many redirects")
	}
	return nil
}

// Send posts a JSON-RPC message to the SSE server.
func (t *SSETransport) Send(ctx context.Context, msg json.RawMessage) error {
	if err := t.waitForStream(ctx); err != nil {
		return err
	}

	t.mu.RLock()
	messageURL := t.messageURL
	t.mu.RUnlock()

	parsedURL, err := validateSSEURL(messageURL)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, parsedURL.String(), bytes.NewReader(msg))
	if err != nil {
		return fmt.Errorf("mcp sse: create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	t.applyHeaders(req)

	resp, err := t.postClient.Do(req)
	if err != nil {
		return fmt.Errorf("mcp sse: send: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if _, err := io.Copy(io.Discard, resp.Body); err != nil {
		log.Trace().Err(err).Msg("mcp sse: body drain failed")
	}

	if resp.StatusCode >= 400 {
		return fmt.Errorf("mcp sse: server returned %d", resp.StatusCode)
	}
	return nil
}

// Receive reads the next JSON-RPC message from the SSE stream.
func (t *SSETransport) Receive(ctx context.Context) (json.RawMessage, error) {
	select {
	case msg, ok := <-t.messages:
		if !ok {
			return nil, fmt.Errorf("mcp sse: connection closed")
		}
		return msg, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// Close shuts down the SSE connection.
func (t *SSETransport) Close() error {
	t.cancel()
	<-t.done
	return nil
}

func (t *SSETransport) MessageURL() string {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.messageURL
}

func (t *SSETransport) applyHeaders(req *http.Request) {
	for key, value := range t.headers {
		req.Header.Set(key, value)
	}
}

func (t *SSETransport) waitForStream(ctx context.Context) error {
	select {
	case <-t.streamReady:
		return nil
	case <-time.After(100 * time.Millisecond):
		// Do not block indefinitely if the stream is slow to establish. The
		// current messageURL will still be used, and endpoint discovery may
		// update it before later calls.
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (t *SSETransport) markStreamReady() {
	t.streamReadyOnce.Do(func() {
		close(t.streamReady)
	})
}

// ConnectSSEWithConfig connects to an MCP server via the runtime SSE config
// contract.
func ConnectSSEWithConfig(ctx context.Context, cfg McpServerConfig) (*Connection, error) {
	transport, err := NewSSETransportWithConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}

	conn := newConnection(cfg.Name, transport)

	if err := conn.initialize(ctx); err != nil {
		_ = transport.Close()
		return nil, fmt.Errorf("mcp sse: initialize failed: %w", err)
	}

	if err := conn.listTools(ctx); err != nil {
		_ = transport.Close()
		return nil, fmt.Errorf("mcp sse: list tools failed: %w", err)
	}

	return conn, nil
}

// ValidateSSETarget produces a structured validation artifact for a configured
// named SSE target.
func ValidateSSETarget(ctx context.Context, cfg McpServerConfig) SSEValidationEvidence {
	evidence := SSEValidationEvidence{
		Name:           cfg.Name,
		URL:            cfg.URL,
		AuthConfigured: len(cfg.Headers) > 0 || strings.TrimSpace(cfg.AuthTokenEnv) != "",
	}
	if cfg.Transport != "" && cfg.Transport != "sse" {
		evidence.FatalError = fmt.Sprintf("mcp: server %q is not configured for SSE transport", cfg.Name)
		return evidence
	}
	conn, err := ConnectSSEWithConfig(ctx, cfg)
	if err != nil {
		evidence.FatalError = err.Error()
		return evidence
	}
	defer func() { _ = conn.Close() }()

	evidence.InitializeOK = true
	evidence.ToolListOK = true
	evidence.ServerName = conn.ServerName
	evidence.ServerVersion = conn.ServerVersion
	evidence.ToolCount = len(conn.Tools)
	if transport, ok := conn.transport.(*SSETransport); ok {
		evidence.ResolvedPostURL = transport.MessageURL()
	}
	if len(conn.Tools) == 0 {
		return evidence
	}

	firstTool := conn.Tools[0].Name
	evidence.FirstTool = firstTool
	evidence.ToolCall.Tool = firstTool
	evidence.ToolCall.Attempted = true

	callCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	result, err := conn.CallTool(callCtx, firstTool, nil)
	if err != nil {
		evidence.ToolCall.Error = err.Error()
		evidence.ToolCall.Interpretable = strings.TrimSpace(err.Error()) != ""
		return evidence
	}
	evidence.ToolCall.Interpretable = true
	evidence.ToolCall.ContentPreview = truncateEvidencePreview(result.Content)
	return evidence
}

func truncateEvidencePreview(s string) string {
	s = strings.TrimSpace(s)
	if len(s) <= 240 {
		return s
	}
	return textutil.TruncateBytes(s, 240) + "..."
}

// originOf is the scheme and host of an MCP server URL, for logs: the userinfo, path and query
// of a configured URL can carry a token.
func originOf(raw string) string {
	u, err := neturl.Parse(raw)
	if err != nil || u.Host == "" {
		return "(unparsed url)"
	}
	return u.Scheme + "://" + u.Host
}

// withoutURL drops the request URL that net/http puts in its errors (*url.Error), for the same
// reason as originOf.
func withoutURL(err error) error {
	var ue *neturl.Error
	if errors.As(err, &ue) {
		return ue.Err
	}
	return err
}
