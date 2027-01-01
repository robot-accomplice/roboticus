package tools

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/rs/zerolog/log"

	"roboticus/internal/mcp"
)

// mcpToolCaller is the narrow seam McpBridgeTool needs from the MCP connection
// manager: dispatch a tool call to a named server tool. *mcp.ConnectionManager
// satisfies it; keeping it an interface makes the bridge unit-testable.
type mcpToolCaller interface {
	CallTool(ctx context.Context, serverName, toolName string, input []byte) (*mcp.ToolCallResult, error)
}

// McpBridgeTool wraps an MCP server's tool as a local Tool interface
// so it appears in the agent's ToolRegistry alongside builtins.
type McpBridgeTool struct {
	name        string // namespaced registry/display name: mcp__server__tool
	toolName    string // raw tool name as the MCP server knows it (used for CallTool)
	description string
	schema      json.RawMessage
	risk        RiskLevel
	serverName  string
	manager     mcpToolCaller
	// parallelSafe is the server operator's declaration that its tools may run concurrently.
	parallelSafe bool
}

// Name returns the namespaced tool name (mcp__server__toolname) — the registry
// key and the name surfaced to the model.
func (t *McpBridgeTool) Name() string { return t.name }

// ParallelSafe reports the per-server parallel_tool_calls setting; off unless the operator enabled it.
func (t *McpBridgeTool) ParallelSafe() bool { return t.parallelSafe }

// Description returns the tool's description from the MCP server.
func (t *McpBridgeTool) Description() string { return t.description }

// Risk returns the risk level (default: RiskCaution for external tools).
func (t *McpBridgeTool) Risk() RiskLevel { return t.risk }

// ParameterSchema returns the JSON schema for the tool's input parameters.
func (t *McpBridgeTool) ParameterSchema() json.RawMessage { return t.schema }

// serverToolName returns the raw tool name the MCP server knows (the namespaced
// registry name is model/registry-facing only). Falls back to the registry name
// for legacy bridges constructed without a separate raw name.
func (t *McpBridgeTool) serverToolName() string {
	if t.toolName != "" {
		return t.toolName
	}
	return t.name
}

// Execute delegates the tool call to the MCP connection manager using the RAW
// tool name the server knows (not the namespaced registry name).
func (t *McpBridgeTool) Execute(ctx context.Context, params string, _ *Context) (*Result, error) {
	result, err := t.manager.CallTool(ctx, t.serverName, t.serverToolName(), []byte(params))
	if err != nil {
		return nil, fmt.Errorf("mcp tool %s: %w", t.name, err)
	}

	if result.IsError {
		return &Result{
			Output: result.Content,
			Source: "mcp:" + t.serverName,
		}, fmt.Errorf("mcp tool %s returned error: %s", t.name, result.Content)
	}

	return &Result{
		Output: result.Content,
		Source: "mcp:" + t.serverName,
	}, nil
}

// mcpToolRisk derives the tool's RiskLevel. External MCP servers default to RiskCaution;
// readOnlyHint and destructiveHint adjust the risk ONLY when the server is marked trusted
// in config (KOP-315).
func mcpToolRisk(trusted bool, td mcp.ToolDescriptor) RiskLevel {
	if !trusted {
		return RiskCaution
	}
	if td.DestructiveHint != nil && *td.DestructiveHint {
		return RiskDangerous
	}
	if td.ReadOnlyHint != nil && *td.ReadOnlyHint {
		return RiskSafe
	}
	return RiskCaution
}

// RegisterMCPTools iterates all connected MCP servers and registers each
// discovered tool as an McpBridgeTool in the agent's tool registry.
// Returns the number of tools registered.
func RegisterMCPTools(registry *Registry, manager *mcp.ConnectionManager) int {
	if manager == nil {
		return 0
	}

	registered := 0
	for _, status := range manager.Statuses() {
		if !status.Connected {
			continue
		}

		conn, ok := manager.Connection(status.Name)
		if !ok {
			continue
		}

		for _, td := range conn.Tools {
			bridge := &McpBridgeTool{
				name:         MCPToolName(status.Name, td.Name),
				toolName:     td.Name,
				description:  td.Description,
				schema:       td.InputSchema,
				risk:         mcpToolRisk(conn.Trusted, td),
				serverName:   status.Name,
				manager:      manager,
				parallelSafe: conn.ParallelToolCalls,
			}
			registry.Register(bridge)
			registered++

			log.Debug().
				Str("tool", bridge.name).
				Str("raw_tool", td.Name).
				Str("server", status.Name).
				Msg("registered MCP tool in agent registry")
		}
	}

	return registered
}

// SyncMCPTools refreshes MCP-backed bridge tools from the live connection
// manager. Builtin/plugin tools keep precedence on name conflicts; colliding
// MCP tools are skipped. Disconnected servers and removed tools are pruned from
// the registry so the live tool surface matches runtime truth.
func SyncMCPTools(registry *Registry, manager *mcp.ConnectionManager) int {
	if registry == nil || manager == nil {
		return 0
	}

	registered := 0
	activeToolNames := make(map[string]bool)
	activeServers := make(map[string]bool)

	for _, status := range manager.Statuses() {
		if !status.Connected {
			continue
		}
		activeServers[status.Name] = true

		conn, ok := manager.Connection(status.Name)
		if !ok {
			continue
		}

		for _, td := range conn.Tools {
			nsName := MCPToolName(status.Name, td.Name)
			activeToolNames[nsName] = true
			if existing := registry.Get(nsName); existing != nil {
				if bridge, ok := existing.(*McpBridgeTool); !ok {
					log.Warn().Str("tool", nsName).Str("server", status.Name).
						Msg("skipping MCP tool registration due to existing non-MCP tool")
					continue
				} else if bridge.serverName != status.Name {
					log.Warn().Str("tool", nsName).Str("server", status.Name).
						Str("existing_server", bridge.serverName).
						Msg("skipping MCP tool registration due to existing MCP tool from another server")
					continue
				}
			}

			registry.Register(&McpBridgeTool{
				name:         nsName,
				toolName:     td.Name,
				description:  td.Description,
				schema:       td.InputSchema,
				risk:         mcpToolRisk(conn.Trusted, td),
				serverName:   status.Name,
				manager:      manager,
				parallelSafe: conn.ParallelToolCalls,
			})
			registered++
		}
	}

	for _, toolName := range registry.Names() {
		existing := registry.Get(toolName)
		bridge, ok := existing.(*McpBridgeTool)
		if !ok {
			continue
		}
		if !activeServers[bridge.serverName] || !activeToolNames[toolName] {
			registry.Unregister(toolName)
		}
	}

	return registered
}
