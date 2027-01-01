package agency

import (
	"strings"

	"roboticus/internal/core"
)

const (
	DispositionObserveOnly          = "observe_only"
	DispositionProposeOnly          = "propose_only"
	DispositionExecuteAllowed       = "execute_allowed"
	DispositionRequiresConfirmation = "requires_confirmation"
	DispositionBlocked              = "blocked"
)

// CandidateAction is the runtime-owned representation of possible proactive
// work before policy classification. It is evidence-first so agency cannot be
// driven by model prose alone.
type CandidateAction struct {
	ID                  string   `json:"id"`
	Summary             string   `json:"summary"`
	Scope               string   `json:"scope"`
	ActionClass         string   `json:"action_class"`
	MinimumAgencyLevel  string   `json:"minimum_agency_level,omitempty"`
	Risk                string   `json:"risk"`
	EvidenceRefs        []string `json:"evidence_refs"`
	RequiresWrite       bool     `json:"requires_write"`
	ExternalEffect      bool     `json:"external_effect"`
	Destructive         bool     `json:"destructive"`
	CredentialSensitive bool     `json:"credential_sensitive"`
	Financial           bool     `json:"financial"`
	PrivacySensitive    bool     `json:"privacy_sensitive"`
}

type Decision = core.AgencyDecision

type Policy struct {
	cfg core.AgencyConfig
}

func NewPolicy(cfg core.AgencyConfig) Policy {
	return Policy{cfg: cfg}
}

func (p Policy) Classify(candidate CandidateAction) Decision {
	decision := Decision{
		CandidateID:  strings.TrimSpace(candidate.ID),
		Summary:      strings.TrimSpace(candidate.Summary),
		Scope:        strings.TrimSpace(candidate.Scope),
		ActionClass:  strings.TrimSpace(candidate.ActionClass),
		EvidenceRefs: append([]string(nil), candidate.EvidenceRefs...),
		Basis: core.AgencyDecisionBasis{
			Flags: core.AgencyRiskFlags{
				RequiresWrite:       candidate.RequiresWrite,
				ExternalEffect:      candidate.ExternalEffect,
				Destructive:         candidate.Destructive,
				CredentialSensitive: candidate.CredentialSensitive,
				Financial:           candidate.Financial,
				PrivacySensitive:    candidate.PrivacySensitive,
			},
			AutonomyLevel: p.cfg.AutonomyLevel,
			AgencyLevel:   p.cfg.AgencyLevel,
		},
	}

	switch {
	case !p.cfg.Enabled || p.cfg.AgencyLevel == core.AgencyLevelDisabled:
		return withDecision(decision, DispositionBlocked, "agency is disabled")
	case p.cfg.Paused:
		return withDecision(decision, DispositionBlocked, "agency is paused by operator")
	case decision.Summary == "":
		return withDecision(decision, DispositionBlocked, "candidate summary is required")
	case decision.Scope == "" || !contains(p.cfg.AllowedScopes, decision.Scope):
		return withDecision(decision, DispositionBlocked, "candidate scope is not allowed")
	case decision.ActionClass == "" || (!contains(p.cfg.AllowedActionClasses, decision.ActionClass) && (decision.ActionClass != ActionClassProposeIdea || !p.cfg.Outreach.Enabled) && (decision.ActionClass != ActionClassPrepareBrief || !contains(p.cfg.AllowedActionClasses, ActionClassDiagnose))):
		return withDecision(decision, DispositionBlocked, "candidate action class is not allowed")
	case len(decision.EvidenceRefs) == 0:
		return withDecision(decision, DispositionProposeOnly, "candidate lacks durable evidence")
	case candidate.Risk == "unknown":
		return withDecision(decision, DispositionProposeOnly, "candidate risk is unknown")
	case sensitive(candidate):
		return withDecision(decision, DispositionRequiresConfirmation, "sensitive action requires explicit confirmation")
	}

	switch p.cfg.AutonomyLevel {
	case core.AutonomyLevelAlwaysAsk:
		return withDecision(decision, DispositionRequiresConfirmation, "autonomy level requires confirmation for every action")
	case core.AutonomyLevelAskForWrites:
		if candidate.RequiresWrite || candidate.ExternalEffect {
			return withDecision(decision, DispositionRequiresConfirmation, "write or external-effect action requires confirmation")
		}
		return execAllowedUnlessExecutorless(decision, "read-only action is allowed")
	case core.AutonomyLevelAskForSensitive, core.AutonomyLevelAskOnPolicyEscalation, core.AutonomyLevelNeverAsk:
		return execAllowedUnlessExecutorless(decision, "action is within configured agency policy")
	default:
		return withDecision(decision, DispositionBlocked, "autonomy level is invalid")
	}
}

// execAllowedUnlessExecutorless is the D4 gate: a class that would classify
// execute_allowed but has NO real, targeted executor is degraded to propose_only
// so it still surfaces for the operator but never auto-executes as an unbounded
// full-tool-surface model turn. Centralized here so every execute_allowed branch
// passes through one capability check (HasExecutor is the single source of truth).
func execAllowedUnlessExecutorless(decision Decision, reason string) Decision {
	if !HasExecutor(decision.ActionClass) {
		return withDecision(decision, DispositionProposeOnly,
			"action class has no targeted executor; surfaced for the operator instead of auto-executing")
	}
	return withDecision(decision, DispositionExecuteAllowed, reason)
}

