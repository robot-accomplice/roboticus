package models

import (
	"roboticus/cmd/internal/cmdutil"

	"github.com/spf13/cobra"
)

var circuitCmd = &cobra.Command{
	Use:   "circuit",
	Short: "Manage circuit breaker state for LLM providers",
}

var circuitStatusCmd = &cobra.Command{
	Use:   "status",
	Short: "Show circuit breaker status for all providers",
	RunE: func(cmd *cobra.Command, args []string) error {
		return cmdutil.NonRESTControlUnavailable("model circuit status")
	},
}

var circuitResetCmd = &cobra.Command{
	Use:   "reset [provider]",
	Short: "Reset the circuit breaker for a provider",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		return cmdutil.NonRESTControlUnavailable("model circuit reset")
	},
}

func init() {
	circuitCmd.AddCommand(circuitStatusCmd, circuitResetCmd)
}
