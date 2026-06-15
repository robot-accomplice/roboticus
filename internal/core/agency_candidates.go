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

// AgencySchedulerRow is a cron job that appears due or in error.
type AgencySchedulerRow struct {
	ID                string
	Name              string
	LastStatus        string
	NextRunAt         string
	ConsecutiveErrors int
	LastError         string
}
