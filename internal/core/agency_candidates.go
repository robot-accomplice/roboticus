package core

// agency_candidates.go holds the typed rows the agency observes to propose
// proactive candidates. They live in core (the neutral domain-types layer) so
// the persistence layer (internal/db) produces them and the autonomy decision
// layer (internal/agency) consumes them without either importing the other —
// the agency providers receive these typed rows instead of *sql.Rows.

// AgencyTaskRow is a durable task the agency may act on.
type AgencyTaskRow struct {
	ID          string
	Title       string
	Description string
	Status      string
	Priority    int
	Source      string
	UpdatedAt   string
}

// AgencyMemoryRow is a durable working-memory entry the agency may act on.
type AgencyMemoryRow struct {
	ID         string
	SessionID  string
	EntryType  string
	Content    string
	Importance int
	TaskID     string
	CreatedAt  string
}

// AgencyInspirationRow is a candidate idea produced by the idle Dreaming reflection pass
// (Phase 3 items 1-2), carrying its cited evidence refs and proposed next step.
type AgencyInspirationRow struct {
	ID           string
	Title        string
	Rationale    string
	NextStep     string
	EvidenceRefs []string
	Status       string
	CreatedAt    int64
}

// AgencyBound is one operator-defined action boundary set via the Decision C scenario
// questionnaire or confirmed in conversation (Dreaming Phase 3 items 4-5).
type AgencyBound struct {
	ScenarioID  string `json:"scenario_id"`
	ActionClass string `json:"action_class"`
	Posture     string `json:"posture"` // "alone" | "confirm" | "propose_only" | "never"
	Source      string `json:"source"`  // "questionnaire" | "conversation_confirmed" | "dashboard"
	UpdatedAt   int64  `json:"updated_at"`
}

// AgencyProposalStats tracks the Phase 3 acceptance rate curve over inspiration proposals.
type AgencyProposalStats struct {
	Pending        int     `json:"pending"`
	Accepted       int     `json:"accepted"`
	Rejected       int     `json:"rejected"`
	AcceptanceRate float64 `json:"acceptance_rate"`
}

// AgencyDormantContactRow is a relationship_memory entry the agency may surface
// as a "consider reaching out" observation: a contact interacted with often but
// not recently. DormancyDays is the computed age of last_interaction in days,
// carried so the provider can phrase "last interaction N ago" without re-parsing.
type AgencyDormantContactRow struct {
	ID               string
	EntityID         string
	EntityName       string
	TrustScore       float64
	InteractionCount int
	LastInteraction  string
	DormancyDays     int
}

// AgencySchedulerRow is a cron job that appears due or in error.
type AgencySchedulerRow struct {
	ID                string
	Name              string
	LastStatus        string
	NextRunAt         string
	ConsecutiveErrors int
	LastError         string
}
