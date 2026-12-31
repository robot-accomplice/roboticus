package db

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"
)

// PeerInteractionReceipt binds peer admission, observed Agent Card fingerprint,
// invoked capability, agency/authority gate decision, exact message/task digest,
// and optional x402 settlement reference into one auditable record (KOP-171).
//
// Each verification axis (handle, Agent Card, gate decision, payment) is recorded
// independently so settlement is never conflated with trust or authority.
type PeerInteractionReceipt struct {
	ID                   string `json:"id"`
	PeerHandle           string `json:"peer_handle"`
	AgentCardFingerprint string `json:"agent_card_fingerprint"`
	Capability           string `json:"capability"`
	GateDecision         string `json:"gate_decision"`
	GateReason           string `json:"gate_reason,omitempty"`
	AgencyDecisionID     string `json:"agency_decision_id,omitempty"`
	ApprovalRequestID    string `json:"approval_request_id,omitempty"`
	MessageDigest        string `json:"message_digest"`
	Direction            string `json:"direction,omitempty"`
	RequestPayload       string `json:"request_payload,omitempty"`
	ResponsePayload      string `json:"response_payload,omitempty"`
	SettlementRef        string `json:"settlement_ref,omitempty"`
	Outcome              string `json:"outcome"`
	DecidedBy            string `json:"decided_by,omitempty"`
	IssuedAt             string `json:"issued_at"`
	ExpiresAt            string `json:"expires_at,omitempty"`
	CreatedAt            string `json:"created_at,omitempty"`
}

// PeerReceiptFilter narrows PeerReceiptRepository.List queries.
type PeerReceiptFilter struct {
	PeerHandle           string
	AgentCardFingerprint string
	Outcome              string
	SettlementRef        string
	Limit                int
}

// PeerReceiptRepository persists and queries peer_interaction_receipts.
type PeerReceiptRepository struct {
	q Querier
}

// NewPeerReceiptRepository constructs a repository over q.
func NewPeerReceiptRepository(q Querier) *PeerReceiptRepository {
	return &PeerReceiptRepository{q: q}
}

// ComputeAgentCardFingerprint returns the lowercase SHA-256 hex fingerprint of
// the observed Agent Card bytes.
func ComputeAgentCardFingerprint(cardBytes []byte) string {
	sum := sha256.Sum256(cardBytes)
	return hex.EncodeToString(sum[:])
}

// ComputeMessageDigest returns the lowercase SHA-256 hex digest of the exact
// inbound message or task payload bytes.
func ComputeMessageDigest(payload []byte) string {
	sum := sha256.Sum256(payload)
	return hex.EncodeToString(sum[:])
}

func isDeniedGateDecision(decision string) bool {
	switch strings.ToLower(strings.TrimSpace(decision)) {
	case "deny", "denied", "refuse", "refused", "block", "blocked", "reject", "rejected":
		return true
	default:
		return false
	}
}

func validatePeerReceipt(r *PeerInteractionReceipt) error {
	if strings.TrimSpace(r.PeerHandle) == "" {
		return errors.New("peer_handle is required")
	}
	if strings.TrimSpace(r.AgentCardFingerprint) == "" {
		return errors.New("agent_card_fingerprint is required")
	}
	if strings.TrimSpace(r.Capability) == "" {
		return errors.New("capability is required")
	}
	if strings.TrimSpace(r.GateDecision) == "" {
		return errors.New("gate_decision is required")
	}
	if strings.TrimSpace(r.MessageDigest) == "" {
		return errors.New("message_digest is required")
	}
	if strings.TrimSpace(r.Outcome) == "" {
		return errors.New("outcome is required")
	}
	// Payment/settlement never overrides a denied gate decision.
	if isDeniedGateDecision(r.GateDecision) && strings.EqualFold(strings.TrimSpace(r.Outcome), "approved") {
		return fmt.Errorf("cannot record approved outcome when gate_decision is %q", r.GateDecision)
	}
	return nil
}

func newPeerReceiptID() string {
	var b [12]byte
	_, _ = rand.Read(b[:])
	return "prc_" + hex.EncodeToString(b[:])
}

