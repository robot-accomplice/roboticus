package daemoncontrol

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/coder/websocket"

	"roboticus/internal/api"
)

const (
	defaultRequestTimeout = 10 * time.Second
	breakerResetCommand   = "routing.breaker.reset"
	breakerOpenCommand    = "routing.breaker.open"
)

// ErrRefused means a daemon answered and refused the caller (HTTP 401 or 403). The daemon
// is running: a caller must never treat this as "no daemon" and fall back to a local write.
var ErrRefused = errors.New("daemon refused the request (set --api-key or ROBOTICUS_API_KEY to server.api_key)")

// Client talks to a running Roboticus daemon through the non-REST control seam.
type Client struct {
	Endpoint string
	Timeout  time.Duration
	// APIKey is sent as x-api-key. Empty sends no key (loopback-only daemons).
	APIKey string
}

// BreakerStatus reads the running daemon's live breaker snapshot.
func (c Client) BreakerStatus(ctx context.Context) (map[string]any, error) {
	conn, cancel, err := c.dial(ctx)
	if err != nil {
		return nil, err
	}
	defer cancel()
	defer func() { _ = conn.Close(websocket.StatusNormalClosure, "done") }()

	if err := writeJSON(ctx, conn, api.ClientMessage{
		Type:   api.MsgSubscribe,
		Topics: []string{api.TopicBreakers},
	}); err != nil {
		return nil, fmt.Errorf("subscribe breakers: %w", err)
	}
	for {
		var msg api.ServerMessage
		if err := readJSON(ctx, conn, &msg); err != nil {
			return nil, fmt.Errorf("read breaker status: %w", err)
		}
		if msg.Type != api.TopicBreakers+".snapshot" {
			continue
		}
		data, ok := msg.Data.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("breaker snapshot had unexpected shape")
		}
		return data, nil
	}
}

// ResetBreaker resets one provider breaker in the running daemon. Empty provider
// resets all breakers, matching the daemon control handler.
func (c Client) ResetBreaker(ctx context.Context, provider string) (map[string]any, error) {
	conn, cancel, err := c.dial(ctx)
	if err != nil {
		return nil, err
	}
	defer cancel()
	defer func() { _ = conn.Close(websocket.StatusNormalClosure, "done") }()

	requestID := fmt.Sprintf("cli-breaker-reset-%d", time.Now().UnixNano())
	if err := writeJSON(ctx, conn, api.ClientMessage{
		Type: api.MsgControl,
		Data: mustMarshal(api.ControlCommand{
			Command: breakerResetCommand,
			Patch: map[string]any{
				"provider":   strings.TrimSpace(provider),
				"request_id": requestID,
			},
		}),
	}); err != nil {
		return nil, fmt.Errorf("send breaker reset: %w", err)
	}
	for {
		var msg api.ServerMessage
		if err := readJSON(ctx, conn, &msg); err != nil {
			return nil, fmt.Errorf("read breaker reset response: %w", err)
		}
		if msg.Type != "routing.breaker.updated" && msg.Type != "routing.breaker.error" {
			continue
		}
		data, ok := msg.Data.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("breaker reset response had unexpected shape")
		}
		if msg.Type == "routing.breaker.error" {
			return data, fmt.Errorf("%v", data["detail"])
		}
		return data, nil
	}
}

// ForceOpenBreaker quarantines one provider breaker in the running daemon — an
// operator kill-switch to halt a runaway provider loop surgically. It stays open
// until an explicit ResetBreaker. A provider is required.
func (c Client) ForceOpenBreaker(ctx context.Context, provider string) (map[string]any, error) {
	conn, cancel, err := c.dial(ctx)
	if err != nil {
		return nil, err
	}
	defer cancel()
	defer func() { _ = conn.Close(websocket.StatusNormalClosure, "done") }()

	requestID := fmt.Sprintf("cli-breaker-open-%d", time.Now().UnixNano())
	if err := writeJSON(ctx, conn, api.ClientMessage{
		Type: api.MsgControl,
		Data: mustMarshal(api.ControlCommand{
			Command: breakerOpenCommand,
			Patch: map[string]any{
				"provider":   strings.TrimSpace(provider),
				"request_id": requestID,
			},
		}),
	}); err != nil {
		return nil, fmt.Errorf("send breaker open: %w", err)
	}
	for {
		var msg api.ServerMessage
		if err := readJSON(ctx, conn, &msg); err != nil {
			return nil, fmt.Errorf("read breaker open response: %w", err)
		}
		if msg.Type != "routing.breaker.updated" && msg.Type != "routing.breaker.error" {
			continue
		}
		data, ok := msg.Data.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("breaker open response had unexpected shape")
		}
		if msg.Type == "routing.breaker.error" {
			return data, fmt.Errorf("%v", data["detail"])
		}
		return data, nil
	}
}

func (c Client) dial(ctx context.Context) (*websocket.Conn, context.CancelFunc, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	timeout := c.Timeout
	if timeout <= 0 {
		timeout = defaultRequestTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	endpoint, err := WebSocketEndpoint(c.Endpoint)
	if err != nil {
		cancel()
		return nil, nil, err
	}
	var opts websocket.DialOptions
	if c.APIKey != "" {
		opts.HTTPHeader = http.Header{"X-Api-Key": []string{c.APIKey}}
	}
	conn, resp, err := websocket.Dial(ctx, endpoint, &opts)
	if err != nil {
		cancel()
		if resp != nil && (resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden) {
			return nil, nil, fmt.Errorf("connect daemon control %s: HTTP %d: %w", endpoint, resp.StatusCode, ErrRefused)
		}
		return nil, nil, fmt.Errorf("connect daemon control %s: %w", endpoint, err)
	}
	return conn, cancel, nil
}

// WebSocketEndpoint normalizes a daemon base URL into the control websocket URL.
func WebSocketEndpoint(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", fmt.Errorf("daemon control URL is empty")
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("parse daemon control URL: %w", err)
	}
	switch parsed.Scheme {
	case "http":
		parsed.Scheme = "ws"
	case "https":
		parsed.Scheme = "wss"
	case "ws", "wss":
	default:
		return "", fmt.Errorf("unsupported daemon control URL scheme %q", parsed.Scheme)
	}
	if parsed.Path == "" || parsed.Path == "/" {
		parsed.Path = "/ws"
	}
	return parsed.String(), nil
}

func writeJSON(ctx context.Context, conn *websocket.Conn, value any) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return conn.Write(ctx, websocket.MessageText, raw)
}

func readJSON(ctx context.Context, conn *websocket.Conn, target any) error {
	_, raw, err := conn.Read(ctx)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, target)
}

func mustMarshal(value any) json.RawMessage {
	raw, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	return raw
}
