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
}

func (d AgencyDecision) EvidenceJSON() string {
	data, err := json.Marshal(d.EvidenceRefs)
	if err != nil {
		return "[]"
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
