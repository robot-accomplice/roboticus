package admin

import (
	"roboticus/cmd/internal/cmdutil"

	"github.com/spf13/cobra"
)

var logsCmd = &cobra.Command{
	Use:   "logs",
	Short: "Stream or fetch recent log entries",
	Long:  `Fetch recent log entries without using Roboticus REST loopback. Live daemon log streaming requires a non-REST control seam.`,
	RunE: func(cmd *cobra.Command, args []string) error {
		return cmdutil.NonRESTControlUnavailable("admin logs")
	},
}

func init() {
	logsCmd.Flags().Int("lines", 50, "number of log lines to fetch")
	logsCmd.Flags().String("level", "", "filter by log level (debug, info, warn, error)")
	logsCmd.Flags().Bool("follow", false, "follow log output in real time")
}
