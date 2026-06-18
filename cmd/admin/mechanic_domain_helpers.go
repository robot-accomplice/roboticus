package admin

import (
	"fmt"

	"roboticus/internal/mechanic"
)

// domainProposed extracts the propose-mode actions for a named domain from a
// mechanic report. Shared by the plugins-skills and security CLI surfaces.
func domainProposed(rep mechanic.MechanicReport, domain string) []mechanic.Action {
	for _, d := range rep.Domains {
		if d.Domain == domain {
			return d.Proposed
		}
	}
	return nil
}

// domainApplied extracts the apply-mode actions for a named domain from a
// mechanic report.
func domainApplied(rep mechanic.MechanicReport, domain string) []mechanic.Action {
	for _, d := range rep.Domains {
		if d.Domain == domain {
			return d.Applied
		}
	}
	return nil
}

// actionSummaries projects actions to their summary strings for JSON output.
func actionSummaries(actions []mechanic.Action) []string {
	out := make([]string, 0, len(actions))
	for _, a := range actions {
		out = append(out, a.Summary)
	}
	return out
}

// printMechanicProposal prints one proposed action as an indented line using the
// mechanic CLI theme, reusing the design language rather than hardcoding glyphs.
func printMechanicProposal(a mechanic.Action) {
	theme := mechanicCLITheme()
	fmt.Printf("    %s %s\n",
		theme.CLIError(a.Summary),
		theme.CLIMuted("("+a.Reversal+")"),
	)
}
