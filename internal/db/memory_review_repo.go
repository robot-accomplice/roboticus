package db

import (
	"context"
	"strings"
)

// MemoryReviewRow is one memory candidate held for operator review (KOP-311 item 2).
type MemoryReviewRow struct {
	ID              string
	Layer           string
	Origin          string
	Category        string
	Key             string
	Value           string
	Provenance      string
	ScopesJSON      string // empty when the candidate has no scopes
	UntrustedSource string
	Status          string
	DecidedBy       string
	DecisionReason  string
	DecidedAt       int64 // epoch ms; 0 when undecided
	CreatedAt       int64 // epoch ms
}

// MemoryReviewRepository reads and writes memory_review_queue and episodic_untrusted_source.
// A *sql.Tx is a Querier, so a caller can mark an episodic row in the transaction that wrote it.
type MemoryReviewRepository struct {
	q Querier
}

// NewMemoryReviewRepository creates a memory review repository.
func NewMemoryReviewRepository(q Querier) *MemoryReviewRepository {
	return &MemoryReviewRepository{q: q}
}

// Insert queues a held candidate with status pending.
func (r *MemoryReviewRepository) Insert(ctx context.Context, row MemoryReviewRow) error {
	_, err := r.q.ExecContext(ctx,
		`INSERT INTO memory_review_queue (id, layer, origin, category, key, value, provenance, scopes_json, untrusted_source)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		row.ID, row.Layer, row.Origin, row.Category, row.Key, row.Value, row.Provenance,
		nullIfEmpty(row.ScopesJSON), row.UntrustedSource)
	return err
}

const memoryReviewColumns = `id, layer, origin, category, key, value, provenance, COALESCE(scopes_json, ''),
	untrusted_source, status, COALESCE(decided_by, ''), COALESCE(decision_reason, ''),
	COALESCE(decided_at, 0), created_at`

type memoryReviewScanner interface{ Scan(dest ...any) error }

func scanMemoryReview(s memoryReviewScanner) (MemoryReviewRow, error) {
	var row MemoryReviewRow
	err := s.Scan(&row.ID, &row.Layer, &row.Origin, &row.Category, &row.Key, &row.Value, &row.Provenance,
		&row.ScopesJSON, &row.UntrustedSource, &row.Status, &row.DecidedBy, &row.DecisionReason,
		&row.DecidedAt, &row.CreatedAt)
	return row, err
}

// List returns the candidates with the given status, oldest first. An empty status lists all.
func (r *MemoryReviewRepository) List(ctx context.Context, status string) ([]MemoryReviewRow, error) {
	q := `SELECT ` + memoryReviewColumns + ` FROM memory_review_queue`
	var args []any
	if status != "" {
		q += ` WHERE status = ?`
		args = append(args, status)
	}
	rows, err := r.q.QueryContext(ctx, q+` ORDER BY created_at, id`, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []MemoryReviewRow
	for rows.Next() {
		row, err := scanMemoryReview(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

// Get returns one candidate. It returns sql.ErrNoRows when the id is unknown.
func (r *MemoryReviewRepository) Get(ctx context.Context, id string) (MemoryReviewRow, error) {
	return scanMemoryReview(r.q.QueryRowContext(ctx,
		`SELECT `+memoryReviewColumns+` FROM memory_review_queue WHERE id = ?`, id))
}

// Decide records a decision on a pending candidate. It returns false when the candidate was not
// pending, so two callers cannot both decide it.
func (r *MemoryReviewRepository) Decide(ctx context.Context, id, status, decidedBy, reason string) (bool, error) {
	res, err := r.q.ExecContext(ctx,
		`UPDATE memory_review_queue
		 SET status = ?, decided_by = ?, decision_reason = ?, decided_at = CAST(unixepoch('subsec') * 1000 AS INTEGER)
		 WHERE id = ? AND status = 'pending'`,
		status, strings.TrimSpace(decidedBy), reason, id)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// MarkEpisodicUntrusted records that an episodic row was made from outside-author text.
func (r *MemoryReviewRepository) MarkEpisodicUntrusted(ctx context.Context, episodicID, source string) error {
	_, err := r.q.ExecContext(ctx,
		`INSERT OR REPLACE INTO episodic_untrusted_source (episodic_id, source) VALUES (?, ?)`, episodicID, source)
	return err
}

// EpisodicUntrustedSources returns the outside-author source of each listed episodic row that has
// one. A row with no entry was not made from outside-author text.
func (r *MemoryReviewRepository) EpisodicUntrustedSources(ctx context.Context, ids []string) (map[string]string, error) {
	out := map[string]string{}
	if len(ids) == 0 {
		return out, nil
	}
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	rows, err := r.q.QueryContext(ctx,
		`SELECT episodic_id, source FROM episodic_untrusted_source WHERE episodic_id IN (?`+
			strings.Repeat(",?", len(ids)-1)+`)`, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id, src string
		if err := rows.Scan(&id, &src); err != nil {
			return nil, err
		}
		out[id] = src
	}
	return out, rows.Err()
}

// CountUntrustedEpisodeSummaries counts the active episode mechanics rows made from outside-author
// text. Distillation leaves them out; the curation report says how many.
func (r *MemoryReviewRepository) CountUntrustedEpisodeSummaries(ctx context.Context) (int, error) {
	var n int
	err := r.q.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM episode_mechanics
		  WHERE memory_state = 'active' AND untrusted_source IS NOT NULL`).Scan(&n)
	return n, err
}

// ReviewExpired is the status of a candidate that nobody decided in time.
const ReviewExpired = "expired"

// ExpirePending marks every pending candidate created before cutoffMillis as expired, decided by
// decidedBy. It returns how many it marked.
func (r *MemoryReviewRepository) ExpirePending(ctx context.Context, cutoffMillis int64, decidedBy, reason string) (int, error) {
	res, err := r.q.ExecContext(ctx,
		`UPDATE memory_review_queue
		 SET status = ?, decided_by = ?, decision_reason = ?, decided_at = CAST(unixepoch('subsec') * 1000 AS INTEGER)
		 WHERE status = 'pending' AND created_at < ?`,
		ReviewExpired, decidedBy, reason, cutoffMillis)
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	return int(n), err
}

// Unannounced returns the ids of the pending candidates the operator was not told of, and the
// creation time (Unix milliseconds) of the oldest, oldest first.
func (r *MemoryReviewRepository) Unannounced(ctx context.Context) (ids []string, oldestMillis int64, err error) {
	rows, err := r.q.QueryContext(ctx,
		`SELECT id, created_at FROM memory_review_queue
		  WHERE status = 'pending' AND notified_at IS NULL ORDER BY created_at, id`)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id string
		var at int64
		if err := rows.Scan(&id, &at); err != nil {
			return nil, 0, err
		}
		if len(ids) == 0 {
			oldestMillis = at
		}
		ids = append(ids, id)
	}
	return ids, oldestMillis, rows.Err()
}

// MarkAnnounced records that the operator was told of the listed candidates.
func (r *MemoryReviewRepository) MarkAnnounced(ctx context.Context, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	_, err := r.q.ExecContext(ctx,
		`UPDATE memory_review_queue SET notified_at = CAST(unixepoch('subsec') * 1000 AS INTEGER)
		  WHERE id IN (?`+strings.Repeat(",?", len(ids)-1)+`)`, args...)
	return err
}
