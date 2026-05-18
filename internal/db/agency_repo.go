package db

import (
	"context"
	"encoding/json"

	"roboticus/internal/agency"
	"roboticus/internal/core"
)

// AgencyDecisionRecord represents one durable agency policy decision.
type AgencyDecisionRecord struct {
	ID           string
	CandidateID  string
	Summary      string
	Scope        string
	ActionClass  string
	Disposition  string
	Reason       string
	EvidenceJSON string
	ConfigJSON   string
	Outcome      string
	CreatedAt    string
}

// AgencyRepository persists runtime-owned agency decisions and outcomes.
type AgencyRepository struct {
	q Querier
}

func NewAgencyRepository(q Querier) *AgencyRepository {
	return &AgencyRepository{q: q}
}

func (r *AgencyRepository) RecordDecision(ctx context.Context, decision agency.Decision, cfg core.AgencyConfig, outcome string) (string, error) {
	id := NewID()
	if outcome == "" {
		outcome = "pending"
	}
	configJSON, err := json.Marshal(cfg)
	if err != nil {
		return "", err
	}
	_, err = r.q.ExecContext(ctx,
		`INSERT INTO agency_decisions (id, candidate_id, summary, scope, action_class, disposition, reason, evidence_json, config_json, outcome)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id,
		decision.CandidateID,
		decision.Summary,
		decision.Scope,
		decision.ActionClass,
		decision.Disposition,
		decision.Reason,
		decision.EvidenceJSON(),
		string(configJSON),
		outcome,
	)
	if err != nil {
		return "", err
	}
	return id, nil
}

func (r *AgencyRepository) UpdateDecisionOutcome(ctx context.Context, id, outcome string) error {
	_, err := r.q.ExecContext(ctx,
		`UPDATE agency_decisions SET outcome = ? WHERE id = ?`,
		outcome,
		id,
	)
	return err
}

func (r *AgencyRepository) ListRecentDecisions(ctx context.Context, limit int) ([]AgencyDecisionRecord, error) {
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	rows, err := r.q.QueryContext(ctx,
		`SELECT id, candidate_id, summary, scope, action_class, disposition, reason, evidence_json, config_json, outcome, created_at
		 FROM agency_decisions ORDER BY created_at DESC LIMIT ?`,
		limit,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var records []AgencyDecisionRecord
	for rows.Next() {
		var record AgencyDecisionRecord
		if err := rows.Scan(
			&record.ID,
			&record.CandidateID,
			&record.Summary,
			&record.Scope,
			&record.ActionClass,
			&record.Disposition,
			&record.Reason,
			&record.EvidenceJSON,
			&record.ConfigJSON,
			&record.Outcome,
			&record.CreatedAt,
		); err != nil {
			return nil, err
		}
		records = append(records, record)
	}
	return records, rows.Err()
}
