package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/rs/zerolog/log"
)

const (
	mcpReconnectInitialDelay = 100 * time.Millisecond
	mcpReconnectMaxDelay     = 30 * time.Second
	mcpReconnectMaxAttempts  = 5
	mcpListChangedTimeout    = 10 * time.Second
)

// parseToolCallResult converts an MCP tools/call result into a ToolCallResult,
// preserving non-text blocks (image, resource) as reference notes instead of
// dropping them silently or passing raw binary bytes to the model (KOP-315).
func parseToolCallResult(result json.RawMessage) *ToolCallResult {
	var resp struct {
		Content []struct {
			Type     string `json:"type"`
			Text     string `json:"text"`
			MimeType string `json:"mimeType,omitempty"`
			Data     string `json:"data,omitempty"`
			URI      string `json:"uri,omitempty"`
			Resource *struct {
				URI      string `json:"uri,omitempty"`
				MimeType string `json:"mimeType,omitempty"`
				Text     string `json:"text,omitempty"`
				Blob     string `json:"blob,omitempty"`
			} `json:"resource,omitempty"`
		} `json:"content"`
		IsError bool `json:"isError"`
	}
	if err := json.Unmarshal(result, &resp); err != nil {
		return &ToolCallResult{Content: string(result)}
	}

	var parts []string
	for _, block := range resp.Content {
		switch block.Type {
		case "text":
			parts = append(parts, block.Text)
		case "image":
			mime := block.MimeType
			if mime == "" {
				mime = "application/octet-stream"
			}
			parts = append(parts, fmt.Sprintf("[image content: mime=%s bytes=%d]", mime, len(block.Data)))
		case "resource":
			uri := block.URI
			mime := block.MimeType
			size := len(block.Data)
			if block.Resource != nil {
				if block.Resource.URI != "" {
					uri = block.Resource.URI
				}
				if block.Resource.MimeType != "" {
					mime = block.Resource.MimeType
				}
				if len(block.Resource.Blob) > 0 {
					size = len(block.Resource.Blob)
				} else if len(block.Resource.Text) > 0 {
					size = len(block.Resource.Text)
				}
			}
			if mime == "" {
				mime = "application/octet-stream"
			}
			parts = append(parts, fmt.Sprintf("[resource content: uri=%s mime=%s bytes=%d]", uri, mime, size))
		default:
			if block.Type != "" {
				parts = append(parts, fmt.Sprintf("[%s content block omitted]", block.Type))
			}
		}
	}
	return &ToolCallResult{Content: strings.Join(parts, "\n"), IsError: resp.IsError}
}

func (c *Connection) handleNotification(raw json.RawMessage) {
	var notif struct {
		Method string `json:"method"`
	}
	if err := json.Unmarshal(raw, &notif); err != nil {
		return
	}
	if notif.Method == "notifications/tools/list_changed" && c.onToolsChanged != nil {
		go c.onToolsChanged()
	}
}

// OnToolsChanged registers a callback invoked whenever an MCP server refreshes its
// tool list (via notifications/tools/list_changed or after a reconnect).
func (m *ConnectionManager) OnToolsChanged(fn func(serverName string)) {
	m.mu.Lock()
	m.onToolsChanged = fn
	m.mu.Unlock()
}

func (m *ConnectionManager) notifyToolsChanged(serverName string) {
	m.mu.RLock()
	fn := m.onToolsChanged
	m.mu.RUnlock()
	if fn != nil {
		fn(serverName)
	}
}

func (m *ConnectionManager) handleToolsListChanged(serverName string) {
	ctx, cancel := context.WithTimeout(context.Background(), mcpListChangedTimeout)
	defer cancel()
	if _, err := m.RefreshTools(ctx, serverName); err != nil {
		log.Warn().Err(err).Str("server", serverName).Msg("mcp: tools/list_changed refresh failed")
		return
	}
	log.Info().Str("server", serverName).Msg("mcp: refreshed tools after notifications/tools/list_changed")
	m.notifyToolsChanged(serverName)
}

func (m *ConnectionManager) scheduleReconnect(serverName string, cause error) {
	m.mu.Lock()
	if m.reconnecting[serverName] {
		m.mu.Unlock()
		return
	}
	cfg, ok := m.configs[serverName]
	if !ok {
		m.mu.Unlock()
		return
	}
	m.reconnecting[serverName] = true
	if cause != nil {
		m.lastErrors[serverName] = cause.Error()
	}
	m.mu.Unlock()

	go func() {
		defer func() {
			m.mu.Lock()
			delete(m.reconnecting, serverName)
			m.mu.Unlock()
		}()

		delay := mcpReconnectInitialDelay
		for attempt := 1; attempt <= mcpReconnectMaxAttempts; attempt++ {
			time.Sleep(delay)
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			err := m.reconnectOnce(ctx, cfg)
			cancel()
			if err == nil {
				m.notifyToolsChanged(serverName)
				return
			}
			delay *= 2
			if delay > mcpReconnectMaxDelay {
				delay = mcpReconnectMaxDelay
			}
		}
	}()
}

// reconnectOnce attempts to re-establish a dropped MCP server connection, updating
// ReconnectCount / LastError and emitting a structured mcp_reconnect event.
func (m *ConnectionManager) reconnectOnce(ctx context.Context, cfg McpServerConfig) error {
	err := m.Connect(ctx, cfg)
	m.mu.Lock()
	m.reconnectCounts[cfg.Name]++
	count := m.reconnectCounts[cfg.Name]
	if err != nil {
		m.lastErrors[cfg.Name] = err.Error()
	} else {
		m.lastErrors[cfg.Name] = ""
	}
	m.mu.Unlock()

	ev := log.Info().
		Str("event", "mcp_reconnect").
		Str("server", cfg.Name).
		Int("reconnect_count", count)
	if err != nil {
		ev.Err(err).Str("result", "error").Msg("MCP server reconnect failed")
		return err
	}
	ev.Str("result", "ok").Msg("MCP server reconnected")
	return nil
}
