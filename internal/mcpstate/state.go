package mcpstate

import (
	"roboticus/internal/core"
	"roboticus/internal/mcp"
)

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
