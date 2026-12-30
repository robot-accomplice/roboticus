package omni

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// Client speaks the llama-omni-server HTTP + SSE protocol (/v1/stream/*).
type Client struct {
	BaseURL string
	Timeout time.Duration
	HTTP    *http.Client
}

func (c *Client) httpClient() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return http.DefaultClient
}

func (c *Client) timeout() time.Duration {
	if c.Timeout > 0 {
		return c.Timeout
	}
	return 60 * time.Second
}

func (c *Client) url(path string) string {
	return strings.TrimRight(strings.TrimSpace(c.BaseURL), "/") + path
}

// Health checks GET /health on llama-omni-server.
func (c *Client) Health(ctx context.Context) error {
	reqCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, c.url("/health"), nil)
	if err != nil {
		return err
	}
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("omni health HTTP %d", resp.StatusCode)
	}
	return nil
}

// Init initializes the omni model context via POST /v1/stream/omni_init.
func (c *Client) Init(ctx context.Context, req InitRequest) error {
	return c.postJSON(ctx, "/v1/stream/omni_init", req)
}

// Prefill streams an audio/image/text chunk via POST /v1/stream/prefill.
func (c *Client) Prefill(ctx context.Context, req PrefillRequest) error {
	return c.postJSON(ctx, "/v1/stream/prefill", req)
}

// Break cooperatively interrupts in-flight omni audio/decode (barge-in) via POST /v1/stream/break.
func (c *Client) Break(ctx context.Context) error {
	return c.postJSON(ctx, "/v1/stream/break", map[string]any{})
}

// DecodeStream calls POST /v1/stream/decode with stream=true and delivers each SSE
// DecodeEvent to onEvent, returning the assembled text and whether the model chose to listen.
func (c *Client) DecodeStream(ctx context.Context, req DecodeRequest, onEvent func(DecodeEvent)) (string, bool, error) {
	req.Stream = true
	payload, err := json.Marshal(req)
	if err != nil {
		return "", false, fmt.Errorf("marshal decode request: %w", err)
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url("/v1/stream/decode"), bytes.NewReader(payload))
	if err != nil {
		return "", false, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "text/event-stream")

	resp, err := c.httpClient().Do(httpReq)
	if err != nil {
		return "", false, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return "", false, fmt.Errorf("omni decode HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var text strings.Builder
	isListen := false
	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		raw := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if raw == "" || raw == "[DONE]" {
			continue
		}
		var ev DecodeEvent
		if err := json.Unmarshal([]byte(raw), &ev); err != nil {
			continue
		}
		if ev.IsListen {
			isListen = true
		}
		if ev.Content != "" {
			text.WriteString(ev.Content)
		}
		if onEvent != nil {
			onEvent(ev)
		}
	}
	if err := scanner.Err(); err != nil {
		return text.String(), isListen, err
	}
	return text.String(), isListen, nil
}

func (c *Client) postJSON(ctx context.Context, path string, body any) error {
	payload, err := json.Marshal(body)
	if err != nil {
		return err
	}
	reqCtx, cancel := context.WithTimeout(ctx, c.timeout())
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, c.url(path), bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	respBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 8192))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("omni %s HTTP %d: %s", path, resp.StatusCode, strings.TrimSpace(string(respBytes)))
	}
	var envelope struct {
		Error any `json:"error"`
	}
	if json.Unmarshal(respBytes, &envelope) == nil && envelope.Error != nil {
		return fmt.Errorf("omni %s error: %v", path, envelope.Error)
	}
	return nil
}
