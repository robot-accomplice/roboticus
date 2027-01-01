// Code organization: part of package admin, split from mechanic.go (~500-line cap).
package admin

import (
	"fmt"

	"roboticus/internal/core"
	"roboticus/internal/mechanic"
)

// resolveCapabilityValidation walks every skill, plugin, and app definition,
// reports any that are unsound (broken frontmatter/manifest, missing required
// fields) — the skills loader silently SKIPS invalid definitions, so this is
// where the operator finally sees what is broken and why — and then, when run
// interactively, OFFERS TO FIX them (quarantine-first per the mechanic safety
// model, or delete). Diagnose AND fix, not merely identify. Reuses each
// subsystem's own validator.
func resolveCapabilityValidation(cfg core.Config, report map[string]any, jsonOut bool) {
	issues, err := mechanic.ValidateDefinitions(&cfg)
	if err != nil {
		report["capability_validation"] = map[string]any{"status": "failed", "detail": err.Error()}
		if !jsonOut {
			printMechanicAction(mechanicRepairAction{Name: "capability_validation", Status: "failed", Detail: err.Error()})
		}
		return
	}
	if len(issues) == 0 {
		report["capability_validation"] = map[string]any{"status": "healthy"}
		if !jsonOut {
			printMechanicAction(mechanicRepairAction{Name: "definitions", Status: "healthy", Detail: "all skill, plugin, and app definitions are sound"})
		}
		return
	}

	// Show each unsound definition + its reason (diagnose).
	if !jsonOut {
		for _, is := range issues {
			printMechanicAction(mechanicRepairAction{Name: is.Kind + " " + is.Name, Status: mechanicStatusNeedsManualAction, Detail: is.Reason + " (" + is.Path + ")"})
		}
	}

	// Non-interactive / JSON: report-only (can't safely prompt for a destructive choice).
	if jsonOut || !isInteractiveStdin() {
		report["capability_validation"] = map[string]any{"status": mechanicStatusNeedsManualAction, "issues": issues}
		if !jsonOut {
			printMechanicAction(mechanicRepairAction{Name: "capability_validation", Status: "needs_manual_action", Detail: fmt.Sprintf("%d unsound definition(s); re-run `roboticus mechanic repair` interactively to quarantine or delete", len(issues))})
		}
		return
	}

	// Interactive: diagnose AND fix.
	fmt.Printf("    %d unsound definition(s) found.\n", len(issues))
	fmt.Println("    1) Quarantine them (reversible; moved under <instance>/quarantine)")
	fmt.Println("    2) Delete them")
	fmt.Println("    3) Skip")
	choice := readMechanicChoice("    Choose [1/2/3]: ", []string{"1", "2", "3"})
	if choice == "3" {
		report["capability_validation"] = map[string]any{"status": mechanicStatusNeedsManualAction, "action": "skip", "issues": issues}
		printMechanicAction(mechanicRepairAction{Name: "capability_validation", Status: mechanicStatusNeedsManualAction, Detail: "skipped by operator; definitions left in place"})
		return
	}

	del := choice == "2"
	actions := make([]map[string]any, 0, len(issues))
	for _, is := range issues {
		act, reversal, rErr := mechanic.RemediateUnsoundDefinition(&cfg, is, del)
		if rErr != nil {
			actions = append(actions, map[string]any{"kind": is.Kind, "name": is.Name, "status": "failed", "detail": rErr.Error()})
			printMechanicAction(mechanicRepairAction{Name: is.Kind + " " + is.Name, Status: "failed", Detail: rErr.Error()})
			continue
		}
		detail := act
		if reversal != "" {
			detail += " (" + reversal + ")"
		}
		actions = append(actions, map[string]any{"kind": is.Kind, "name": is.Name, "status": "repaired", "action": act, "reversal": reversal})
		printMechanicAction(mechanicRepairAction{Name: is.Kind + " " + is.Name, Status: "repaired", Detail: detail})
	}
	mode := "quarantine"
	if del {
		mode = "delete"
	}
	report["capability_validation"] = map[string]any{"status": "repaired", "mode": mode, "actions": actions}
}
