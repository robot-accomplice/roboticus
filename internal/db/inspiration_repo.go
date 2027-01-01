package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"roboticus/internal/core"
)

// ReflectionSnippet is one memory row (episode, fact, or open loop) fed to the Dreaming Phase 3
// reflection pass with its canonical evidence reference ("table:id").
type ReflectionSnippet struct {
	Ref     string // e.g. "episodic_memory:<id>", "semantic_memory:<id>", "working_memory:<id>"
	Label   string // category or entry_type
	Content string
}

// DecidedIdea is one idea the principal accepted or rejected, with the reason given.
// The reflection pass reads these so a rejected pattern is not proposed again.
type DecidedIdea struct {
	Title    string
	NextStep string
	Status   string // "accepted" or "rejected"
	Reason   string
}

// ReflectionInputs holds the bounded recent context fed into one idle reflection pass.
// Past is context, not evidence: an idea cannot cite it, and it does not count in Total.
type ReflectionInputs struct {
	Episodes []ReflectionSnippet
	Facts    []ReflectionSnippet
	Loops    []ReflectionSnippet
	Past     []DecidedIdea
}

// Total returns how many input snippets are present across all three sources.
func (in ReflectionInputs) Total() int {
	return len(in.Episodes) + len(in.Facts) + len(in.Loops)
}

// InspirationIdeaRow is one candidate idea to persist in inspiration_ideas.
type InspirationIdeaRow struct {
	ID           string
	Title        string
	Rationale    string
	NextStep     string
	EvidenceRefs []string
	DedupHash    string
	Model        string
}

// InspirationLogRow records one idle reflection run for RCA (Rule 13 / Dreaming Rule §5).
type InspirationLogRow struct {
	ID            string
	Status        string
	InputEpisodes int
	InputFacts    int
	InputLoops    int
	IdeasWritten  int
	Model         string
	Request       string
	Response      string
	Error         string
	DurationMS    int64
}

// InspirationRepository reads reflection inputs and persists candidate ideas + forensic logs.
type InspirationRepository struct {
	store *Store
}

// NewInspirationRepository creates a repository for Dreaming Phase 3 inspiration state.
func NewInspirationRepository(store *Store) *InspirationRepository {
	return &InspirationRepository{store: store}
}

// LoadReflectionInputs gathers recent active episodes, active semantic facts, and open working
// memory loops (unresolved questions, goals, assumptions) so reflection ideas can cite real IDs.
// Optional maxAgeDays[0] bounds working_memory open-loop age (default DefaultInspirationOpenLoopMaxAgeDays);
// optional maxAgeDays[1] bounds episodic/semantic evidence age (0 = default DefaultInspirationEvidenceMaxAgeDays, <0 = unlimited).
func (r *InspirationRepository) LoadReflectionInputs(ctx context.Context, maxEpisodes, maxFacts, maxLoops int, maxAgeDays ...int) (ReflectionInputs, error) {
	var out ReflectionInputs
	if r.store == nil {
		return out, nil
	}
	evidenceMaxAge := core.DefaultInspirationEvidenceMaxAgeDays
	if len(maxAgeDays) > 1 {
		if maxAgeDays[1] < 0 {
			evidenceMaxAge = 0
		} else if maxAgeDays[1] > 0 {
			evidenceMaxAge = maxAgeDays[1]
		}
	}
	if maxEpisodes > 0 {
		var (
			rows *sql.Rows
			err  error
		)
		if evidenceMaxAge > 0 {
			rows, err = r.store.QueryContext(ctx, `
				SELECT id, COALESCE(classification, 'episode'), content
				  FROM episodic_memory
				 WHERE memory_state IN ('active', 'promoted')
				   AND created_at >= datetime('now', '-' || ? || ' days')
				 ORDER BY created_at DESC LIMIT ?`, evidenceMaxAge, maxEpisodes)
		} else {
			rows, err = r.store.QueryContext(ctx, `
				SELECT id, COALESCE(classification, 'episode'), content
				  FROM episodic_memory
				 WHERE memory_state IN ('active', 'promoted')
				 ORDER BY created_at DESC LIMIT ?`, maxEpisodes)
		}
		if err != nil {
			return out, err
		}
		for rows.Next() {
			var id, cls, content string
			if rows.Scan(&id, &cls, &content) == nil {
				out.Episodes = append(out.Episodes, ReflectionSnippet{
					Ref: "episodic_memory:" + id, Label: cls, Content: content,
				})
			}
		}
		_ = rows.Close()
	}
	if maxFacts > 0 {
		var (
			rows *sql.Rows
			err  error
		)
		if evidenceMaxAge > 0 {
			rows, err = r.store.QueryContext(ctx, `
				SELECT id, COALESCE(category, 'fact'), value
				  FROM semantic_memory
				 WHERE memory_state = 'active'
				   AND updated_at >= datetime('now', '-' || ? || ' days')
				 ORDER BY updated_at DESC LIMIT ?`, evidenceMaxAge, maxFacts)
		} else {
			rows, err = r.store.QueryContext(ctx, `
				SELECT id, COALESCE(category, 'fact'), value
				  FROM semantic_memory
				 WHERE memory_state = 'active'
				 ORDER BY updated_at DESC LIMIT ?`, maxFacts)
		}
		if err != nil {
			return out, err
		}
		for rows.Next() {
			var id, cat, val string
			if rows.Scan(&id, &cat, &val) == nil {
				out.Facts = append(out.Facts, ReflectionSnippet{
					Ref: "semantic_memory:" + id, Label: cat, Content: val,
				})
			}
		}
		_ = rows.Close()
	}
	if maxLoops > 0 {
		loopMaxAge := core.DefaultInspirationOpenLoopMaxAgeDays
		if len(maxAgeDays) > 0 && maxAgeDays[0] > 0 {
			loopMaxAge = maxAgeDays[0]
		}
		rows, err := r.store.QueryContext(ctx, `
			SELECT id, entry_type, content
			  FROM working_memory
			 WHERE entry_type IN ('unresolved_question', 'goal', 'assumption')
			   AND created_at >= datetime('now', '-' || ? || ' days')
			 ORDER BY importance DESC, created_at DESC LIMIT ?`, loopMaxAge, maxLoops)
		if err != nil {
			return out, err
		}
		for rows.Next() {
			var id, et, content string
			if rows.Scan(&id, &et, &content) == nil {
				out.Loops = append(out.Loops, ReflectionSnippet{
					Ref: "working_memory:" + id, Label: et, Content: content,
				})
			}
		}
		_ = rows.Close()
	}
	return out, nil
}

