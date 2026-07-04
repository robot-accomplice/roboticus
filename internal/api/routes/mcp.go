package routes

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"roboticus/internal/core"
	"roboticus/internal/mcp"
	"roboticus/internal/mcpstate"
)

type MCPToolSurface interface {
	SyncMCPToolSurface(context.Context, *mcp.ConnectionManager)
}

// ListMCPConnections returns all MCP server connection statuses.
func ListMCPConnections(mgr *mcp.ConnectionManager) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if mgr == nil {
			writeJSON(w, http.StatusOK, map[string]any{"connections": []any{}})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"connections": mgr.Statuses()})
	}
}

// ListMCPTools returns all tools from all connected MCP servers.
func ListMCPTools(mgr *mcp.ConnectionManager) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if mgr == nil {
			writeJSON(w, http.StatusOK, map[string]any{"tools": []any{}})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"tools": mgr.AllTools()})
	}
}

// ConnectMCPServer connects to an MCP server by config.
func ConnectMCPServer(mgr *mcp.ConnectionManager, surface MCPToolSurface) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if mgr == nil {
			writeError(w, http.StatusServiceUnavailable, "MCP not configured")
			return
		}
		var cfg mcp.McpServerConfig
		if err := json.NewDecoder(r.Body).Decode(&cfg); err != nil {
			writeError(w, http.StatusBadRequest, "invalid JSON")
			return
		}
		// Validate required fields up front so a missing/invalid request is a clear 400
		// (client error), not a generic 500. After this, the config is structurally
		// sound, so any Connect failure is an upstream/transport problem (502).
		if strings.TrimSpace(cfg.Name) == "" {
			writeError(w, http.StatusBadRequest, "name is required")
			return
		}
		switch cfg.Transport {
		case "stdio":
			if strings.TrimSpace(cfg.Command) == "" {
				writeError(w, http.StatusBadRequest, "command is required for stdio transport")
				return
			}
		case "sse":
			if strings.TrimSpace(cfg.URL) == "" {
				writeError(w, http.StatusBadRequest, "url is required for sse transport")
				return
			}
		default:
			writeError(w, http.StatusBadRequest, `transport must be "stdio" or "sse"`)
			return
		}
		if err := mgr.Connect(r.Context(), cfg); err != nil {
			writeError(w, http.StatusBadGateway, err.Error())
			return
		}
		syncMCPToolSurface(r.Context(), surface, mgr)
		writeJSON(w, http.StatusOK, map[string]string{"status": "connected"})
	}
}

// DisconnectMCPServer disconnects an MCP server by name.
func DisconnectMCPServer(mgr *mcp.ConnectionManager, surface MCPToolSurface) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if mgr == nil {
			writeError(w, http.StatusServiceUnavailable, "MCP not configured")
			return
		}
		name := chi.URLParam(r, "name")
		if err := mgr.Disconnect(name); err != nil {
			writeError(w, http.StatusNotFound, err.Error())
			return
		}
		syncMCPToolSurface(r.Context(), surface, mgr)
		writeJSON(w, http.StatusOK, map[string]string{"status": "disconnected"})
	}
}

// DiscoverMCPTools triggers tool discovery on a connected MCP client by name.
func DiscoverMCPTools(mgr *mcp.ConnectionManager, surface MCPToolSurface) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		result, err := mcpstate.RefreshTools(r.Context(), mgr, surface, chi.URLParam(r, "name"))
		if errors.Is(err, mcpstate.ErrMCPUnavailable) {
			writeError(w, http.StatusServiceUnavailable, "MCP not configured")
			return
		}
		if errors.Is(err, mcpstate.ErrNotConnected) {
			writeError(w, http.StatusNotFound, err.Error())
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, result)
	}
}