// Record validates and persists a new PeerInteractionReceipt.
func (r *PeerReceiptRepository) Record(ctx context.Context, rec PeerInteractionReceipt) (PeerInteractionReceipt, error) {
	if err := validatePeerReceipt(&rec); err != nil {
		return PeerInteractionReceipt{}, err
	}
	if strings.TrimSpace(rec.ID) == "" {
		rec.ID = newPeerReceiptID()
	}
	if strings.TrimSpace(rec.IssuedAt) == "" {
		rec.IssuedAt = time.Now().UTC().Format(time.RFC3339)
	}
	if strings.TrimSpace(rec.Direction) == "" {
		rec.Direction = "inbound"
	}
	_, err := r.q.ExecContext(ctx, `
		INSERT INTO peer_interaction_receipts (
			id, peer_handle, agent_card_fingerprint, capability,
			gate_decision, gate_reason, agency_decision_id, approval_request_id,
			message_digest, direction, request_payload, response_payload,
			settlement_ref, outcome, decided_by, issued_at, expires_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		rec.ID, rec.PeerHandle, rec.AgentCardFingerprint, rec.Capability,
		rec.GateDecision, rec.GateReason, rec.AgencyDecisionID, rec.ApprovalRequestID,
		rec.MessageDigest, rec.Direction, rec.RequestPayload, rec.ResponsePayload,
		rec.SettlementRef, rec.Outcome, rec.DecidedBy, rec.IssuedAt, rec.ExpiresAt,
	)
	if err != nil {
		return PeerInteractionReceipt{}, fmt.Errorf("insert peer_interaction_receipt: %w", err)
	}
	return rec, nil
}

// Get retrieves a single receipt by ID. Returns (nil, nil) when not found.
func (r *PeerReceiptRepository) Get(ctx context.Context, id string) (*PeerInteractionReceipt, error) {
	row := r.q.QueryRowContext(ctx, `
		SELECT id, peer_handle, agent_card_fingerprint, capability,
		       gate_decision, gate_reason, agency_decision_id, approval_request_id,
		       message_digest, direction, request_payload, response_payload,
		       settlement_ref, outcome, decided_by, issued_at, expires_at, created_at
		  FROM peer_interaction_receipts
		 WHERE id = ?`, id)
	var rec PeerInteractionReceipt
	err := row.Scan(
		&rec.ID, &rec.PeerHandle, &rec.AgentCardFingerprint, &rec.Capability,
		&rec.GateDecision, &rec.GateReason, &rec.AgencyDecisionID, &rec.ApprovalRequestID,
		&rec.MessageDigest, &rec.Direction, &rec.RequestPayload, &rec.ResponsePayload,
		&rec.SettlementRef, &rec.Outcome, &rec.DecidedBy,
		&rec.IssuedAt, &rec.ExpiresAt, &rec.CreatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get peer_interaction_receipt %q: %w", id, err)
	}
	return &rec, nil
}

// List returns receipts matching f ordered newest-first.
func (r *PeerReceiptRepository) List(ctx context.Context, f PeerReceiptFilter) ([]PeerInteractionReceipt, error) {
	var where []string
	var args []any
	if s := strings.TrimSpace(f.PeerHandle); s != "" {
		where = append(where, "peer_handle = ?")
		args = append(args, s)
	}
	if s := strings.TrimSpace(f.AgentCardFingerprint); s != "" {
		where = append(where, "agent_card_fingerprint = ?")
		args = append(args, s)
	}
	if s := strings.TrimSpace(f.Outcome); s != "" {
		where = append(where, "outcome = ?")
		args = append(args, s)
	}
	if s := strings.TrimSpace(f.SettlementRef); s != "" {
		where = append(where, "settlement_ref = ?")
		args = append(args, s)
	}
	limit := f.Limit
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	query := `
		SELECT id, peer_handle, agent_card_fingerprint, capability,
		       gate_decision, gate_reason, agency_decision_id, approval_request_id,
		       message_digest, direction, request_payload, response_payload,
		       settlement_ref, outcome, decided_by, issued_at, expires_at, created_at
		  FROM peer_interaction_receipts`
	if len(where) > 0 {
		query += " WHERE " + strings.Join(where, " AND ")
	}
	query += " ORDER BY created_at DESC, rowid DESC LIMIT ?"
	args = append(args, limit)

	rows, err := r.q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list peer_interaction_receipts: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]PeerInteractionReceipt, 0)
	for rows.Next() {
		var rec PeerInteractionReceipt
		if err := rows.Scan(
			&rec.ID, &rec.PeerHandle, &rec.AgentCardFingerprint, &rec.Capability,
			&rec.GateDecision, &rec.GateReason, &rec.AgencyDecisionID, &rec.ApprovalRequestID,
			&rec.MessageDigest, &rec.Direction, &rec.RequestPayload, &rec.ResponsePayload,
			&rec.SettlementRef, &rec.Outcome, &rec.DecidedBy,
			&rec.IssuedAt, &rec.ExpiresAt, &rec.CreatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan peer_interaction_receipt: %w", err)
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

// UpdateOutcome records a post-admission outcome (approval, refusal, settlement).
// Fails closed if attempting to approve an expired receipt or a denied gate decision.
func (r *PeerReceiptRepository) UpdateOutcome(ctx context.Context, id, outcome, decidedBy, settlementRef string, now time.Time) error {
	existing, err := r.Get(ctx, id)
	if err != nil {
		return err
	}
	if existing == nil {
		return fmt.Errorf("peer_interaction_receipt %q not found", id)
	}
	if strings.EqualFold(strings.TrimSpace(outcome), "approved") {
		if isDeniedGateDecision(existing.GateDecision) {
			return fmt.Errorf("cannot approve receipt %q with denied gate_decision %q", id, existing.GateDecision)
		}
		if existing.ExpiresAt != "" {
			if exp, err := time.Parse(time.RFC3339, existing.ExpiresAt); err == nil && !now.Before(exp) {
				return fmt.Errorf("cannot approve expired receipt %q (expired at %s)", id, existing.ExpiresAt)
			}
		}
	}
	_, err = r.q.ExecContext(ctx, `
		UPDATE peer_interaction_receipts
		   SET outcome = ?,
		       decided_by = CASE WHEN ? != '' THEN ? ELSE decided_by END,
		       settlement_ref = CASE WHEN ? != '' THEN ? ELSE settlement_ref END
		 WHERE id = ?`,
		outcome, decidedBy, decidedBy, settlementRef, settlementRef, id,
	)
	if err != nil {
		return fmt.Errorf("update peer_interaction_receipt %q: %w", id, err)
	}
	return nil
}

// VerifyPeerReceiptBinding checks that a receipt matches the exact observed
// Agent Card bytes and message/task bytes and has not expired at now.
func VerifyPeerReceiptBinding(rec PeerInteractionReceipt, cardBytes, messageBytes []byte, now time.Time) error {
	if got := ComputeAgentCardFingerprint(cardBytes); got != rec.AgentCardFingerprint {
		return fmt.Errorf("agent card fingerprint mismatch: receipt=%s observed=%s", rec.AgentCardFingerprint, got)
	}
	if got := ComputeMessageDigest(messageBytes); got != rec.MessageDigest {
		return fmt.Errorf("message digest mismatch: receipt=%s observed=%s", rec.MessageDigest, got)
	}
	if rec.ExpiresAt != "" {
		exp, err := time.Parse(time.RFC3339, rec.ExpiresAt)
		if err != nil {
			return fmt.Errorf("invalid expires_at %q: %w", rec.ExpiresAt, err)
		}
		if !now.Before(exp) {
			return fmt.Errorf("receipt expired at %s", rec.ExpiresAt)
		}
	}
	return nil
}

// PeerMemoryRow is a semantic_memory row returned to or stored from an A2A peer.
type PeerMemoryRow struct {
	ID         string
	Category   string
	Key        string
	Content    string
	Confidence float64
	Source     string
	UpdatedAt  string
}

// QueryPeerSemanticMemory searches active semantic_memory rows matching query and optional category.
func (s *Store) QueryPeerSemanticMemory(ctx context.Context, query, category string, limit int) ([]PeerMemoryRow, error) {
	if s == nil {
		return nil, errors.New("store not configured")
	}
	pattern := "%" + query + "%"
	var (
		sqlStmt string
		args    []any
	)
	if category != "" {
		sqlStmt = `SELECT id, category, key, value, confidence, provenance, updated_at
			FROM semantic_memory
			WHERE memory_state = 'active' AND category = ?
			  AND (key LIKE ? OR value LIKE ?)
			ORDER BY confidence DESC, updated_at DESC LIMIT ?`
		args = []any{category, pattern, pattern, limit}
	} else {
		sqlStmt = `SELECT id, category, key, value, confidence, provenance, updated_at
			FROM semantic_memory
			WHERE memory_state = 'active'
			  AND (key LIKE ? OR value LIKE ? OR category LIKE ?)
			ORDER BY confidence DESC, updated_at DESC LIMIT ?`
		args = []any{pattern, pattern, pattern, limit}
	}
	rows, err := s.QueryContext(ctx, sqlStmt, args...)
	if err != nil {
		return nil, fmt.Errorf("memory query failed: %w", err)
	}
	defer func() { _ = rows.Close() }()
	items := make([]PeerMemoryRow, 0)
	for rows.Next() {
		var it PeerMemoryRow
		if scanErr := rows.Scan(&it.ID, &it.Category, &it.Key, &it.Content, &it.Confidence, &it.Source, &it.UpdatedAt); scanErr == nil {
			items = append(items, it)
		}
	}
	return items, rows.Err()
}

// UpsertPeerSemanticMemory inserts or updates a peer-shared fact in semantic_memory.
func (s *Store) UpsertPeerSemanticMemory(ctx context.Context, id, category, key, content string, confidence float64, reason, provenance string) error {
	if s == nil {
		return errors.New("store not configured")
	}
	_, err := s.ExecContext(ctx, `
		INSERT INTO semantic_memory (id, category, key, value, confidence, memory_state, state_reason, provenance, updated_at)
		VALUES (?, ?, ?, ?, ?, 'active', ?, ?, datetime('now'))
		ON CONFLICT(category, key) DO UPDATE SET
			value = excluded.value,
			confidence = excluded.confidence,
			memory_state = 'active',
			state_reason = excluded.state_reason,
			provenance = excluded.provenance,
			updated_at = datetime('now')`,
		id, category, key, content, confidence, reason, provenance)
	if err != nil {
		return fmt.Errorf("store shared memory: %w", err)
	}
	return nil
}
