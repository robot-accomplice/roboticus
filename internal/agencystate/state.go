package agencystate

import (
	"context"
	"database/sql"
	"strings"

	"roboticus/internal/core"
	"roboticus/internal/db"
)

type Snapshot struct {
	Enabled              bool             `json:"enabled"`
	AgencyLevel          string           `json:"agency_level"`
	AutonomyLevel        string           `json:"autonomy_level"`
	CadenceMinutes       int              `json:"cadence_minutes"`
	MaxConcurrentTasks   int              `json:"max_concurrent_tasks"`
	CloudTokenDailyLimit int              `json:"cloud_token_daily_limit"`
	AllowedScopes        []string         `json:"allowed_scopes"`
	AllowedActionClasses []string         `json:"allowed_action_classes"`
	NotificationPolicy   string           `json:"notification_policy"`
	RecentDecisions      []DecisionRecord `json:"recent_decisions"`
	DispositionCounts    map[string]int   `json:"disposition_counts"`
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
		snap.AgencyLevel = cfg.Agency.AgencyLevel
		snap.AutonomyLevel = cfg.Agency.AutonomyLevel
		snap.CadenceMinutes = cfg.Agency.CadenceMinutes
		snap.MaxConcurrentTasks = cfg.Agency.MaxConcurrentTasks
		snap.CloudTokenDailyLimit = cfg.Agency.CloudTokenDailyLimit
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
	if err == sql.ErrNoRows {
		return nil
	}
	if strings.Contains(strings.ToLower(err.Error()), "no such table: agency_decisions") {
		return nil
	}
	return err
}
