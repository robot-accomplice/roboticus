package agencystate

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"

	"roboticus/internal/core"
	"roboticus/internal/db"
)

type Snapshot struct {
	Enabled                bool              `json:"enabled"`
	Paused                 bool              `json:"paused"`
	AgencyLevel            string            `json:"agency_level"`
	AutonomyLevel          string            `json:"autonomy_level"`
	CadenceMinutes         int               `json:"cadence_minutes"`
	MaxConcurrentTasks     int               `json:"max_concurrent_tasks"`
	CloudTokenDailyLimit   int               `json:"cloud_token_daily_limit"`
	CloudCostDailyLimit    float64           `json:"cloud_cost_daily_limit"`
	CloudBudgetWindowHours int               `json:"cloud_budget_window_hours"`
	AllowedScopes          []string          `json:"allowed_scopes"`
	AllowedActionClasses   []string          `json:"allowed_action_classes"`
	NotificationPolicy     string            `json:"notification_policy"`
	RecentDecisions        []DecisionRecord  `json:"recent_decisions"`
	DispositionCounts      map[string]int    `json:"disposition_counts"`
	LastEvaluation         *EvaluationRecord `json:"last_evaluation,omitempty"`
}

type DecisionRecord struct {
	ID          string `json:"id"`
	CandidateID string `json:"candidate_id"`
	Summary     string `json:"summary"`
	Scope       string `json:"scope"`
	ActionClass string `json:"action_class"`
	Disposition string `json:"disposition"`
	Reason      string `json:"reason"`
	Outcome     string `json:"outcome"`
	CreatedAt   string `json:"created_at"`
}

type EvaluationRecord struct {
	ID                   string               `json:"id"`
	CandidateCount       int                  `json:"candidate_count"`
	ProviderCount        int                  `json:"provider_count"`
	ExecuteAllowed       int                  `json:"execute_allowed"`
	RequiresConfirmation int                  `json:"requires_confirmation"`
	ProposeOnly          int                  `json:"propose_only"`
	ObserveOnly          int                  `json:"observe_only"`
	Blocked              int                  `json:"blocked"`
	Providers            []ProviderEvaluation `json:"providers"`
	Outcome              string               `json:"outcome"`
	Error                string               `json:"error,omitempty"`
	CreatedAt            string               `json:"created_at"`
}

type ProviderEvaluation struct {
	Provider             string `json:"provider"`
	CandidatesDiscovered int    `json:"candidates_discovered"`
	CandidatesIncluded   int    `json:"candidates_included"`
	SkippedByAgencyLevel int    `json:"skipped_by_agency_level"`
}

func BuildSnapshot(ctx context.Context, store *db.Store, cfg *core.Config) (Snapshot, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	snap := Snapshot{
		RecentDecisions:   []DecisionRecord{},
		DispositionCounts: map[string]int{},
	}
	if cfg != nil {
		snap.Enabled = cfg.Agency.Enabled
		snap.Paused = cfg.Agency.Paused
		snap.AgencyLevel = cfg.Agency.AgencyLevel
		snap.AutonomyLevel = cfg.Agency.AutonomyLevel
		snap.CadenceMinutes = cfg.Agency.CadenceMinutes
		snap.MaxConcurrentTasks = cfg.Agency.MaxConcurrentTasks
		snap.CloudTokenDailyLimit = cfg.Agency.CloudTokenDailyLimit
		snap.CloudCostDailyLimit = cfg.Agency.CloudCostDailyLimit
		snap.CloudBudgetWindowHours = cfg.Agency.CloudBudgetWindowHours
		snap.AllowedScopes = append([]string(nil), cfg.Agency.AllowedScopes...)
		snap.AllowedActionClasses = append([]string(nil), cfg.Agency.AllowedActionClasses...)
		snap.NotificationPolicy = cfg.Agency.NotificationPolicy
	}
	if store == nil {
		return snap, nil
	}
	recent, err := readRecentDecisions(ctx, store, 20)
	if err != nil {
		return snap, err
	}
	if recent == nil {
		recent = []DecisionRecord{}
	}
	snap.RecentDecisions = recent
	counts, err := readDispositionCounts(ctx, store)
	if err != nil {
		return snap, err
	}
	snap.DispositionCounts = counts
	last, err := readLastEvaluation(ctx, store)
	if err != nil {
		return snap, err
	}
	snap.LastEvaluation = last
	return snap, nil
}

func readRecentDecisions(ctx context.Context, store *db.Store, limit int) ([]DecisionRecord, error) {
	rows, err := store.QueryContext(ctx, `
SELECT id, candidate_id, summary, scope, action_class, disposition, reason, outcome, created_at
FROM agency_decisions
ORDER BY created_at DESC
LIMIT ?`, limit)
	if err != nil {
		return nil, ignoreMissingAgencyTable(err)
	}
	defer func() { _ = rows.Close() }()

	var records []DecisionRecord
	for rows.Next() {
		var record DecisionRecord
		if err := rows.Scan(
			&record.ID,
			&record.CandidateID,
			&record.Summary,
			&record.Scope,
			&record.ActionClass,
			&record.Disposition,
			&record.Reason,
			&record.Outcome,
			&record.CreatedAt,
		); err != nil {
			return nil, err
		}
		records = append(records, record)
	}
	return records, rows.Err()
}

func readLastEvaluation(ctx context.Context, store *db.Store) (*EvaluationRecord, error) {
	row := store.QueryRowContext(ctx, `
SELECT id, candidate_count, provider_count, execute_allowed, requires_confirmation,
       propose_only, observe_only, blocked, providers_json, outcome, error, created_at
FROM agency_evaluations
ORDER BY created_at DESC
LIMIT 1`)
	var record EvaluationRecord
	var providersJSON string
	err := row.Scan(
		&record.ID,
		&record.CandidateCount,
		&record.ProviderCount,
		&record.ExecuteAllowed,
		&record.RequiresConfirmation,
		&record.ProposeOnly,
		&record.ObserveOnly,
		&record.Blocked,
		&providersJSON,
		&record.Outcome,
		&record.Error,
		&record.CreatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, ignoreMissingAgencyTable(err)
	}
	if strings.TrimSpace(providersJSON) != "" {
		if err := json.Unmarshal([]byte(providersJSON), &record.Providers); err != nil {
			return nil, err
		}
	}
	return &record, nil
}

func readDispositionCounts(ctx context.Context, store *db.Store) (map[string]int, error) {
	rows, err := store.QueryContext(ctx, `
SELECT disposition, COUNT(*)
FROM agency_decisions
GROUP BY disposition`)
	if err != nil {
		return map[string]int{}, ignoreMissingAgencyTable(err)
	}
	defer func() { _ = rows.Close() }()

	counts := map[string]int{}
	for rows.Next() {
		var disposition string
		var count int
		if err := rows.Scan(&disposition, &count); err != nil {
			return nil, err
		}
		counts[disposition] = count
	}
	return counts, rows.Err()
}

func ignoreMissingAgencyTable(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if strings.Contains(strings.ToLower(err.Error()), "no such table: agency_decisions") {
		return nil
	}
	if strings.Contains(strings.ToLower(err.Error()), "no such table: agency_evaluations") {
		return nil
	}
	return err
}
