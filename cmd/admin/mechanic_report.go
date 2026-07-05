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
			Detail: fmt.Sprintf("%d proposal(s) — run `roboticus mechanic repair` to apply", len(d.Proposed)),
		})
		for _, a := range d.Proposed {
			printMechanicProposal(a)
		}
	}
	return proposedAny, nil
}
