package admin

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"

	"roboticus/cmd/internal/cmdutil"
	"roboticus/internal/core"
	"roboticus/internal/daemon"
	"roboticus/internal/db"
	"roboticus/internal/mechanic"
)

// mechanicDomainProgress builds the opt-in RunMechanic progress callback that
// shows per-domain liveness during a maintenance pass. It renders a transient
// "[i/N] <domain>… " line with the shared SpinWhileBlocking animation while a
// domain runs, then clears the line when the domain finishes — so the
// authoritative proposal/results rendering that follows is byte-for-byte what it
// was before, and the only addition is an alive signal during the otherwise-silent
// wait (the LLM-backed workspace grounding judge and the multi-GB disk scan are the
// slow ones). Returns nil on a non-TTY writer (piped/redirected/CI output), which
// leaves Options.Progress nil so the pass stays silent — the same TTY gate the
// spinner itself uses.
func mechanicDomainProgress(w io.Writer) mechanic.Progress {
	if !core.IsTerminalWriter(w) {
		return nil
	}
	theme := mechanicCLITheme()
	return func(domain string, index, total int) func() {
		label := fmt.Sprintf("  %s %s… ",
			theme.CLIMuted(fmt.Sprintf("[%d/%d]", index, total)),
			mechanicActionDisplayName(domain))
		_, _ = fmt.Fprint(w, label)
		stop := core.SpinWhileBlocking(w)
		return func() {
			stop()
			// Clear the transient progress line (carriage return + erase-to-EOL) so
			// the final report is unchanged and the next domain's label starts fresh.
			_, _ = fmt.Fprint(w, "\r\x1b[K")
		}
	}
}

// buildMechanicDeps assembles the full mechanic Deps from the effective store and
// config so `check` and `repair` drive the SAME domain set. The workspace grounding
// judge is best-effort (nil degrades the workspace domain to mechanical-only).
func buildMechanicDeps(store *db.Store, cfg *core.Config) mechanic.Deps {
	ks, _ := core.OpenKeystoreMachineForConfig(cfg)
	return mechanic.Deps{
		Store:                   store,
		Config:                  cfg,
		ConfigPath:              cmdutil.EffectiveConfigPath(),
		QuarantineRetentionDays: cfg.Mechanic.QuarantineRetentionDays,
		WorkspaceRoot:           strings.TrimSpace(cfg.Agent.Workspace),
		WorkspaceVaultRoot:      strings.TrimSpace(cfg.Obsidian.VaultPath),
		WorkspaceJudge:          daemon.BuildMechanicWorkspaceJudgeFromConfig(cfg, ks),
	}
}

// reportMechanicDomains runs every propose-only maintenance domain in READ-ONLY
// (Apply=false) mode and prints what `mechanic repair` would propose, without
// mutating anything. It is the read-only half `check` shares with `repair`. Returns
// true when any domain proposed an action.
func reportMechanicDomains(ctx context.Context, deps mechanic.Deps) (bool, error) {
	rep, err := mechanic.RunMechanic(ctx, deps, mechanic.Options{
		Domains:  mechanic.ReportableDomains(),
		Apply:    false,
		Progress: mechanicDomainProgress(os.Stdout),
	})
	if err != nil {
		return false, err
	}
	if errs := rep.Errors(); len(errs) > 0 {
		return false, errs[0]
	}
	proposedAny := false
	for _, d := range rep.Domains {
		if len(d.Proposed) == 0 {
			continue
		}
		proposedAny = true
		printMechanicAction(mechanicRepairAction{
			Name:   d.Domain,
			Status: "needs_manual_action",
			Detail: fmt.Sprintf("%d proposal(s): run `roboticus mechanic repair` to apply", len(d.Proposed)),
		})
		for _, a := range d.Proposed {
			printMechanicProposal(a)
		}
	}
	return proposedAny, nil
}