// InsertIdea persists a candidate idea if its dedup_hash has not been recorded before.
// Returns inserted=true when a new row was written, false when deduplicated.
func (r *InspirationRepository) InsertIdea(ctx context.Context, row InspirationIdeaRow) (bool, error) {
	evJSON, err := json.Marshal(row.EvidenceRefs)
	if err != nil {
		return false, err
	}
	nowMs := time.Now().UnixMilli()
	res, err := r.store.ExecContext(ctx, `
		INSERT OR IGNORE INTO inspiration_ideas
			(id, title, rationale, next_step, evidence_json, dedup_hash, status, model, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, 'pending', ?, ?, ?)`,
		row.ID, row.Title, row.Rationale, row.NextStep, string(evJSON), row.DedupHash, row.Model, nowMs, nowMs)
	if err != nil {
		return false, err
	}
	affected, _ := res.RowsAffected()
	return affected > 0, nil
}

// RecordReflectionLog persists a forensic curation log entry for one idle reflection run.
func (r *InspirationRepository) RecordReflectionLog(ctx context.Context, row InspirationLogRow) error {
	_, err := r.store.ExecContext(ctx, `
		INSERT INTO inspiration_log
			(id, status, input_episodes, input_facts, input_loops, ideas_written, model, request, response, error, duration_ms)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		row.ID, row.Status, row.InputEpisodes, row.InputFacts, row.InputLoops, row.IdeasWritten,
		row.Model, row.Request, row.Response, row.Error, row.DurationMS)
	return err
}

// PendingInspirationIdeas returns up to limit pending reflection ideas for the agency candidate provider.
func (r *InspirationRepository) PendingInspirationIdeas(ctx context.Context, limit int) ([]core.AgencyInspirationRow, error) {
	if r.store == nil || limit <= 0 {
		return nil, nil
	}
	rows, err := r.store.QueryContext(ctx, `
		SELECT id, title, rationale, next_step, evidence_json, status, created_at
		  FROM inspiration_ideas
		 WHERE status = 'pending'
		 ORDER BY created_at DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []core.AgencyInspirationRow
	for rows.Next() {
		var row core.AgencyInspirationRow
		var evJSON string
		if err := rows.Scan(&row.ID, &row.Title, &row.Rationale, &row.NextStep, &evJSON, &row.Status, &row.CreatedAt); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(evJSON), &row.EvidenceRefs)
		out = append(out, row)
	}
	return out, rows.Err()
}

// ErrIdeaNotFound and ErrIdeaAmbiguous are the short-id errors of ResolveIdeaID.
var (
	ErrIdeaNotFound  = ErrIDNotFound
	ErrIdeaAmbiguous = ErrIDAmbiguous
)

