package mechanic

import (
	"context"

	"roboticus/internal/agent/memory"
	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/llm"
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
	// Key is the stable, per-item identity used to accept or decline THIS proposal
	// independently on the confirmed apply pass (see Selection). It must be stable
	// across the propose and apply passes (both re-detect deterministically) so a
	// key selected during propose reliably names the same item on apply. An EMPTY
	// key marks an informational/manual proposal that cannot be auto-applied (a
	// dead model reference, a manual security finding): it is shown but never
	// prompted and never applied. Applied actions do not need a key.
	Key string `json:"key,omitempty"`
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
	// Remediation is the EXACT operator-executable command or steps for a finding
	// the mechanic surfaces but genuinely cannot perform itself — because it would
	// need a secret it must not fabricate (a provider API key, a wallet passphrase)
	// or a deployment-topology decision only the operator can make (loopback vs.
	// exposed bind). The charter is conclude -> recommend -> ACT; when the mechanic
	// cannot ACT, this carries the precise next step so no finding dead-ends on a
	// bare "needs your action". Empty for actions the mechanic applies or proposes
	// to apply itself.
	Remediation string `json:"remediation,omitempty"`

	// Inputs are values the operator must supply before this action can be applied.
	//
	// Most proposals are fully determined at propose time: the mechanic knows the
	// file to delete or the plugin to prune, and the operator only says yes or no.
	// Some are not. Banning a model that is currently the primary requires naming
	// its replacement, and no amount of detection can settle that. Without a way to
	// declare the missing value, such a proposal has to fall back to an empty Key
	// and a Remediation telling the operator to go and do it themselves, which is
	// exactly the dead-end the charter forbids.
	//
	// Empty for the ordinary yes/no proposal.
	Inputs []ActionInput `json:"inputs,omitempty"`
}

// ActionInput is one value an operator must provide for a parameterised apply.
type ActionInput struct {
	// Name keys the value in ActionInputs.
	Name string `json:"name"`
	// Prompt is the question put to the operator, in their language rather than
	// the field's: it is what the CLI asks and what the modal labels.
	Prompt string `json:"prompt"`
	// Options constrains the answer when the valid set is knowable. A modal renders
	// it as a picker and the CLI as a numbered choice; empty means free text.
	// Offering the set is what keeps the operator from having to know the exact
	// spelling of a model route to answer a question about it.
	Options []string `json:"options,omitempty"`
}

// ActionInputs carries the operator's answers for one action, keyed by
// ActionInput.Name.
type ActionInputs map[string]string

// Selection is the operator's per-item apply decision, keyed by Action.Key. A nil
// Selection means "apply every proposed item" — auto-apply domains and any caller
// that applies wholesale rely on this. A non-nil Selection applies ONLY the keys
// it contains, so a domain that supports subset apply (selectiveRepairer) skips
// the items the operator declined.
type Selection map[string]bool

// Accepts reports whether the item with the given key should be applied. An empty
// key (informational/manual proposal) is never accepted. A nil Selection accepts
// every non-empty key (wholesale); a non-nil Selection accepts only the keys it
// holds.
// NamesExplicitly reports whether the operator picked THIS key by name, as opposed to it being swept
// up by a wholesale apply.
//
// The distinction is the consent boundary for irreversible, expensive reclaims: a nil Selection means
// "apply everything", which is a decision about the batch, not about any particular item in it.
// Deleting a multi-gigabyte model weight is a decision about that item.
func (s Selection) NamesExplicitly(key string) bool {
	return key != "" && s != nil && s[key]
}

func (s Selection) Accepts(key string) bool {
	if key == "" {
		return false
	}
	if s == nil {
		return true
	}
	return s[key]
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

// selectiveRepairer is the OPTIONAL contract a propose-only domain implements when
// it can apply a SUBSET of its proposed items, filtered by Selection.Accepts on
// each item's Action.Key. On the confirmed apply pass the runner dispatches to
// RepairSelected instead of Repair for domains that implement it, so the operator
// can accept some items and decline others within one domain. A domain that does
// NOT implement it applies wholesale — its proposals share a single key, so the
// operator's accept/decline is all-or-nothing for that domain.
type selectiveRepairer interface {
	RepairSelected(ctx context.Context, sel Selection) (DomainReport, error)
}

// parameterisedRepairer is the optional capability for a domain whose apply needs
// operator-supplied values, declared per action via Action.Inputs.
//
// Additive, and deliberately a separate interface rather than a wider Selection:
// every existing domain and caller keeps working untouched, and only a domain that
// genuinely asks a question has to implement it. The runner prefers this over
// RepairSelected when a domain implements it.
type parameterisedRepairer interface {
	RepairSelectedWithInputs(ctx context.Context, sel Selection, inputs map[string]ActionInputs) (DomainReport, error)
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
	// SessionRetentionDays bounds how long a dormant conversation is kept before the
	// hygiene reap deletes it (sessions.retention_days). 0 = the configured default.
	SessionRetentionDays int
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
	// CapabilitySecrets is the OPTIONAL keystore the capability domain reads OAuth grants from.
	// Nil disables the grant checks entirely rather than reporting every grant as missing.
	CapabilitySecrets CapabilitySecrets
	// ScratchpadDistiller is the OPTIONAL judgment seam the scratchpad domain uses to route durable
	// value out of archived pads. Nil leaves the domain detection-only: it still reports the
	// undistilled backlog (with the remediation) rather than pretending there is nothing to do.
	ScratchpadDistiller memory.ScratchpadDistiller
	// RegisteredToolNames is the live tool surface, supplied by a caller that HAS a registry. The
	// wiring domain uses it to find approval gates naming tools that do not exist. Nil disables
	// only that check: guessing at the tool set would report correctly-gated tools as inert.
	RegisteredToolNames []string
	// ActiveGuardNames is the guard chain the pipeline actually runs, supplied by a caller that HAS
	// one. The loops domain compares it against the guards recorded as having fired. Nil disables
	// only that check: a guessed guard set would report guards that are not even installed.
	ActiveGuardNames []string
	// LiveEmbeddingTier returns the embedding tier the caller serves NOW. A caller that holds the
	// live client (the daemon) supplies it, and the capability domain then reads it instead of
	// probing the embedder: a probe sends a validation embed, and the heartbeat runs every minute
	// (KOP-457). Nil makes the domain probe, which a standalone CLI check needs.
	LiveEmbeddingTier func() llm.EmbeddingTier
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
	// Selection, when set, filters WHICH proposed items a selectiveRepairer applies
	// on the confirmed apply pass (keyed by Action.Key). Nil applies every item of
	// every confirmed domain (wholesale). It has no effect on the propose pass or on
	// domains that do not implement selectiveRepairer.
	Selection Selection
	// Inputs carries the operator's answers to Action.Inputs, keyed by Action.Key
	// and then by input name. Only a parameterisedRepairer reads it; every other
	// domain ignores it entirely.
	Inputs map[string]ActionInputs
}
