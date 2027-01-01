package admin

import (
	"github.com/spf13/cobra"
)

// daemonCmd is the `daemon` or `service`. Both parents share the control
// subcommands defined in servicecontrol.go; only the parent name and help text
// differ.
var daemonCmd = &cobra.Command{
	Use:   "daemon",
	Short: "Manage the roboticus daemon/service",
}

func init() {
	daemonCmd.AddCommand(serviceControlSubcommands()...)
}
