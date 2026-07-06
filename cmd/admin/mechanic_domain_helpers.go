package admin

import (
	"fmt"

	"roboticus/internal/mechanic"
)

// printMechanicProposal prints one proposed action as an indented line using the
// mechanic CLI theme, reusing the design language rather than hardcoding glyphs.
func printMechanicProposal(a mechanic.Action) {
	theme := mechanicCLITheme()
	fmt.Printf("    %s %s\n",
		theme.CLIError(a.Summary),
		theme.CLIMuted("("+a.Reversal+")"),
	)
}
