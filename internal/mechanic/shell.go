package mechanic

import (
	"context"

	"roboticus/internal/core"
	"roboticus/internal/db"
)

// RiskTier classifies how a repair domain is allowed to act without operator
// confirmation. It is the framework-native expression of the mechanic charter's
// risk-tiered safety model: only low-risk domains may auto-apply; everything
// sensitive is report-and-propose until confirmed.
type RiskTier int

const (
	// TierAutoApply marks a domain whose repairs are safe to apply on the
	// maintenance heartbeat with no operator confirmation (currently DATABASE:
	// idempotent hygiene + maintenance on the daemon's own connection).
	TierAutoApply RiskTier = iota
	// TierProposeOnly marks a sensitive domain that must NEVER be applied
	// automatically. It proposes repairs and only writes after explicit operator
	// confirmation (currently CONFIG; future workspace/plugins/skills/security).
	TierProposeOnly
)

// String renders the tier for reports and logs.
func (t RiskTier) String() string {
	switch t {
	case TierAutoApply:
		return "auto-apply"
	case TierProposeOnly:
		return "propose-only"
	default:
		return "unknown"
	}
}

// Action is one thing a domain did (Applied) or would do (Proposed). Per Rule
// 14 it records BOTH what happened/was proposed and how to reverse it, so the
// unified report is self-describing for root-cause and operator review.
type Action struct {
	// Summary describes what was done or what is proposed.
	Summary string `json:"summary"`
	// Reversal describes how to undo (or, for proposals, how the apply could be
	// reverted). Empty only when genuinely not reversible.
	Reversal string `json:"reversal,omitempty"`
	// Error is the failure reason when this action was ATTEMPTED but failed. It is
	// set only on entries collected in DomainReport.Failed (per-item apply
	// resilience), so a single item's failure records its cause here instead of
	// aborting the whole batch. Empty for applied and proposed actions.
	Error string `json:"error,omitempty"`
}

// DomainReport is one repair domain's typed sub-report aggregated into the
// unified MechanicReport. Applied lists what the domain actually mutated;
// Proposed lists what it would do but did not (propose-only, or apply not
// confirmed). Detail carries the domain's own typed report (e.g. RepairReport
// for database, []core.ConfigRepair for config) so callers can render rich,
// domain-specific output without the shell knowing each domain's internals.
type DomainReport struct {
	Domain  string   `json:"domain"`
	Tier    RiskTier `json:"tier"`
	Applied []Action `json:"applied,omitempty"`
	// Failed lists items the domain ATTEMPTED to apply but could not, each carrying
	// its Error reason. Per-item apply resilience: a single item's failure (e.g. a
	// transient SQLITE_BUSY or a filesystem error) is recorded here and the batch
	// continues, so one bad item never aborts the remaining proposals. Err below
	// still summarizes the partial failure so the pass stays fail-loud.
	Failed   []Action `json:"failed,omitempty"`
	Proposed []Action `json:"proposed,omitempty"`
	Detail   any      `json:"detail,omitempty"`
	// Err records a per-domain failure. The runner is fail-loud per domain: it
	// captures the error here and continues other domains rather than aborting
	// the whole pass, so one broken domain never hides the rest.
	Err error `json:"-"`
}

// DomainRepairer is the per-domain contract every mechanic domain implements:
// pure Go, idempotent, returning a typed DomainReport. For TierAutoApply, Repair
// always applies (the apply argument is asserted true by the runner). For
// TierProposeOnly, apply=false populates Proposed only (no mutation) and
// apply=true applies — used by the runner ONLY after operator confirmation.
type DomainRepairer interface {
	Name() string
	Tier() RiskTier
	Repair(ctx context.Context, apply bool) (DomainReport, error)
}

// MechanicReport is the single unified report aggregating every domain that ran.
type MechanicReport struct {
	Domains []DomainReport `json:"domains"`
}

// AutoApplied returns every action that was actually applied across all domains.
func (r MechanicReport) AutoApplied() []Action {
	var out []Action
	for _, d := range r.Domains {
		out = append(out, d.Applied...)
	}
	return out
}

// Proposed returns every action that was proposed (needs approval) but not
// applied, across all domains.
func (r MechanicReport) Proposed() []Action {
	var out []Action
	for _, d := range r.Domains {
		out = append(out, d.Proposed...)
	}
	return out
}

// Errors returns every per-domain error captured during the pass.
func (r MechanicReport) Errors() []error {
	var out []error
	for _, d := range r.Domains {
		if d.Err != nil {
			out = append(out, d.Err)
		}
	}
	return out
}

// Deps carries the runtime dependencies the domains need: the database store
// (database domain) and the effective config path + quarantine retention
// (database hygiene + config domain). The shell runs with SYSTEM authority by
// construction — it is framework code, so there is no auth gate here.
type Deps struct {
	Store                   *db.Store
	ConfigPath              string
	QuarantineRetentionDays int
	// WorkspaceRoot is the agent's working directory (c.Agent.Workspace, already
	// tilde-expanded). When set, the propose-only workspace domain is enabled.
	WorkspaceRoot string
	// WorkspaceVaultRoot is the Obsidian vault path (c.Obsidian.VaultPath, already
	// tilde-expanded). Used only by the workspace domain's orphaned-vault-note
	// candidacy. Empty disables that ambiguous class.
	WorkspaceVaultRoot string
	// WorkspaceJudge is the OPTIONAL bounded grounding judge for the workspace
	// domain's ambiguous file classes (abandoned fixtures, orphaned vault notes).
	// When nil the workspace domain is mechanical-only (graceful degradation); the
	// judge can only ADD propose-only candidates, never cause an apply by itself.
	WorkspaceJudge WorkspaceJudge
	// Config is the effective loaded config. When set alongside Store it enables
	// the propose-only plugins-skills domain; on its own it enables the
	// report-only security domain. Carried as the loaded struct (not just a path)
	// because both domains reuse runtime config-driven validators (plugin
	// registry, keystore, learning thresholds, security posture).
	Config *core.Config
}

// Progress is the opt-in per-domain liveness hook a RunMechanic caller may set on
// Options. It is called once immediately before each selected domain's Repair runs,
// handed the domain name and its 1-based position out of the total selected; the
// func it returns is invoked once when that domain finishes (including on error).
// It is the seam that lets an interactive CLI show a spinner during an otherwise
// silent, potentially long pass (the LLM-backed workspace grounding judge, the
// multi-GB disk scan). Background callers (the daemon heartbeat) leave it nil.
type Progress func(domain string, index, total int) (done func())

// Options configures one RunMechanic pass.
type Options struct {
	// Domains filters which domains run (empty = all). Names match DomainRepairer.Name().
	Domains []string
	// Apply, combined with Confirmed, lets a propose-only domain actually write.
	// Auto-apply domains always apply regardless of Apply.
	Apply bool
	// Confirmed records that the operator confirmed the propose-only writes. A
	// propose-only domain is applied ONLY when Apply && Confirmed.
	Confirmed bool
	// Progress, when non-nil, provides per-domain liveness feedback: a long pass —
	// the LLM-backed workspace grounding judge, the multi-GB disk scan — otherwise
	// looks like a frozen terminal. Interactive CLI callers set it to render a
	// spinner; background callers (the daemon heartbeat) leave it nil and stay
	// silent. See the Progress type for the exact call contract.
	Progress Progress
}