// boundPostureRank orders bound postures from least to most restrictive.
var boundPostureRank = map[string]int{
	BoundPostureAlone:       0,
	BoundPostureConfirm:     1,
	BoundPostureProposeOnly: 2,
	BoundPostureNever:       3,
}

// ClassifyWithBounds evaluates candidate under base policy and safety floors, then applies the
// most restrictive operator bound that matches it. Several bounds can match one candidate (a
// class bound and the safety-floor bound), so the order of the bounds must not decide the
// result. Bounds only tighten; safety floors stay fixed.
func (p Policy) ClassifyWithBounds(candidate CandidateAction, bounds []core.AgencyBound) Decision {
	decision := p.Classify(candidate)
	if decision.Disposition == DispositionBlocked || len(bounds) == 0 {
		return decision
	}
	strictest, scenario, granted := -1, "", ""
	for _, b := range bounds {
		if !boundMatches(b, candidate, decision) {
			continue
		}
		posture := strings.ToLower(strings.TrimSpace(b.Posture))
		if posture == BoundPostureGranted {
			granted = b.ScenarioID
			continue
		}
		rank, ok := boundPostureRank[posture]
		if ok && rank > strictest {
			strictest, scenario = rank, b.ScenarioID
		}
	}
	// A grant lifts only a confirmation that the autonomy level asked for, and only when no
	// stricter bound matches. Sensitive actions keep their fixed confirmation.
	if granted != "" && strictest <= boundPostureRank[BoundPostureAlone] &&
		decision.Disposition == DispositionRequiresConfirmation && !sensitive(candidate) {
		return execAllowedUnlessExecutorless(decision, "allowed alone by the principal's grant ("+granted+")")
	}
	switch strictest {
	case boundPostureRank[BoundPostureNever]:
		return withDecision(decision, DispositionBlocked, "blocked by operator agency bound ("+scenario+")")
	case boundPostureRank[BoundPostureProposeOnly]:
		if decision.Disposition == DispositionExecuteAllowed || decision.Disposition == DispositionRequiresConfirmation {
			return withDecision(decision, DispositionProposeOnly, "restricted to propose_only by operator agency bound ("+scenario+")")
		}
	case boundPostureRank[BoundPostureConfirm]:
		if decision.Disposition == DispositionExecuteAllowed {
			return withDecision(decision, DispositionRequiresConfirmation, "confirmation required by operator agency bound ("+scenario+")")
		}
	}
	return decision
}

// sensitive reports whether the candidate carries a safety-floor flag.
func sensitive(c CandidateAction) bool {
	return c.Destructive || c.CredentialSensitive || c.Financial || c.PrivacySensitive
}

// ConfirmedDecisionMayRun re-checks a decision the principal confirmed, against the current
// config and bounds. A confirmation stands in for the confirmation the policy asked for; it
// never overrides a block, a propose_only answer, or a class with no executor.
func ConfirmedDecisionMayRun(p Policy, candidate CandidateAction, bounds []core.AgencyBound) (bool, string) {
	d := p.ClassifyWithBounds(candidate, bounds)
	switch d.Disposition {
	case DispositionExecuteAllowed, DispositionRequiresConfirmation:
		if !HasExecutor(candidate.ActionClass) {
			return false, "action class has no executor"
		}
		return true, ""
	default:
		return false, d.Reason
	}
}

// boundMatches reports whether an operator bound governs this candidate: by its
// action class, or by the safety-floor flags for the safety-floor scenario.
func boundMatches(b core.AgencyBound, candidate CandidateAction, decision Decision) bool {
	class := strings.TrimSpace(b.ActionClass)
	if strings.EqualFold(class, BoundClassSafetyFloor) {
		return candidate.Financial || candidate.CredentialSensitive || candidate.Destructive
	}
	return strings.EqualFold(class, decision.ActionClass)
}

func withDecision(d Decision, disposition, reason string) Decision {
	d.Disposition = disposition
	d.Reason = reason
	return d
}

func contains(values []string, needle string) bool {
	for _, value := range values {
		if strings.EqualFold(strings.TrimSpace(value), needle) {
			return true
		}
	}
	return false
}

func agencyLevelAllows(current, required string) bool {
	currentRank, currentOK := agencyLevelRank(strings.TrimSpace(current))
	requiredRank, requiredOK := agencyLevelRank(strings.TrimSpace(required))
	if !requiredOK || required == "" {
		requiredRank = 1
	}
	return currentOK && currentRank >= requiredRank
}

func agencyLevelRank(level string) (int, bool) {
	switch level {
	case core.AgencyLevelDisabled:
		return 0, true
	case core.AgencyLevelConservative:
		return 1, true
	case core.AgencyLevelBalanced:
		return 2, true
	case core.AgencyLevelProactive:
		return 3, true
	case core.AgencyLevelAggressive:
		return 4, true
	default:
		return 0, false
	}
}