// DisconnectMCPClient disconnects a specific MCP client by name (runtime path).
func DisconnectMCPClient(mgr *mcp.ConnectionManager, surface MCPToolSurface) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if mgr == nil {
			writeError(w, http.StatusServiceUnavailable, "MCP not configured")
			return
		}
		name := chi.URLParam(r, "name")
		if err := mgr.Disconnect(name); err != nil {
			writeError(w, http.StatusNotFound, err.Error())
			return
		}
		syncMCPToolSurface(r.Context(), surface, mgr)
		writeJSON(w, http.StatusOK, map[string]string{"status": "disconnected", "name": name})
	}
}

// GetMCPRuntime summarizes configured and active MCP runtime state.
func GetMCPRuntime(cfg *core.Config, mgr *mcp.ConnectionManager) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, mcpstate.ReadRuntime(cfg, mgr))
	}
}

// ListMCPServers returns configured MCP servers enriched with live connection state.
func ListMCPServers(cfg *core.Config, mgr *mcp.ConnectionManager) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, mcpstate.ReadServers(cfg, mgr))
	}
}

// GetMCPServer returns details for a configured MCP server.
func GetMCPServer(cfg *core.Config, mgr *mcp.ConnectionManager) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		name := chi.URLParam(r, "name")
		server, ok := findMCPServerConfig(cfg, name)
		if !ok {
			writeError(w, http.StatusNotFound, "MCP server not found")
			return
		}
		statuses := mcpStatusMap(mgr)
		body := map[string]any{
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
			body["connected"] = status.Connected
			body["tool_count"] = status.ToolCount
			body["server_name"] = status.ServerName
			body["server_version"] = status.ServerVersion
			if status.Error != "" {
				body["error"] = status.Error
			}
		}
		if mgr != nil && body["connected"] == true {
			tools := toolsForConnection(mgr, server.Name)
			if len(tools) > 0 {
				body["tools"] = tools
			}
		}
		writeJSON(w, http.StatusOK, body)
	}
}

// TestMCPServer performs a live connectivity test against a configured MCP server.
func TestMCPServer(cfg *core.Config) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		result, err := mcpstate.TestServer(r.Context(), cfg, chi.URLParam(r, "name"))
		if errors.Is(err, mcpstate.ErrServerNotFound) {
			writeError(w, http.StatusNotFound, "MCP server not found")
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, result)
	}
}

// ValidateSSEMCPServer runs the authoritative named-target SSE validation
// harness for a configured SSE MCP server.
func ValidateSSEMCPServer(cfg *core.Config) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		name := chi.URLParam(r, "name")
		server, ok := findMCPServerConfig(cfg, name)
		if !ok {
			writeError(w, http.StatusNotFound, "MCP server not found")
			return
		}
		if server.Transport != "sse" {
			writeError(w, http.StatusBadRequest, "MCP server is not configured for SSE transport")
			return
		}
		evidence := mcp.ValidateSSETarget(r.Context(), server)
		okResult := evidence.InitializeOK && evidence.ToolListOK &&
			(evidence.ToolCount == 0 || evidence.ToolCall.Interpretable)
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":       okResult,
			"evidence": evidence,
		})
	}
}

func findMCPServerConfig(cfg *core.Config, name string) (mcp.McpServerConfig, bool) {
	for _, server := range cfg.MCP.Servers {
		if server.Name == name {
			return mcp.ConfigFromCoreEntry(server), true
		}
	}
	return mcp.McpServerConfig{}, false
}

func mcpStatusMap(mgr *mcp.ConnectionManager) map[string]mcp.ServerStatus {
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

func toolsForConnection(mgr *mcp.ConnectionManager, name string) []mcp.ToolDescriptor {
	if mgr == nil {
		return nil
	}
	conn, ok := mgr.Connection(name)
	if !ok {
		return nil
	}
	return conn.Tools
}

func syncMCPToolSurface(ctx context.Context, surface MCPToolSurface, mgr *mcp.ConnectionManager) {
	if surface == nil || mgr == nil {
		return
	}
	surface.SyncMCPToolSurface(ctx, mgr)
}
