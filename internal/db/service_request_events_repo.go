package db

import "context"

// Service request audit outcomes.
const (
	ServiceEventAccepted = "accepted"
	ServiceEventRefused  = "refused"
)

// ServiceRequestEvent is one audited transition attempt on a service request.
type ServiceRequestEvent struct {
	RequestID    string
	FromStatus   string
	ToStatus     string
	Outcome      string
	Reason       string
	Source       string
	EvidenceJSON string
}

// ServiceRequestEventsRepository appends to the service_request_events audit trail.
type ServiceRequestEventsRepository struct {
	q Querier
}

// NewServiceRequestEventsRepository creates a service request events repository.
func NewServiceRequestEventsRepository(q Querier) *ServiceRequestEventsRepository {
	return &ServiceRequestEventsRepository{q: q}
}

// Append records one transition attempt. The trail is append-only: there is no update or delete.
func (r *ServiceRequestEventsRepository) Append(ctx context.Context, ev ServiceRequestEvent) error {
	if ev.EvidenceJSON == "" {
		ev.EvidenceJSON = "{}"
	}
	_, err := r.q.ExecContext(ctx,
		`INSERT INTO service_request_events (request_id, from_status, to_status, outcome, reason, source, evidence_json)
		 VALUES (?, ?, ?, ?, ?, ?, ?)`,
		ev.RequestID, ev.FromStatus, ev.ToStatus, ev.Outcome, ev.Reason, ev.Source, ev.EvidenceJSON)
	return err
}
