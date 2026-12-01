package mechanic

import (
	"context"

	"kopos/internal/browserruntime"
	"kopos/internal/core"
)

// RunMechanic is the mechanic shell entry point: it runs the selected repair
// domains and aggregates their typed sub-reports into one MechanicReport. It is
// framework code running with SYSTEM authority by construction — no subagent
// delegation, no peer-trust gate.
//
// Risk-tiered safety is enforced here, once, for every domain:
//   - TierAutoApply domains ALWAYS run and apply (the heartbeat and on-demand
//     paths both want the low-risk database heal applied with no confirmation).
//   - TierProposeOnly domains run in PROPOSE mode unless opts.Apply &&
//     opts.Confirmed (and the domain is selected). This is the single choke
//     point that guarantees a sensitive domain is never auto-written.
//
// It is fail-loud per domain: a domain error is captured in its DomainReport.Err
// and surfaced via MechanicReport.Errors(); the pass continues so one broken
// domain never hides the others. RunMechanic itself returns a non-nil error only
// for a setup problem that prevents the pass from running at all.
func RunMechanic(ctx context.Context, deps Deps, opts Options) (MechanicReport, error) {
	domains := selectDomains(deps, opts.Domains)

	var report MechanicReport
	for i, d := range domains {
		// Liveness feedback (opt-in): announce the domain about to run so an
		// interactive caller can spin while a slow domain (workspace LLM judge,
		// disk scan) works. done() fires after Repair returns even on error, so
		// the caller's spinner is always stopped. nil Progress = silent (heartbeat).
		var done func()
		if opts.Progress != nil {
			done = opts.Progress(d.Name(), i+1, len(domains))
		}
		apply := shouldApply(d.Tier(), opts)
		domainReport, _ := repairDomain(ctx, d, apply, opts.Selection, opts.Inputs)
		if done != nil {
			done()
		}
		// Repair already records its error in domainReport.Err; we keep iterating.
		report.Domains = append(report.Domains, domainReport)
	}
	return report, nil
}

// repairDomain drives one domain for the pass. On the confirmed apply pass a
// domain that supports subset apply (selectiveRepairer) is filtered by sel so the
// operator's per-item accept/decline is honored; every other case (propose, or a
// wholesale-apply domain) goes through the plain Repair path unchanged. The
// tier-safety decision stays upstream in shouldApply — this only routes an
// already-authorized apply to the selective variant.
func repairDomain(ctx context.Context, d DomainRepairer, apply bool, sel Selection, inputs map[string]ActionInputs) (DomainReport, error) {
	if apply {
		// A domain that asks the operator questions is preferred over the plain
		// selective path: routing it to RepairSelected would drop the answers it
		// declared Action.Inputs to collect, and it would apply with the question
		// unanswered rather than not at all.
		if pr, ok := d.(parameterisedRepairer); ok {
			return pr.RepairSelectedWithInputs(ctx, sel, inputs)
		}
		if sr, ok := d.(selectiveRepairer); ok {
			return sr.RepairSelected(ctx, sel)
		}
	}
	return d.Repair(ctx, apply)
}

// shouldApply is the centralized tier-safety decision. Auto-apply domains always
// apply; propose-only domains apply only when the operator both requested apply
// and confirmed it.
func shouldApply(tier RiskTier, opts Options) bool {
	if tier == TierAutoApply {
		return true
	}
	return opts.Apply && opts.Confirmed
}

