package channels

import (
	"fmt"
	"strings"

	"roboticus/cmd/internal/cmdutil"
	"roboticus/internal/core"
	"roboticus/internal/keystore"
	"roboticus/internal/mcp"

	"github.com/spf13/cobra"
)

var mcpAuthCmd = &cobra.Command{
	Use:   "auth <NAME>",
	Short: "Authorize an MCP server via OAuth (opens a browser authorize page, no token to paste)",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		name := args[0]
		cfg, err := cmdutil.LoadConfig()
		if err != nil {
			return err
		}
		idx := -1
		for i := range cfg.MCP.Servers {
			if strings.EqualFold(cfg.MCP.Servers[i].Name, name) {
				idx = i
				break
			}
		}
		if idx < 0 {
			return fmt.Errorf("no MCP server named %q; add it under [[mcp.servers]] first", name)
		}
		ks, err := keystore.OpenKeystoreMachineForConfig(&cfg)
		if err != nil {
			return fmt.Errorf("open keystore: %w", err)
		}
		cmdutil.PrintSection("MCP · authorize " + name)
		updated, err := mcp.AuthorizeMCPServer(cmd.Context(), cfg.MCP.Servers[idx], ks)
		if err != nil {
			return fmt.Errorf("authorize %q: %w", name, err)
		}
		cfg.MCP.Servers[idx] = updated
		content, err := core.MarshalTOML(&cfg)
		if err != nil {
			return err
		}
		if _, err := core.WriteConfigRawWithOptions(content, core.ConfigPatchOptions{}); err != nil {
			return fmt.Errorf("persist config: %w", err)
		}
		cmdutil.PrintOK("authorized: OAuth token stored in the keystore; %s connects with it on next daemon restart", name)
		return nil
	},
}

var mcpCmd = &cobra.Command{
	Use:   "mcp",
	Short: "Manage MCP (Model Context Protocol) servers",
}

var mcpListCmd = &cobra.Command{
	Use:   "list",
	Short: "List configured MCP servers",
	RunE: func(cmd *cobra.Command, args []string) error {
		cfg, err := cmdutil.LoadConfig()
		if err != nil {
			return err
		}
		if len(cfg.MCP.Servers) == 0 {
			fmt.Println("No MCP servers configured.")
			return nil
		}
		rows := make([][]string, 0, len(cfg.MCP.Servers))
		for _, server := range cfg.MCP.Servers {
			rows = append(rows, []string{server.Name, fmt.Sprint(server.Enabled), server.Transport})
		}
		cmdutil.OutputTable([]string{"Server", "Enabled", "Transport"}, rows)
		return nil
	},
}

var mcpConnectCmd = &cobra.Command{
	Use:   "connect [name]",
	Short: "Run a local diagnostic connection to an MCP server by name",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		return connectLocalMCP(cmd, args[0])
	},
}

var mcpDisconnectCmd = &cobra.Command{
	Use:   "disconnect [name]",
	Short: "Report local MCP disconnect semantics",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		if _, err := findMCPServer(args[0]); err != nil {
			return err
		}
		cmdutil.PrintJSON(map[string]any{
			"server":   args[0],
			"status":   "no_persistent_cli_connection",
			"evidence": "mcp_cli_local_process",
			"note":     "CLI MCP connections are diagnostic and close when the command exits; daemon MCP lifecycle requires a future non-REST control seam.",
		})
		return nil
	},
}

var mcpShowCmd = &cobra.Command{
	Use:   "show <NAME>",
	Short: "Show tools and details for an MCP server",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		name := args[0]
		cfg, err := cmdutil.LoadConfig()
		if err != nil {
			return err
		}
		for _, server := range cfg.MCP.Servers {
			if server.Name == name {
				cmdutil.PrintJSON(server)
				return nil
			}
		}
		return fmt.Errorf("MCP server %q not found", name)
	},
}

var mcpTestCmd = &cobra.Command{
	Use:   "test <NAME>",
	Short: "Test connectivity to an MCP server",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		return connectLocalMCP(cmd, args[0])
	},
}

var mcpValidateSSECmd = &cobra.Command{
	Use:   "validate-sse <NAME>",
	Short: "Run the named-target SSE validation harness for a configured MCP server",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		server, err := findMCPServer(args[0])
		if err != nil {
			return err
		}
		evidence := mcp.ValidateSSETarget(cmd.Context(), mcp.ConfigFromCoreEntry(server))
		cmdutil.PrintJSON(evidence)
		if evidence.FatalError != "" {
			return fmt.Errorf("%s", evidence.FatalError)
		}
		return nil
	},
}

var mcpProbeCmd = &cobra.Command{
	Use:   "probe <NAME>",
	Short: "Connect to a configured MCP server, list its tools, and exit",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		return probeLocalMCP(cmd, args[0])
	},
}

func init() {
	mcpCmd.AddCommand(mcpListCmd, mcpConnectCmd, mcpDisconnectCmd, mcpShowCmd, mcpTestCmd, mcpProbeCmd, mcpValidateSSECmd, mcpAuthCmd)
}

func connectLocalMCP(cmd *cobra.Command, name string) error {
	server, err := findMCPServer(name)
	if err != nil {
		return err
	}
	cfg, err := cmdutil.LoadConfig()
	if err != nil {
		return err
	}
	manager := mcp.NewConnectionManager(mcp.WithSandbox(cfg.SandboxApplier()), mcp.WithEnvPassthrough(cfg.Sandbox.EnvPassthrough))
	if err := manager.Connect(cmd.Context(), mcp.ConfigFromCoreEntry(server)); err != nil {
		return err
	}
	defer manager.CloseAll()
	statuses := manager.Statuses()
	cmdutil.PrintJSON(map[string]any{
		"server":   name,
		"status":   "connected",
		"evidence": "mcp_cli_local_diagnostic",
		"details":  statuses,
		"note":     "Connection is local to this CLI process and closes when the command exits.",
	})
	return nil
}

func probeLocalMCP(cmd *cobra.Command, name string) error {
	server, err := findMCPServer(name)
	if err != nil {
		return err
	}
	cfg, err := cmdutil.LoadConfig()
	if err != nil {
		return err
	}
	manager := mcp.NewConnectionManager(mcp.WithSandbox(cfg.SandboxApplier()), mcp.WithEnvPassthrough(cfg.Sandbox.EnvPassthrough))
	if err := manager.Connect(cmd.Context(), mcp.ConfigFromCoreEntry(server)); err != nil {
		return err
	}
	defer manager.CloseAll()

	conn, ok := manager.Connection(name)
	if !ok {
		return fmt.Errorf("MCP server %q connected but state unavailable", name)
	}
	toolNames := make([]string, 0, len(conn.Tools))
	for _, td := range conn.Tools {
		toolNames = append(toolNames, td.Name)
	}
	cmdutil.PrintSection("MCP · probe " + name)
	cmdutil.PrintStep("server=%s version=%s protocol=%s tools=%d", conn.ServerName, conn.ServerVersion, conn.ProtocolVersion, len(toolNames))
	for _, tn := range toolNames {
		cmdutil.PrintStep("  - %s", tn)
	}
	return nil
}

func findMCPServer(name string) (core.MCPServerEntry, error) {
	cfg, err := cmdutil.LoadConfig()
	if err != nil {
		return core.MCPServerEntry{}, err
	}
	for _, server := range cfg.MCP.Servers {
		if server.Name == name {
			return server, nil
		}
	}
	return core.MCPServerEntry{}, fmt.Errorf("MCP server %q not found", name)
}
