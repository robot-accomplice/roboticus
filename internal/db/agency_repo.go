package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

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
	BasisJSON    string
	Outcome      string
	CreatedAt    string
}

// AgencyEvaluationRecord represents one durable agency evaluation heartbeat,
// including zero-candidate runs.
type AgencyEvaluationRecord struct {
	ID                   string
	CandidateCount       int
	ProviderCount        int
	ExecuteAllowed       int
	RequiresConfirmation int
	ProposeOnly          int
	ObserveOnly          int
	Blocked              int
	ProvidersJSON        string
	ConfigJSON           string
	Outcome              string
	Error                string
	CreatedAt            string
}

// AgencyRepository persists runtime-owned agency decisions and outcomes.
type AgencyRepository struct {
	q Querier
}

func NewAgencyRepository(q Querier) *AgencyRepository {
	return &AgencyRepository{q: q}
}

func (r *AgencyRepository) RecordDecision(ctx context.Context, decision core.AgencyDecision, cfg core.AgencyConfig, outcome string) (string, error) {
	id := NewID()
	if outcome == "" {
		outcome = "pending"
	}
	configJSON, err := json.Marshal(cfg)
	if err != nil {
		return "", err
	}
	_, err = r.q.ExecContext(ctx,
		`INSERT INTO agency_decisions (id, candidate_id, summary, scope, action_class, disposition, reason, evidence_json, config_json, basis_json, outcome)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id,
		decision.CandidateID,
		decision.Summary,
		decision.Scope,
		decision.ActionClass,
		decision.Disposition,
		decision.Reason,
		decision.EvidenceJSON(),
		string(configJSON),
		decision.BasisJSON(),
		outcome,
	)
	if err != nil {
		return "", err
	}
	return id, nil
}

func (r *AgencyRepository) RecordEvaluation(ctx context.Context, evaluation core.AgencyEvaluationRecord, cfg core.AgencyConfig) (string, error) {
	id := NewID()
	configJSON, err := json.Marshal(cfg)
	if err != nil {
		return "", err
	}
	providersJSON, err := json.Marshal(evaluation.ProviderEvaluations)
	if err != nil {
		return "", err
	}
	_, err = r.q.ExecContext(ctx,
		`INSERT INTO agency_evaluations (
			id, candidate_count, provider_count, execute_allowed, requires_confirmation,
			propose_only, observe_only, blocked, providers_json, config_json, outcome, error
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id,
		evaluation.CandidateCount,
		evaluation.ProviderCount,
		evaluation.ExecuteAllowed,
		evaluation.RequiresConfirmation,
		evaluation.ProposeOnly,
		evaluation.ObserveOnly,
		evaluation.Blocked,
		string(providersJSON),
		string(configJSON),
		evaluation.Outcome,
		evaluation.Error,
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

func (r *AgencyRepository) LatestEvaluation(ctx context.Context) (AgencyEvaluationRecord, bool, error) {
	var record AgencyEvaluationRecord
	err := r.q.QueryRowContext(ctx, `
SELECT id, candidate_count, provider_count, execute_allowed, requires_confirmation,
       propose_only, observe_only, blocked, providers_json, config_json, outcome, error, created_at
FROM agency_evaluations
ORDER BY created_at DESC
LIMIT 1`).Scan(
		&record.ID,
		&record.CandidateCount,
		&record.ProviderCount,
		&record.ExecuteAllowed,
		&record.RequiresConfirmation,
		&record.ProposeOnly,
		&record.ObserveOnly,
		&record.Blocked,
		&record.ProvidersJSON,
		&record.ConfigJSON,
		&record.Outcome,
		&record.Error,
		&record.CreatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return AgencyEvaluationRecord{}, false, nil
	}
	if err != nil {
		return AgencyEvaluationRecord{}, false, err
	}
	return record, true, nil
}

func (r *AgencyRepository) ListRecentDecisions(ctx context.Context, limit int) ([]AgencyDecisionRecord, error) {
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	rows, err := r.q.QueryContext(ctx,
		`SELECT id, candidate_id, summary, scope, action_class, disposition, reason, evidence_json, config_json, COALESCE(basis_json, '{}'), outcome, created_at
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
			&record.BasisJSON,
			&record.Outcome,
			&record.CreatedAt,
		); err != nil {
			return nil, err
		}
		records = append(records, record)
	}
	return records, rows.Err()
}

// ── Decision history (agency.DecisionHistoryStore) ───────────────────────────
//
// Gives evaluation memory of prior decisions so candidates are not re-decided
// every cycle and unresolvable items park instead of looping (v1.1.1; recorded
// basis: 23,015 decisions accreted for one junk candidate).

func (r *AgencyRepository) DecisionCount(ctx context.Context, candidateID string, since string) (int, error) {
	var n int
	err := r.q.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM agency_decisions WHERE candidate_id = ? AND created_at >= ?`,
		candidateID, since).Scan(&n)
	return n, err
}

// ExecutedAttemptCount counts a candidate's fault-bearing execution attempts in
// the window: completed runs ('executed') AND deterministic failures
// ('execution_failed'). Counting failures is what lets the park gate stop
// re-executing (and re-billing) a candidate that fails every cadence tick — the
// failure-branch re-arm of the v1.1.1 runaway. Transient capacity backpressure
// ('execution_deferred_capacity') is NOT a candidate fault and is excluded;
// 'execution_skipped_no_runner' is an environment/config condition (no runner,
// no provider call) that must surface rather than silently park, so it is also
// excluded.
func (r *AgencyRepository) ExecutedAttemptCount(ctx context.Context, candidateID string, since string) (int, error) {
	var n int
	err := r.q.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM agency_decisions
		 WHERE candidate_id = ? AND outcome IN ('executed', 'execution_failed') AND created_at >= ?`,
		candidateID, since).Scan(&n)
	return n, err
}

func (r *AgencyRepository) LastParkedAt(ctx context.Context, candidateID string) (string, bool, error) {
	var at string
	err := r.q.QueryRowContext(ctx,
		`SELECT created_at FROM agency_decisions
		 WHERE candidate_id = ? AND outcome = 'parked'
		 ORDER BY created_at DESC LIMIT 1`,
		candidateID).Scan(&at)
	if err == sql.ErrNoRows {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return at, true, nil
}
