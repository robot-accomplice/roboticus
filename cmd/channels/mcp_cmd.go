package channels

import (
	"fmt"
	"roboticus/cmd/internal/cmdutil"

	"github.com/spf13/cobra"
)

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
		for _, server := range cfg.MCP.Servers {
			fmt.Printf("  %-20s  enabled=%-5t  transport=%s\n",
				server.Name, server.Enabled, server.Transport)
		}
		return nil
	},
}

var mcpConnectCmd = &cobra.Command{
	Use:   "connect [name]",
	Short: "Connect to an MCP server by name (runtime-only, does not persist across restarts)",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		return cmdutil.NonRESTControlUnavailable("MCP connect")
	},
}

var mcpDisconnectCmd = &cobra.Command{
	Use:   "disconnect [name]",
	Short: "Disconnect from an MCP server (runtime-only, does not persist across restarts)",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		return cmdutil.NonRESTControlUnavailable("MCP disconnect")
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
		name := args[0]
		fmt.Printf("Testing MCP server %q...\n", name)
		return cmdutil.NonRESTControlUnavailable("MCP test")
	},
}

var mcpValidateSSECmd = &cobra.Command{
	Use:   "validate-sse <NAME>",
	Short: "Run the named-target SSE validation harness for a configured MCP server",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		name := args[0]
		fmt.Printf("Validating SSE MCP server %q...\n", name)
		return cmdutil.NonRESTControlUnavailable("MCP SSE validation")
	},
}

func init() {
	mcpCmd.AddCommand(mcpListCmd, mcpConnectCmd, mcpDisconnectCmd, mcpShowCmd, mcpTestCmd, mcpValidateSSECmd)
}
