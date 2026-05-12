package mcpstate

import (
	"context"
	"errors"
	"fmt"

	"roboticus/internal/core"
	"roboticus/internal/mcp"
)

var (
	ErrMCPUnavailable = errors.New("mcp runtime unavailable")
	ErrServerNotFound = errors.New("mcp server not found")
	ErrNotConnected   = errors.New("mcp server not connected")
)

type ToolSurface interface {
	SyncMCPToolSurface(context.Context, *mcp.ConnectionManager)
}

// ReadServers returns configured MCP servers enriched with live connection
// state. It is shared by REST and websocket surfaces.
func ReadServers(cfg *core.Config, mgr *mcp.ConnectionManager) map[string]any {
	statuses := statusMap(mgr)
	servers := []map[string]any{}
	if cfg != nil {
		servers = make([]map[string]any, 0, len(cfg.MCP.Servers))
		for _, server := range cfg.MCP.Servers {
			entry := map[string]any{
				"name":       server.Name,
				"transport":  server.Transport,
				"command":    server.Command,
				"args":       server.Args,
				"url":        server.URL,
				"enabled":    server.Enabled,
				"connected":  false,
				"tool_count": 0,
			}
			if status, ok := statuses[server.Name]; ok {
				entry["connected"] = status.Connected
				entry["tool_count"] = status.ToolCount
				entry["server_name"] = status.ServerName
				entry["server_version"] = status.ServerVersion
			}
			servers = append(servers, entry)
		}
	}
	return map[string]any{"servers": servers}
}

// ReadRuntime summarizes configured and active MCP runtime state.
func ReadRuntime(cfg *core.Config, mgr *mcp.ConnectionManager) map[string]any {
	statuses := statusMap(mgr)
	configured := 0
	enabled := 0
	if cfg != nil {
		for _, server := range cfg.MCP.Servers {
			configured++
			if server.Enabled {
				enabled++
			}
		}
	}
	connected := 0
	for _, status := range statuses {
		if status.Connected {
			connected++
		}
	}
	return map[string]any{
		"configured_servers": configured,
		"enabled_servers":    enabled,
		"connected_servers":  connected,
		"clients":            statuses,
	}
}

func TestServer(ctx context.Context, cfg *core.Config, name string) (map[string]any, error) {
	server, ok := findServerConfig(cfg, name)
	if !ok {
		return nil, ErrServerNotFound
	}
	status, err := testServer(ctx, server)
	if err != nil {
		return map[string]any{
			"ok":        false,
			"name":      server.Name,
			"transport": server.Transport,
			"error":     err.Error(),
		}, nil
	}
	return map[string]any{
		"ok":             true,
		"name":           server.Name,
		"transport":      server.Transport,
		"tool_count":     status.ToolCount,
		"server_name":    status.ServerName,
		"server_version": status.ServerVersion,
	}, nil
}

func RefreshTools(ctx context.Context, mgr *mcp.ConnectionManager, surface ToolSurface, name string) (map[string]any, error) {
	if mgr == nil {
		return nil, ErrMCPUnavailable
	}
	if _, ok := mgr.Connection(name); !ok {
		return nil, fmt.Errorf("%w: %s", ErrNotConnected, name)
	}
	tools, err := mgr.RefreshTools(ctx, name)
	if err != nil {
		return nil, fmt.Errorf("tool discovery failed: %w", err)
	}
	syncToolSurface(ctx, surface, mgr)
	toolRows := make([]map[string]any, 0, len(tools))
	for _, t := range tools {
		toolRows = append(toolRows, map[string]any{
			"name":        t.Name,
			"description": t.Description,
		})
	}
	return map[string]any{
		"name":       name,
		"tools":      toolRows,
		"tool_count": len(toolRows),
	}, nil
}

func statusMap(mgr *mcp.ConnectionManager) map[string]mcp.ServerStatus {
	if mgr == nil {
		return map[string]mcp.ServerStatus{}
	}
	statuses := mgr.Statuses()
	out := make(map[string]mcp.ServerStatus, len(statuses))
	for _, status := range statuses {
		out[status.Name] = status
	}
	return out
}

func findServerConfig(cfg *core.Config, name string) (mcp.McpServerConfig, bool) {
	if cfg == nil {
		return mcp.McpServerConfig{}, false
	}
	for _, server := range cfg.MCP.Servers {
		if server.Name == name {
			return mcp.ConfigFromCoreEntry(server), true
		}
	}
	return mcp.McpServerConfig{}, false
}

func testServer(ctx context.Context, cfg mcp.McpServerConfig) (mcp.ServerStatus, error) {
	switch cfg.Transport {
	case "stdio":
		conn, err := mcp.ConnectStdio(ctx, cfg.Name, cfg.Command, cfg.Args, cfg.Env)
		if err != nil {
			return mcp.ServerStatus{}, err
		}
		defer func() { _ = conn.Close() }()
		return mcp.ServerStatus{
			Name:          cfg.Name,
			Connected:     true,
			ToolCount:     len(conn.Tools),
			ServerName:    conn.ServerName,
			ServerVersion: conn.ServerVersion,
		}, nil
	case "sse":
		if cfg.URL == "" {
			return mcp.ServerStatus{}, fmt.Errorf("mcp: SSE transport requires a URL")
		}
		conn, err := mcp.ConnectSSEWithConfig(ctx, cfg)
		if err != nil {
			return mcp.ServerStatus{}, err
		}
		defer func() { _ = conn.Close() }()
		return mcp.ServerStatus{
			Name:          cfg.Name,
			Connected:     true,
			ToolCount:     len(conn.Tools),
			ServerName:    conn.ServerName,
			ServerVersion: conn.ServerVersion,
		}, nil
	default:
		return mcp.ServerStatus{}, fmt.Errorf("mcp: unsupported transport %q", cfg.Transport)
	}
}

func syncToolSurface(ctx context.Context, surface ToolSurface, mgr *mcp.ConnectionManager) {
	if surface == nil || mgr == nil {
		return
	}
	surface.SyncMCPToolSurface(ctx, mgr)
}
