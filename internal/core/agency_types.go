package core

import "encoding/json"

// AgencyDecision is the auditable policy result for a candidate action.
type AgencyDecision struct {
	CandidateID  string   `json:"candidate_id"`
	Summary      string   `json:"summary"`
	Scope        string   `json:"scope"`
	ActionClass  string   `json:"action_class"`
	Disposition  string   `json:"disposition"`
	Reason       string   `json:"reason"`
	EvidenceRefs []string `json:"evidence_refs"`
	// Basis carries the candidate risk flags and the autonomy/agency levels in
	// force at classification time. It is the persisted RCA basis for an
	// autonomous action (D3/D6): the flags let the executor re-gate from real
	// classification inputs rather than a flag-stripped reconstruction, and the
	// levels answer "what policy admitted this?" after the fact.
	Basis AgencyDecisionBasis `json:"basis"`
}

// AgencyDecisionBasis is the durable risk/authority basis of a decision.
type AgencyDecisionBasis struct {
	Flags         AgencyRiskFlags `json:"flags"`
	AutonomyLevel string          `json:"autonomy_level"`
	AgencyLevel   string          `json:"agency_level"`
}

// AgencyRiskFlags mirrors the candidate risk flags that drive
// requires_confirmation classification. Persisting them lets downstream layers
// re-derive the sensitivity of an action without re-running discovery.
type AgencyRiskFlags struct {
	RequiresWrite       bool `json:"requires_write"`
	ExternalEffect      bool `json:"external_effect"`
	Destructive         bool `json:"destructive"`
	CredentialSensitive bool `json:"credential_sensitive"`
	Financial           bool `json:"financial"`
	PrivacySensitive    bool `json:"privacy_sensitive"`
}

func (d AgencyDecision) EvidenceJSON() string {
	data, err := json.Marshal(d.EvidenceRefs)
	if err != nil {
		return "[]"
	}
	return string(data)
}

// BasisJSON serializes the decision basis for the agency_decisions audit row.
func (d AgencyDecision) BasisJSON() string {
	data, err := json.Marshal(d.Basis)
	if err != nil {
		return "{}"
	}
	return string(data)
}

type AgencyProviderEvaluation struct {
	Provider             string `json:"provider"`
	CandidatesDiscovered int    `json:"candidates_discovered"`
	CandidatesIncluded   int    `json:"candidates_included"`
	SkippedByAgencyLevel int    `json:"skipped_by_agency_level"`
	SkippedCooldown      int    `json:"skipped_cooldown,omitempty"`
	SkippedParked        int    `json:"skipped_parked,omitempty"`
	Parked               int    `json:"parked,omitempty"`
}

type AgencyEvaluationRecord struct {
	ProviderEvaluations  []AgencyProviderEvaluation `json:"provider_evaluations"`
	CandidateCount       int                        `json:"candidate_count"`
	ProviderCount        int                        `json:"provider_count"`
	ExecuteAllowed       int                        `json:"execute_allowed"`
	RequiresConfirmation int                        `json:"requires_confirmation"`
	ProposeOnly          int                        `json:"propose_only"`
	ObserveOnly          int                        `json:"observe_only"`
	Blocked              int                        `json:"blocked"`
	Outcome              string                     `json:"outcome"`
	Error                string                     `json:"error,omitempty"`
}