// repairMechanicDomains is the apply half `repair` folds in: it proposes across all
// propose-only maintenance domains, shows each proposal, then — on a single explicit
// confirmation — applies them all through the SAME risk-tiered choke point that
// protects the heartbeat (RunMechanic with Apply && Confirmed). Every action is
// reversible (skills enabled=0, plugin dirs quarantined, config backed up). The
// confirm func is injected so the mutation gate is unit-testable. Under --json (no
// interactive operator) callers pass a confirm that returns false.
func repairMechanicDomains(ctx context.Context, deps mechanic.Deps, confirm func(question, command string) bool) error {
	printMechanicSection("Maintenance")

	proposeRep, err := mechanic.RunMechanic(ctx, deps, mechanic.Options{
		Domains:  mechanic.ReportableDomains(),
		Apply:    false,
		Progress: mechanicDomainProgress(os.Stdout),
	})
	if err != nil {
		return err
	}
	if errs := proposeRep.Errors(); len(errs) > 0 {
		return errs[0]
	}

	total, domainsWith := 0, 0
	for _, d := range proposeRep.Domains {
		if len(d.Proposed) == 0 {
			continue
		}
		domainsWith++
		total += len(d.Proposed)
		printMechanicAction(mechanicRepairAction{
			Name:   d.Domain,
			Status: "needs_manual_action",
			Detail: fmt.Sprintf("%d proposal(s)", len(d.Proposed)),
		})
		for _, a := range d.Proposed {
			printMechanicProposal(a)
		}
	}
	if total == 0 {
		printMechanicAction(mechanicRepairAction{Name: "maintenance", Status: "healthy", Detail: "no maintenance actions proposed"})
		return nil
	}

	if !confirm(
		"Apply the proposed maintenance actions? Each is reversible as noted per item above.",
		fmt.Sprintf("apply %d proposal(s) across %d domain(s)", total, domainsWith),
	) {
		printMechanicAction(mechanicRepairAction{Name: "maintenance", Status: "needs_manual_action", Detail: "declined; nothing changed"})
		return nil
	}

	// Apply the confirmed proposals DIRECTLY (contention-tolerant writes; see the
	// domain's ExecContextRetry — busy_timeout + bounded retry, no daemon
	// dependency). A setup failure is fail-loud (returned); per-ITEM failures are
	// carried in the report and rendered below, so one failed item never aborts the
	// batch of proposals (the v1.5.1 SQLITE_BUSY defect).
	applyRep, err := mechanic.RunMechanic(ctx, deps, mechanic.Options{
		Domains:   mechanic.ReportableDomains(),
		Apply:     true,
		Confirmed: true,
		Progress:  mechanicDomainProgress(os.Stdout),
	})
	if err != nil {
		return err
	}
	renderMechanicApplyResult(mechanic.SummarizeApply(applyRep))
	return nil
}

// renderMechanicApplyResult prints each domain's applied count and, per-item, any
// failure with its reason (fail-loud at the item level), then a partial-failure
// summary when some items failed — instead of a single top-level abort. This is
// the operator-facing half of the per-item apply resilience.
func renderMechanicApplyResult(result mechanic.ApplyResult) {
	for _, d := range result.Domains {
		if len(d.Applied) > 0 {
			printMechanicAction(mechanicRepairAction{
				Name:   d.Domain,
				Status: "repaired",
				Detail: fmt.Sprintf("applied %d (reversible)", len(d.Applied)),
			})
		}
		for _, f := range d.Failed {
			detail := f.Summary
			if f.Error != "" {
				detail += ": " + f.Error
			}
			printMechanicAction(mechanicRepairAction{
				Name:   d.Domain,
				Status: "failed",
				Detail: detail,
			})
		}
	}
	if result.FailedCount > 0 {
		printMechanicAction(mechanicRepairAction{
			Name:   "maintenance",
			Status: "needs_manual_action",
			Detail: fmt.Sprintf("%d applied, %d failed; re-run `roboticus mechanic repair` to retry the failures",
				result.AppliedCount, result.FailedCount),
		})
	}
}
