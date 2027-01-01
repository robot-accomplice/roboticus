package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"roboticus/internal/core"
	"roboticus/internal/mcp"
)

// mcpStatusProvider is the narrow seam McpStatusTool needs from the MCP connection
// manager: the live per-server connection status. *mcp.ConnectionManager satisfies it;
// keeping it an interface makes the tool unit-testable without a running manager.
type mcpStatusProvider interface {
	Statuses() []mcp.ServerStatus
}

// McpStatusTool is a READ-ONLY agent tool reporting which configured MCP servers are
// connected and which still need authorizing. RegisterMCPTools bridges only ALREADY-
// connected servers, so without this the assistant cannot see a configured-but-
// unauthorized server and can't tell the operator to run `roboticus mcp auth <name>`.
// Configured set comes from cfg.MCP.Servers (snapshot); live state from the manager.
type McpStatusTool struct {
	servers  []core.MCPServerEntry
	provider mcpStatusProvider
}

// NewMcpStatusTool builds the tool from the configured server list and a live-status
// provider (the MCP connection manager). A nil provider degrades to "configured but
// connection state unknown" rather than failing.
func NewMcpStatusTool(servers []core.MCPServerEntry, provider mcpStatusProvider) *McpStatusTool {
	return &McpStatusTool{servers: servers, provider: provider}
}

func (t *McpStatusTool) Name() string { return "mcp_status" }

func (t *McpStatusTool) Description() string {
	return "Report which configured MCP servers are connected and which need authorizing. " +
		"Read-only: use it to tell the operator when a server needs `roboticus mcp auth <name>` " +
		"before its tools become available (you otherwise only see already-connected servers). " +
		"Takes no arguments."
}

func (t *McpStatusTool) Risk() RiskLevel { return RiskSafe }

func (t *McpStatusTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{}}`)
}

func (t *McpStatusTool) Execute(_ context.Context, _ string, _ *Context) (*Result, error) {
	if len(t.servers) == 0 {
		return &Result{Output: "No MCP servers are configured.", Source: "builtin"}, nil
	}

	live := map[string]mcp.ServerStatus{}
	if t.provider != nil {
		for _, s := range t.provider.Statuses() {
			live[s.Name] = s
		}
	}

	servers := append([]core.MCPServerEntry(nil), t.servers...)
	sort.Slice(servers, func(i, j int) bool { return servers[i].Name < servers[j].Name })

	var b strings.Builder
	var needAuth []string
	// A server error string can come from the remote server, so its text marks the result (KOP-311).
	quotesServerError := false
	fmt.Fprintf(&b, "Configured MCP servers (%d):\n", len(servers))
	for _, s := range servers {
		st, known := live[s.Name]
		switch {
		case known && st.Connected:
			fmt.Fprintf(&b, "- %s: connected (%d tools", s.Name, st.ToolCount)
			if st.ProtocolVersion != "" {
				fmt.Fprintf(&b, ", protocol %s", st.ProtocolVersion)
			}
			if st.ReconnectCount > 0 {
				fmt.Fprintf(&b, ", reconnects=%d", st.ReconnectCount)
			}
			if st.LastError != "" {
				fmt.Fprintf(&b, ", last_error=%s", st.LastError)
				quotesServerError = true
			}
			b.WriteString(")\n")
		case !s.Enabled:
			fmt.Fprintf(&b, "- %s: disabled in config\n", s.Name)
		case s.OAuth:
			fmt.Fprintf(&b, "- %s: NOT connected (OAuth server needs authorization); run `roboticus mcp auth %s`", s.Name, s.Name)
			if known && st.Error != "" {
				fmt.Fprintf(&b, " (last error: %s)", st.Error)
				quotesServerError = true
			}
			b.WriteByte('\n')
			needAuth = append(needAuth, s.Name)
		case known && st.Error != "":
			fmt.Fprintf(&b, "- %s: NOT connected (error: %s)\n", s.Name, st.Error)
			quotesServerError = true
		default:
			fmt.Fprintf(&b, "- %s: configured, not connected\n", s.Name)
		}
	}
	if len(needAuth) > 0 {
		fmt.Fprintf(&b, "\nNeeds authorization: %s; tell the operator to run `roboticus mcp auth <name>` for each.", strings.Join(needAuth, ", "))
	}
	return &Result{Output: strings.TrimRight(b.String(), "\n"), Source: "builtin", OutsideAuthor: quotesServerError}, nil
}
