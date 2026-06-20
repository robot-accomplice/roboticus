// Code organization: part of package admin, split from mechanic.go (~500-line cap).
package admin

import (
	"roboticus/internal/core"
	"roboticus/internal/mechanic"
)

// resolveCapabilityValidation walks every skill, plugin, and app definition and
// reports any that are unsound (broken frontmatter/manifest, missing required
// fields). Diagnostic/report-only: the skills loader silently SKIPS invalid
// definitions at load time, so a hand-run mechanic is where the operator finally
// sees what is broken and why. Reuses each subsystem's own validator.
func resolveCapabilityValidation(cfg core.Config, report map[string]any, jsonOut bool) {
	issues, err := mechanic.ValidateDefinitions(&cfg)
	if err != nil {
		report["capability_validation"] = map[string]any{"status": "failed", "detail": err.Error()}
		if !jsonOut {
			printMechanicAction(mechanicRepairAction{Name: "capability_validation", Status: "failed", Detail: err.Error()})
		}
		return
	}
	report["capability_validation"] = issues
	if len(issues) == 0 {
		if !jsonOut {
			printMechanicAction(mechanicRepairAction{Name: "definitions", Status: "healthy", Detail: "all skill, plugin, and app definitions are sound"})
		}
		return
	}
	if !jsonOut {
		for _, is := range issues {
			printMechanicAction(mechanicRepairAction{
				Name:   is.Kind + " " + is.Name,
				Status: "needs_manual_action",
				Detail: is.Reason + " (" + is.Path + ")",
			})
		}
	}
}
