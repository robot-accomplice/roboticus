package mcpstate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os/exec"
	"strings"
	"time"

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

// ReadCatalog fetches configured MCP catalog sources for operator-triggered
// browsing. It is shared by first-party websocket controls and external
// adapters; dashboard code must not fetch catalog URLs directly.
func ReadCatalog(ctx context.Context, cfg *core.Config) map[string]any {
	if ctx == nil {
		ctx = context.Background()
	}
	registries := []string{core.DefaultRegistryURL}
	if cfg != nil {
		registries = cfg.Update.EffectiveRegistries()
	}
	servers := make([]map[string]any, 0)
	statuses := make([]map[string]any, 0, len(registries))
	client := &http.Client{Timeout: 5 * time.Second}
	for _, registry := range registries {
		registry = strings.TrimRight(strings.TrimSpace(registry), "/")
		if registry == "" {
			continue
		}
		rows, status := fetchCatalogRegistry(ctx, client, registry)
		statuses = append(statuses, status)
		servers = append(servers, rows...)
	}
	return map[string]any{
		"servers": servers,
		"status":  statuses,
	}
}

func TestServer(ctx context.Context, cfg *core.Config, name string) (map[string]any, error) {
	server, ok := findServerConfig(cfg, name)
	if !ok {
		return nil, ErrServerNotFound
	}
	status, err := testServer(ctx, server, cfg.Sandbox.EnvPassthrough, cfg.SandboxApplier())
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

type catalogPayload struct {
	Servers []catalogServer `json:"servers"`
}

type catalogServer struct {
	ID          string            `json:"id"`
	Name        string            `json:"name"`
	Description string            `json:"description"`
	Category    string            `json:"category"`
	Transport   string            `json:"transport"`
	Command     string            `json:"command"`
	Args        []string          `json:"args"`
	URL         string            `json:"url"`
	Env         map[string]string `json:"env"`
	SetupNotes  string            `json:"setup_notes"`
}

func fetchCatalogRegistry(ctx context.Context, client *http.Client, registry string) ([]map[string]any, map[string]any) {
	status := map[string]any{
		"registry": registry,
		"state":    "unavailable",
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, registry+"/mcp-servers.json", nil)
	if err != nil {
		status["message"] = "MCP catalog URL is invalid."
		status["error"] = err.Error()
		return nil, status
	}
	resp, err := client.Do(req)
	if err != nil {
		status["message"] = "MCP catalog could not be reached."
		status["error"] = err.Error()
		return nil, status
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		status["message"] = fmt.Sprintf("MCP catalog returned HTTP %d.", resp.StatusCode)
		status["error"] = http.StatusText(resp.StatusCode)
		return nil, status
	}
	var payload catalogPayload
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		status["message"] = "MCP catalog response could not be parsed."
		status["error"] = err.Error()
		return nil, status
	}
	rows := make([]map[string]any, 0, len(payload.Servers))
	label := registryLabel(registry)
	for _, server := range payload.Servers {
		id := strings.TrimSpace(server.ID)
		if id == "" {
			id = strings.TrimSpace(server.Name)
		}
		rows = append(rows, map[string]any{
			"id":              id,
			"name":            server.Name,
			"description":     server.Description,
			"category":        server.Category,
			"transport":       server.Transport,
			"command":         server.Command,
			"args":            server.Args,
			"url":             server.URL,
			"env":             server.Env,
			"setup_notes":     server.SetupNotes,
			"registry":        registry,
			"registry_label":  label,
			"configured_name": id,
		})
	}
	status["state"] = "available"
	status["count"] = len(rows)
	if len(rows) == 0 {
		status["state"] = "empty"
		status["message"] = "MCP catalog is reachable but empty."
	} else {
		status["message"] = "MCP catalog loaded."
	}
	return rows, status
}

func registryLabel(registry string) string {
	label := strings.TrimPrefix(strings.TrimPrefix(registry, "https://"), "http://")
	return strings.TrimSuffix(label, "/registry")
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

func testServer(ctx context.Context, cfg mcp.McpServerConfig, passthrough []string, sandbox func(*exec.Cmd)) (mcp.ServerStatus, error) {
	switch cfg.Transport {
	case "stdio":
		conn, err := mcp.ConnectStdio(ctx, cfg.Name, cfg.Command, cfg.Args, cfg.Env, passthrough, sandbox)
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
