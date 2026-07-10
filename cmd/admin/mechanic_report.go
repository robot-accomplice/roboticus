package admin

import (
	"context"
	"fmt"
	"strings"

	"roboticus/cmd/internal/cmdutil"
	"roboticus/internal/core"
	"roboticus/internal/daemon"
	"roboticus/internal/db"
	"roboticus/internal/mechanic"
)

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
		Domains: mechanic.ReportableDomains(),
		Apply:   false,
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

// mechanicDecision is the operator's choice for one decision unit in the granular
// maintenance confirm walk.
type mechanicDecision int

const (
	decideNo           mechanicDecision = iota // decline THIS unit; keep prompting the domain
	decideYes                                  // accept THIS unit
	decideAllInDomain                          // accept THIS + every remaining unit in the domain
	decideNoneInDomain                         // decline THIS + every remaining unit in the domain
)

// mechanicItemPrompter asks the operator to decide one unit in the walk. It is
// injected so the granular gate is unit-testable without a live TTY. index/total
// are the 1-based position of this decision unit within the current domain.
type mechanicItemPrompter func(domain string, index, total int) mechanicDecision

// keyedUnit is one decision unit: a stable Selection key and the proposal line(s)
// that share it. Fine-grained domains (plugins-skills, disk) give each item its
// own key (one unit per item, so the operator can keep some and retire others);
// coarse domains (config, security, workspace) share one key across all their
// applyable proposals (one all-or-nothing unit, because their writes are atomic).
type keyedUnit struct {
	key     string
	actions []mechanic.Action
}

// splitProposals groups a domain's proposals into ordered applyable decision units
// (non-empty key) plus the informational-only lines (empty key: manual security
// findings, dead model references) that are shown but never prompted or applied.
func splitProposals(proposed []mechanic.Action) (units []keyedUnit, informational []mechanic.Action) {
	at := make(map[string]int)
	for _, a := range proposed {
		if a.Key == "" {
			informational = append(informational, a)
			continue
		}
		if i, ok := at[a.Key]; ok {
			units[i].actions = append(units[i].actions, a)
			continue
		}
		at[a.Key] = len(units)
		units = append(units, keyedUnit{key: a.Key, actions: []mechanic.Action{a}})
	}
	return units, informational
}

// repairMechanicDomains is the apply half `repair` folds in: it proposes across all
// propose-only maintenance domains, then walks the operator through each domain's
// proposals INDEPENDENTLY with yes/no/all/none granularity, and applies exactly the
// accepted items through the SAME risk-tiered choke point that protects the
// heartbeat (RunMechanic with Apply && Confirmed, now carrying the per-item
// Selection). Different domains are never bundled into one accept — declining the
// disk reclaim never forces accepting a bulk skill retirement, and vice versa.
// Every applied action stays reversible (skills enabled=0, plugin dirs quarantined,
// config backed up). The item prompter is injected so the mutation gate is
// unit-testable. Called interactively only (under --json there is no operator).
func repairMechanicDomains(ctx context.Context, deps mechanic.Deps, prompt mechanicItemPrompter) error {
	printMechanicSection("Maintenance")

	proposeRep, err := mechanic.RunMechanic(ctx, deps, mechanic.Options{
		Domains: mechanic.ReportableDomains(),
		Apply:   false,
	})
	if err != nil {
		return err
	}
	if errs := proposeRep.Errors(); len(errs) > 0 {
		return errs[0]
	}

	sel := mechanic.Selection{}
	var acceptedDomains []string
	proposedAny, applyableAny := false, false

	for _, d := range proposeRep.Domains {
		if len(d.Proposed) == 0 {
			continue
		}
		proposedAny = true
		units, informational := splitProposals(d.Proposed)

		printMechanicAction(mechanicRepairAction{
			Name:   d.Domain,
			Status: "needs_manual_action",
			Detail: fmt.Sprintf("%d proposal(s)", len(d.Proposed)),
		})
		// Informational (manual / dead-ref) proposals: shown, never prompted or applied.
		for _, a := range informational {
			printMechanicProposal(a)
		}
		if len(units) == 0 {
			continue // this domain surfaced only manual/informational content
		}
		applyableAny = true
		if walkDomainUnits(d.Domain, units, sel, prompt) {
			acceptedDomains = append(acceptedDomains, d.Domain)
		}
	}

	if !proposedAny {
		printMechanicAction(mechanicRepairAction{Name: "maintenance", Status: "healthy", Detail: "no maintenance actions proposed"})
		return nil
	}
	if !applyableAny {
		printMechanicAction(mechanicRepairAction{Name: "maintenance", Status: "needs_manual_action", Detail: "manual action needed; nothing to auto-apply"})
		return nil
	}
	if len(acceptedDomains) == 0 {
		printMechanicAction(mechanicRepairAction{Name: "maintenance", Status: "needs_manual_action", Detail: "declined; nothing changed"})
		return nil
	}

	applyRep, err := mechanic.RunMechanic(ctx, deps, mechanic.Options{
		Domains:   acceptedDomains,
		Apply:     true,
		Confirmed: true,
		Selection: sel,
	})
	if err != nil {
		return err
	}
	if errs := applyRep.Errors(); len(errs) > 0 {
		return errs[0]
	}
	for _, d := range applyRep.Domains {
		if len(d.Applied) == 0 {
			continue
		}
		printMechanicAction(mechanicRepairAction{
			Name:   d.Domain,
			Status: "repaired",
			Detail: fmt.Sprintf("applied %d (reversible)", len(d.Applied)),
		})
	}
	return nil
}

// walkDomainUnits prompts the operator through one domain's decision units with
// yes/no/all/none semantics — all/none are scoped to THIS domain. It records
// accepted keys into sel and returns whether ANY unit was accepted. On all/none it
// collapses the remaining units into one summary line so a large domain (e.g.
// dozens of stale skills) never becomes an unavoidable wall of prompts.
func walkDomainUnits(domain string, units []keyedUnit, sel mechanic.Selection, prompt mechanicItemPrompter) bool {
	accepted := false
	for i := 0; i < len(units); i++ {
		for _, a := range units[i].actions {
			printMechanicProposal(a)
		}
		switch prompt(domain, i+1, len(units)) {
		case decideYes:
			sel[units[i].key] = true
			accepted = true
		case decideAllInDomain:
			for j := i; j < len(units); j++ {
				sel[units[j].key] = true
			}
			collapseRemainder(domain, len(units)-i-1, "accepted")
			return true
		case decideNoneInDomain:
			collapseRemainder(domain, len(units)-i-1, "skipped")
			return accepted
		default: // decideNo: decline this unit, keep prompting the domain
		}
	}
	return accepted
}

// collapseRemainder prints one muted summary line for the units skipped by an
// all/none decision, so accepting or declining in bulk collapses the wall instead
// of echoing every remaining proposal.
func collapseRemainder(domain string, remaining int, verb string) {
	if remaining > 0 {
		printMechanicNote(fmt.Sprintf("+ %d more proposal(s) in %s %s", remaining, domain, verb))
	}
}
