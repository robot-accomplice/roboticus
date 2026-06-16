package admin

import (
	"github.com/spf13/cobra"
)

// serviceCmd is the canonical name for service/daemon control. The control
// subcommands live in servicecontrol.go and are shared with the `daemon` alias.
var serviceCmd = &cobra.Command{
	Use:   "service",
	Short: "Manage the roboticus service",
	Long: `Install, uninstall, start, stop, restart, or check status of the
roboticus service.

  Linux:   integrates with systemd (creates roboticus.service)
  macOS:   integrates with launchd as a per-user LaunchAgent by default
  Windows: integrates with Service Control Manager`,
}

func init() {
	serviceCmd.AddCommand(serviceControlSubcommands()...)
}