// selectDomains builds the enabled domain set from deps, filtered by the
// requested names (empty filter = all). The registry of known domains lives here
// so adding a future domain is one append. A domain whose dependency is absent
// (e.g. no config path) is skipped rather than added with a guaranteed error.
func selectDomains(deps Deps, filter []string) []DomainRepairer {
	var all []DomainRepairer
	if deps.Store != nil {
		all = append(all, databaseDomain{
			store: deps.Store,
			opts: RepairOptions{
				Prune:                   true,
				FullVacuum:              false,
				QuarantineRetentionDays: deps.QuarantineRetentionDays,
				SessionRetentionDays:    deps.SessionRetentionDays,
				MemoryRetention:         memoryRetentionOf(deps.Config),
			},
		})
	}
	if deps.ConfigPath != "" {
		all = append(all, configDomain{path: deps.ConfigPath})
	}
	if deps.WorkspaceRoot != "" {
		all = append(all, workspaceDomain{
			root:      deps.WorkspaceRoot,
			vaultRoot: deps.WorkspaceVaultRoot,
			judge:     deps.WorkspaceJudge,
		})
	}
	if deps.Store != nil && deps.Config != nil {
		all = append(all, pluginsSkillsDomain{store: deps.Store, cfg: deps.Config})
	}
	if deps.Config != nil {
		all = append(all, securityDomain{cfg: deps.Config, path: deps.ConfigPath})
	}
	// Disk-reclaim needs the effective config (instance dir, DB path, workspace,
	// retention knobs, orphaned-GGUF set). ConfigPath is optional — without it the
	// domain still reclaims DB/recovery/GGUF classes, just not config-file siblings.
	if deps.Config != nil {
		all = append(all, newDiskDomain(deps.Config, deps.ConfigPath))
	}
	// Autonomic self-healing needs the store (recorded diagnoses), the config (effective
	// ctx window), and a config path to write the propose-only ctx_size reduction.
	if deps.Store != nil && deps.Config != nil && deps.ConfigPath != "" {
		all = append(all, autonomicDomain{store: deps.Store, cfg: deps.Config, path: deps.ConfigPath})
		all = append(all, toolBloatDomain{store: deps.Store, cfg: deps.Config, path: deps.ConfigPath})
	}
	// Model-fit is advisory (no config write of its own), so it needs only the store +
	// config, not a writable ConfigPath.
	if deps.Store != nil && deps.Config != nil {
		all = append(all, modelFitDomain{store: deps.Store, cfg: deps.Config})
	}
	// Scratchpad lifecycle needs the store (the pads) and the config (the archive window). The
	// distiller is optional: without one the domain still DETECTS and reports the undistilled
	// backlog, which is the finding that matters -- an unserviced backlog is deleted unread when
	// retention comes round, and a backlog nobody can see is how that happens quietly.
	if deps.Store != nil && deps.Config != nil {
		all = append(all, scratchpadDomain{store: deps.Store, cfg: deps.Config, distiller: deps.ScratchpadDistiller})
		// The auto-apply half: archiving an orphaned or stranded pad only MOVES rows, so it does not
		// need a human in the loop, and holding it behind one meant it never ran at all (KOP-111 (#345)).
		all = append(all, scratchpadDriftDomain{store: deps.Store, cfg: deps.Config})
	}
	// Wiring detects configured-but-inert features from recorded state. RegisteredToolNames is
	// optional: without it the subsystem checks still run, and only the tool-gate checks are
	// skipped -- a partial tool list would report correctly-gated tools as inert.
	if deps.Store != nil && deps.Config != nil {
		all = append(all, wiringDomain{store: deps.Store, cfg: deps.Config, toolNames: deps.RegisteredToolNames})
		// Capability: a configured EXTERNAL capability that cannot currently work (expired OAuth
		// grants, MCP servers whose tools are never called, admissions on a channel that is gone,
		// an API bound off loopback). The keystore is optional; without it the grant checks decline
		// rather than reporting every grant as missing.
		all = append(all, capabilityDomain{
			store: deps.Store, cfg: deps.Config, keystore: deps.CapabilitySecrets,
			liveProfile:       browserruntime.ResolveProfileDir(*deps.Config, deps.ConfigPath),
			profileRoots:      managedProfileRoots(deps.Config, deps.ConfigPath),
			liveEmbeddingTier: deps.LiveEmbeddingTier,
		})
		// Loops: recurring work that still RUNS but has stopped producing -- the case wiring's
		// ever/never check passes forever, because the evidence table is not empty.
		all = append(all, loopsDomain{store: deps.Store, cfg: deps.Config, guardNames: deps.ActiveGuardNames})
	}

	if len(filter) == 0 {
		return all
	}
	want := make(map[string]struct{}, len(filter))
	for _, name := range filter {
		want[name] = struct{}{}
	}
	var selected []DomainRepairer
	for _, d := range all {
		if _, ok := want[d.Name()]; ok {
			selected = append(selected, d)
		}
	}
	return selected
}

// memoryRetentionOf returns the memory.retention config, or nil (built-in defaults) when no config is loaded.
func memoryRetentionOf(cfg *core.Config) *core.MemoryRetentionConfig {
	if cfg == nil {
		return nil
	}
	return &cfg.Memory.Retention
}
