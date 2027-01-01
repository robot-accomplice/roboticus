package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"roboticus/internal/core"
	"roboticus/internal/mcp"
)

type mcpTester interface {
	RefreshTools(ctx context.Context, name string) ([]mcp.ToolDescriptor, error)
}

// McpTestTool is a read-only agent tool that actively probes one or all
// configured MCP servers by calling tools/list (RefreshTools) and reporting
// round-trip latency, discovered tool count, or connection errors (KOP-73).
type McpTestTool struct {
	servers []core.MCPServerEntry
	tester  mcpTester
}

// NewMcpTestTool creates a read-only MCP connectivity test tool.
func NewMcpTestTool(servers []core.MCPServerEntry, tester mcpTester) *McpTestTool {
	return &McpTestTool{servers: servers, tester: tester}
}

func (t *McpTestTool) Name() string { return "mcp_test" }

func (t *McpTestTool) Risk() RiskLevel { return RiskSafe }

// ParallelSafe opts this read-only probe into concurrent execution within one model response.
func (t *McpTestTool) ParallelSafe() bool { return true }

func (t *McpTestTool) Description() string {
	return "Actively test live connectivity to one or all configured MCP servers by refreshing their tool list (read-only). Reports latency, discovered tool count, or any error."
}

func (t *McpTestTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"server_name": {
				"type": "string",
				"description": "Optional configured MCP server name to test. Omit to test all enabled servers."
			}
		}
	}`)
}

func (t *McpTestTool) Execute(ctx context.Context, params string, _ *Context) (*Result, error) {
	if len(t.servers) == 0 {
		return &Result{Output: "No MCP servers are configured.", Source: "builtin"}, nil
	}
	if t.tester == nil {
		return &Result{Output: "MCP connection manager is unavailable.", Source: "builtin"}, nil
	}

	var args struct {
		ServerName string `json:"server_name"`
	}
	if strings.TrimSpace(params) != "" {
		if err := json.Unmarshal([]byte(params), &args); err != nil {
			return nil, fmt.Errorf("invalid mcp_test arguments: %w", err)
		}
	}
	target := strings.TrimSpace(args.ServerName)

	var targets []core.MCPServerEntry
	for _, s := range t.servers {
		if target != "" {
			if s.Name == target {
				targets = append(targets, s)
			}
			continue
		}
		if s.Enabled {
			targets = append(targets, s)
		}
	}
	if len(targets) == 0 {
		if target != "" {
			return &Result{Output: fmt.Sprintf("MCP server %q is not configured.", target), Source: "builtin"}, nil
		}
		return &Result{Output: "No enabled MCP servers are configured.", Source: "builtin"}, nil
	}
	sort.Slice(targets, func(i, j int) bool { return targets[i].Name < targets[j].Name })

	var b strings.Builder
	quotesRemoteError := false
	fmt.Fprintf(&b, "MCP connectivity test (%d server(s)):\n", len(targets))
	for _, s := range targets {
		if !s.Enabled {
			fmt.Fprintf(&b, "- %s: disabled in config\n", s.Name)
			continue
		}
		start := time.Now()
		descs, err := t.tester.RefreshTools(ctx, s.Name)
		elapsed := time.Since(start).Milliseconds()
		if err != nil {
			quotesRemoteError = true
			fmt.Fprintf(&b, "- %s: FAIL (%dms): %s\n", s.Name, elapsed, err.Error())
			continue
		}
		fmt.Fprintf(&b, "- %s: OK (%dms, %d tools)\n", s.Name, elapsed, len(descs))
	}

	return &Result{
		Output:        strings.TrimRight(b.String(), "\n"),
		Source:        "builtin",
		OutsideAuthor: quotesRemoteError,
	}, nil
}
