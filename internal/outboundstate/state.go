// Package outboundstate shapes the outbound write queue for the operator surfaces. The HTTP routes
// and the WebSocket snapshot both read the queue, so the wire shape is defined once here rather
// than in either of them, and internal/db keeps no knowledge of how the queue is presented.
package outboundstate

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"roboticus/internal/db"
)

// DefaultPruneAge is how old a succeeded write must be before a prune that names no age removes it.
// A week is long enough that an operator investigating last week's delivery still finds the row.
const DefaultPruneAge = 7 * 24 * time.Hour

// Write is one queued write as an operator surface reports it.
type Write struct {
	ID             string `json:"id"`
	Target         string `json:"target"`
	Payload        string `json:"payload"`
	IdempotencyKey string `json:"idempotency_key,omitempty"`
	Status         string `json:"status"`
	Attempts       int    `json:"attempts"`
	MaxAttempts    int    `json:"max_attempts"`
	NextRetryAt    string `json:"next_retry_at"`
	LastError      string `json:"last_error,omitempty"`
	CreatedAt      string `json:"created_at"`
}

// Attempt is one row of the per-write attempt trail.
type Attempt struct {
	WriteID   string `json:"write_id"`
	AttemptNo int    `json:"attempt_no"`
	Outcome   string `json:"outcome"`
	Error     string `json:"error,omitempty"`
	CreatedAt string `json:"created_at"`
}

// QueueView is one status listed, with the whole-queue counts beside it so an operator reading the
// dead-letter list sees at once whether anything is still moving.
type QueueView struct {
	Status          string           `json:"status"`
	Writes          []Write          `json:"writes"`
	Counts          map[string]int64 `json:"counts"`
	DeadLetterCount int64            `json:"dead_letter_count"`
	OldestDeadAt    string           `json:"oldest_dead_letter_at,omitempty"`
}

// ErrUnknownStatus is reported when a caller asks for a status the queue does not use.
var ErrUnknownStatus = db.ErrUnknownOutboundStatus

func toWrite(w db.OutboundWrite) Write {
	return Write{
		ID: w.ID, Target: w.Target, Payload: w.Payload, IdempotencyKey: w.IdempotencyKey,
		Status: w.Status, Attempts: w.Attempts, MaxAttempts: w.MaxAttempts,
		NextRetryAt: db.EpochMsText(&w.NextRetryAt), LastError: w.LastError, CreatedAt: db.EpochMsText(&w.CreatedAt),
	}
}

// ReadQueue lists one status and reports the queue counts. A store that has not run the migration
// reads as an empty queue, not an error: the surface is informational and must not fail a dashboard
// on a database that simply has no outbound queue yet.
func ReadQueue(ctx context.Context, store *db.Store, status string, limit int) (QueueView, error) {
	view := QueueView{Status: status, Writes: []Write{}, Counts: map[string]int64{}}
	if store == nil {
		return view, nil
	}
	repo := db.NewOutboundWriteRepository(store)
	writes, err := repo.ListByStatus(ctx, status, limit)
	if err != nil {
		if db.IsMissingRelation(err) {
			return view, nil
		}
		return QueueView{}, err
	}
	for _, w := range writes {
		view.Writes = append(view.Writes, toWrite(w))
	}
	counts, err := repo.Counts(ctx)
	if err != nil {
		return QueueView{}, err
	}
	view.Counts = counts
	count, oldest, err := repo.DeadLetterSummary(ctx)
	if err != nil {
		return QueueView{}, err
	}
	view.DeadLetterCount = count
	view.OldestDeadAt = oldest
	return view, nil
}

// ReadAttempts returns the attempt trail of one write. The trail is the record of what the target
// said on each try, so it is the first thing an operator reads before replaying a dead letter.
func ReadAttempts(ctx context.Context, store *db.Store, id string) ([]Attempt, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, errors.New("write id is required")
	}
	if store == nil {
		return []Attempt{}, nil
	}
	rows, err := db.NewOutboundWriteRepository(store).Attempts(ctx, id)
	if err != nil {
		if db.IsMissingRelation(err) {
			return []Attempt{}, nil
		}
		return nil, err
	}
	attempts := []Attempt{}
	for _, a := range rows {
		attempts = append(attempts, Attempt{
			WriteID: a.WriteID, AttemptNo: a.AttemptNo, Outcome: a.Outcome,
			Error: a.Error, CreatedAt: db.EpochMsText(&a.CreatedAt),
		})
	}
	return attempts, nil
}

// Replay returns one dead-lettered write to pending so a worker picks it up again. A write that is
// not dead-lettered is reported as not found rather than silently reset, because resetting a live
// write would let the target be written twice.
func Replay(ctx context.Context, store *db.Store, id string, now time.Time) (map[string]any, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, errors.New("write id is required")
	}
	if store == nil {
		return nil, errors.New("outbound queue database unavailable")
	}
	replayed, err := db.NewOutboundWriteRepository(store).ReplayDeadLetter(ctx, id, now)
	if err != nil {
		return nil, err
	}
	if replayed == 0 {
		return nil, sql.ErrNoRows
	}
	return map[string]any{
		"id":     id,
		"status": db.OutboundPending,
		"note":   "dead-lettered write reset to pending; the outbound worker will retry it against its target",
	}, nil
}

// PruneSucceeded removes succeeded writes older than the given age. Dead-lettered writes are the
// audit trail of a write that never landed, so no age expires them: the prune is status-guarded in
// the repository, not here.
func PruneSucceeded(ctx context.Context, store *db.Store, olderThan time.Duration, now time.Time) (map[string]any, error) {
	if store == nil {
		return nil, errors.New("outbound queue database unavailable")
	}
	if olderThan <= 0 {
		olderThan = DefaultPruneAge
	}
	removed, err := db.NewOutboundWriteRepository(store).PruneSucceeded(ctx, now.Add(-olderThan))
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"removed":          removed,
		"older_than_hours": int(olderThan.Hours()),
		"note":             "only succeeded writes are pruned; dead-lettered writes are retained as the audit trail",
	}, nil
}
