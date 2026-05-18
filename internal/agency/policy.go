package agency

import (
	"encoding/json"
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

// Decision is the auditable policy result for a candidate action.
type Decision struct {
	CandidateID  string   `json:"candidate_id"`
	Summary      string   `json:"summary"`
	Scope        string   `json:"scope"`
	ActionClass  string   `json:"action_class"`
	Disposition  string   `json:"disposition"`
	Reason       string   `json:"reason"`
	EvidenceRefs []string `json:"evidence_refs"`
}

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
	}

	switch {
	case !p.cfg.Enabled || p.cfg.AgencyLevel == core.AgencyLevelDisabled:
		return decision.with(DispositionBlocked, "agency is disabled")
	case decision.Summary == "":
		return decision.with(DispositionBlocked, "candidate summary is required")
	case decision.Scope == "" || !contains(p.cfg.AllowedScopes, decision.Scope):
		return decision.with(DispositionBlocked, "candidate scope is not allowed")
	case decision.ActionClass == "" || !contains(p.cfg.AllowedActionClasses, decision.ActionClass):
		return decision.with(DispositionBlocked, "candidate action class is not allowed")
	case len(decision.EvidenceRefs) == 0:
		return decision.with(DispositionProposeOnly, "candidate lacks durable evidence")
	case candidate.Risk == "unknown":
		return decision.with(DispositionProposeOnly, "candidate risk is unknown")
	case candidate.Destructive || candidate.CredentialSensitive || candidate.Financial || candidate.PrivacySensitive:
		return decision.with(DispositionRequiresConfirmation, "sensitive action requires explicit confirmation")
	}

	switch p.cfg.AutonomyLevel {
	case core.AutonomyLevelAlwaysAsk:
		return decision.with(DispositionRequiresConfirmation, "autonomy level requires confirmation for every action")
	case core.AutonomyLevelAskForWrites:
		if candidate.RequiresWrite || candidate.ExternalEffect {
			return decision.with(DispositionRequiresConfirmation, "write or external-effect action requires confirmation")
		}
		return decision.with(DispositionExecuteAllowed, "read-only action is allowed")
	case core.AutonomyLevelAskForSensitive, core.AutonomyLevelAskOnPolicyEscalation, core.AutonomyLevelNeverAsk:
		return decision.with(DispositionExecuteAllowed, "action is within configured agency policy")
	default:
		return decision.with(DispositionBlocked, "autonomy level is invalid")
	}
}

func (d Decision) with(disposition, reason string) Decision {
	d.Disposition = disposition
	d.Reason = reason
	return d
}

func (d Decision) EvidenceJSON() string {
	data, err := json.Marshal(d.EvidenceRefs)
	if err != nil {
		return "[]"
	}
	return string(data)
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