// ResolveIdeaID returns the idea whose id is prefix, or else the one idea whose id starts with
// the hex prefix.
func (r *InspirationRepository) ResolveIdeaID(ctx context.Context, prefix string) (string, error) {
	return resolveIDPrefix(ctx, r.store, "inspiration_ideas", prefix)
}

// ErrIdeaNotPending is returned when an idea was already decided or does not exist.
var ErrIdeaNotPending = errors.New("inspiration idea is not pending")

// DecideIdea records the principal's decision and reason on a pending idea. The update
// matches only a pending row, so two concurrent decisions cannot both succeed.
func (r *InspirationRepository) DecideIdea(ctx context.Context, id, status, reason string) error {
	res, err := r.store.ExecContext(ctx,
		`UPDATE inspiration_ideas SET status = ?, decision_reason = ?, updated_at = ? WHERE id = ? AND status = 'pending'`,
		status, reason, time.Now().UnixMilli(), id)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrIdeaNotPending
	}
	return nil
}

// RecentDecidedIdeas returns up to limit ideas the principal accepted or rejected, newest
// decision first.
func (r *InspirationRepository) RecentDecidedIdeas(ctx context.Context, limit int) ([]DecidedIdea, error) {
	if r.store == nil || limit <= 0 {
		return nil, nil
	}
	rows, err := r.store.QueryContext(ctx, `
		SELECT title, next_step, status, decision_reason
		  FROM inspiration_ideas
		 WHERE status IN ('accepted', 'rejected')
		 ORDER BY updated_at DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []DecidedIdea
	for rows.Next() {
		var d DecidedIdea
		if err := rows.Scan(&d.Title, &d.NextStep, &d.Status, &d.Reason); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// InspirationDedupCandidate is a recently proposed idea (any status) used to suppress
// rephrased or same-evidence duplicate proposals during reflection.
type InspirationDedupCandidate struct {
	Title        string
	NextStep     string
	EvidenceRefs []string
}

// RecentIdeasForDedup returns all inspiration_ideas created within the last lookbackHours
// (across all statuses: pending, surfaced, accepted, rejected) for duplicate suppression.
func (r *InspirationRepository) RecentIdeasForDedup(ctx context.Context, lookbackHours int) ([]InspirationDedupCandidate, error) {
	if r.store == nil || lookbackHours <= 0 {
		return nil, nil
	}
	cutoffMs := time.Now().Add(-time.Duration(lookbackHours) * time.Hour).UnixMilli()
	rows, err := r.store.QueryContext(ctx, `
		SELECT title, next_step, evidence_json
		  FROM inspiration_ideas
		 WHERE created_at >= ?
		 ORDER BY created_at DESC`, cutoffMs)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []InspirationDedupCandidate
	for rows.Next() {
		var c InspirationDedupCandidate
		var evJSON string
		if err := rows.Scan(&c.Title, &c.NextStep, &evJSON); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(evJSON), &c.EvidenceRefs)
		out = append(out, c)
	}
	return out, rows.Err()
}

// MarkIdeaStatus updates an inspiration idea's lifecycle status ("surfaced", "accepted", "rejected", "expired").
func (r *InspirationRepository) MarkIdeaStatus(ctx context.Context, id, status string) error {
	_, err := r.store.ExecContext(ctx,
		`UPDATE inspiration_ideas SET status = ?, updated_at = ? WHERE id = ?`,
		status, time.Now().UnixMilli(), id)
	return err
}

// CountPendingIdeas returns the number of inspiration_ideas currently in status='pending'.
func (r *InspirationRepository) CountPendingIdeas(ctx context.Context) (int, error) {
	if r.store == nil {
		return 0, nil
	}
	var count int
	err := r.store.QueryRowContext(ctx, `SELECT COUNT(*) FROM inspiration_ideas WHERE status = 'pending'`).Scan(&count)
	return count, err
}

// LastReflectionRequest returns the rendered request text from the most recent completed
// ("ok", "empty", or "unparsed") inspiration_log entry, or "" if none exists.
// Including "unparsed" prevents an unchanged prompt that produced unparseable output from
// re-running on every hourly consolidation tick until the underlying inputs change.
func (r *InspirationRepository) LastReflectionRequest(ctx context.Context) (string, error) {
	if r.store == nil {
		return "", nil
	}
	var req string
	err := r.store.QueryRowContext(ctx, `
		SELECT request FROM inspiration_log
		 WHERE status IN ('ok', 'empty', 'unparsed')
		 ORDER BY updated_at DESC, rowid DESC LIMIT 1`).Scan(&req)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return req, err
}
