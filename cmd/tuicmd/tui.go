package tuicmd

import (
	"roboticus/cmd/internal/cmdutil"

	"github.com/spf13/cobra"
)

var tuiCmd = &cobra.Command{
	Use:   "tui",
	Short: "Launch interactive terminal interface",
	RunE: func(cmd *cobra.Command, args []string) error {
		return cmdutil.NonRESTControlUnavailable("TUI")
	},
}
