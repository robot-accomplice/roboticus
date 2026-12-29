package db

import (
	"context"
	"database/sql"
	"time"
)

// RuleProposalStatus values for agency_rule_proposals.
const (
	RuleProposalPending   = "pending"
	RuleProposalConfirmed = "confirmed"
	RuleProposalDeclined  = "declined"
)

// RuleExtractionCandidate is one principal user message not yet scanned for conversational agency rules.
type RuleExtractionCandidate struct {
	MessageID string
	SessionID string
	Content   string
}

// AgencyRuleProposal is one proposed agency bound extracted from conversation awaiting principal confirmation.
type AgencyRuleProposal struct {
	ID          string
	MessageID   string
	SessionID   string
	Quote       string
	ScenarioID  string
	ActionClass string
	Posture     string
	Rationale   string
	Status      string
	Reason      string
	CreatedAt   int64
	DecidedAt   int64
}

// AgencyRuleExtractionLogRow records the outcome of scanning one principal message.
type AgencyRuleExtractionLogRow struct {
	MessageID        string
	SessionID        string
	Status           string
	ProposalsWritten int
	Model            string
	DurationMS       int64
	Error            string
}

// AgencyRuleProposalsRepository persists conversational agency-rule proposals and extraction watermarks.
type AgencyRuleProposalsRepository struct {
	store *Store
}

// NewAgencyRuleProposalsRepository creates a repository for conversational agency-rule proposals.
func NewAgencyRuleProposalsRepository(store *Store) *AgencyRuleProposalsRepository {
	return &AgencyRuleProposalsRepository{store: store}
}

// PendingMessages returns up to limit recent principal user messages not yet recorded in
// agency_rule_extraction_log.
func (r *AgencyRuleProposalsRepository) PendingMessages(ctx context.Context, limit int) ([]RuleExtractionCandidate, error) {
	if r.store == nil || limit <= 0 {
		return nil, nil
	}
	rows, err := r.store.QueryContext(ctx, `
		SELECT m.id, m.session_id, m.content
		  FROM session_messages m
		  JOIN sessions s ON s.id = m.session_id
		  LEFT JOIN agency_rule_extraction_log l ON l.message_id = m.id
		 WHERE m.role = 'user'`+nonBenchmarkScopeSQL("s")+`
		   AND COALESCE(s.non_interactive, 0) = 0
		   AND (s.scope_key IS NULL OR (
		        s.scope_key NOT LIKE 'agency:%'
		    AND s.scope_key NOT LIKE 'cron:%'
		    AND s.scope_key NOT LIKE 'heartbeat:%'
		    AND s.scope_key NOT LIKE 'subagent:%'
		    AND s.scope_key NOT LIKE 'mechanic:%'
		    AND s.scope_key NOT LIKE 'system:%'
		   ))
		   AND TRIM(COALESCE(m.content, '')) != ''
		   AND l.message_id IS NULL
		 ORDER BY m.created_at DESC
		 LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []RuleExtractionCandidate
	for rows.Next() {
		var c RuleExtractionCandidate
		if err := rows.Scan(&c.MessageID, &c.SessionID, &c.Content); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// RecordExtraction records the watermark log row for one scanned message.
func (r *AgencyRuleProposalsRepository) RecordExtraction(ctx context.Context, row AgencyRuleExtractionLogRow) error {
	_, err := r.store.ExecContext(ctx, `
		INSERT INTO agency_rule_extraction_log
			(message_id, session_id, status, proposals_written, model, duration_ms, error, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, datetime('now'))
		ON CONFLICT(message_id) DO UPDATE SET
			status = excluded.status,
			proposals_written = excluded.proposals_written,
			model = excluded.model,
			duration_ms = excluded.duration_ms,
			error = excluded.error,
			updated_at = datetime('now')`,
		row.MessageID, row.SessionID, row.Status, row.ProposalsWritten, row.Model, row.DurationMS, row.Error)
	return err
}

// InsertProposal inserts a pending conversational rule proposal if message_id has not been proposed before.
func (r *AgencyRuleProposalsRepository) InsertProposal(ctx context.Context, p AgencyRuleProposal) (bool, error) {
	if p.ID == "" {
		p.ID = NewID()
	}
	nowMs := time.Now().UnixMilli()
	res, err := r.store.ExecContext(ctx, `
		INSERT OR IGNORE INTO agency_rule_proposals
			(id, message_id, session_id, quote, scenario_id, action_class, posture, rationale, status, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		p.ID, p.MessageID, p.SessionID, p.Quote, p.ScenarioID, p.ActionClass, p.Posture, p.Rationale, RuleProposalPending, nowMs)
	if err != nil {
		return false, err
	}
	affected, _ := res.RowsAffected()
	return affected > 0, nil
}

// PendingProposals returns up to limit pending conversational rule proposals, newest first.
func (r *AgencyRuleProposalsRepository) PendingProposals(ctx context.Context, limit int) ([]AgencyRuleProposal, error) {
	if r.store == nil || limit <= 0 {
		return nil, nil
	}
	rows, err := r.store.QueryContext(ctx, `
		SELECT id, message_id, session_id, quote, scenario_id, action_class, posture, rationale, status, reason, created_at, COALESCE(decided_at, 0)
		  FROM agency_rule_proposals
		 WHERE status = ?
		 ORDER BY created_at DESC
		 LIMIT ?`, RuleProposalPending, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []AgencyRuleProposal
	for rows.Next() {
		var p AgencyRuleProposal
		if err := rows.Scan(&p.ID, &p.MessageID, &p.SessionID, &p.Quote, &p.ScenarioID, &p.ActionClass, &p.Posture, &p.Rationale, &p.Status, &p.Reason, &p.CreatedAt, &p.DecidedAt); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// ResolveProposalID resolves a full or short prefix id in agency_rule_proposals.
func (r *AgencyRuleProposalsRepository) ResolveProposalID(ctx context.Context, idOrPrefix string) (string, error) {
	return resolveIDPrefix(ctx, r.store, "agency_rule_proposals", idOrPrefix)
}

// ProposalByID returns one agency_rule_proposals row by exact id.
func (r *AgencyRuleProposalsRepository) ProposalByID(ctx context.Context, id string) (AgencyRuleProposal, error) {
	var p AgencyRuleProposal
	err := r.store.QueryRowContext(ctx, `
		SELECT id, message_id, session_id, quote, scenario_id, action_class, posture, rationale, status, reason, created_at, COALESCE(decided_at, 0)
		  FROM agency_rule_proposals
		 WHERE id = ?`, id).
		Scan(&p.ID, &p.MessageID, &p.SessionID, &p.Quote, &p.ScenarioID, &p.ActionClass, &p.Posture, &p.Rationale, &p.Status, &p.Reason, &p.CreatedAt, &p.DecidedAt)
	return p, err
}

// DecideProposal marks a pending conversational rule proposal confirmed or declined.
func (r *AgencyRuleProposalsRepository) DecideProposal(ctx context.Context, id, status, reason string) error {
	nowMs := time.Now().UnixMilli()
	res, err := r.store.ExecContext(ctx, `
		UPDATE agency_rule_proposals
		   SET status = ?, reason = ?, decided_at = ?
		 WHERE id = ? AND status = ?`,
		status, reason, nowMs, id, RuleProposalPending)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return sql.ErrNoRows
	}
	return nil
}
