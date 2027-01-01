// Code organization: memory candidates held for operator review (KOP-311 item 2), part of package
// memory.
package memory

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/rs/zerolog/log"

	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/redact"
)

// Review layers: the permanent store a held candidate goes to when the operator approves it.
const (
	ReviewLayerSemantic   = "semantic"
	ReviewLayerProcedural = "procedural"
)

// Review origins: the write path that held the candidate. Approval routes by origin, so an approved
// candidate lands exactly where it would have landed without the hold.
const (
	ReviewOriginTurnKnowledge  = "turn_knowledge"
	ReviewOriginSessionSummary = "session_summary"
	ReviewOriginConsolidation  = "consolidation"
	ReviewOriginDistillation   = "distillation"
)

// Review statuses.
const (
	ReviewPending  = "pending"
	ReviewApproved = "approved"
	ReviewRejected = "rejected"
)

// ReviewCandidate is a semantic or procedural memory candidate made from text that an outside
// author wrote. It waits in memory_review_queue, is never recalled, and enters memory only when
// the operator approves it.
type ReviewCandidate struct {
	ID              string
	Layer           string
	Origin          string
	Category        string // semantic category; empty for a procedure
	Key             string // semantic key, or the procedure name
	Value           string
	Provenance      Provenance
	Scopes          []db.Scope
	UntrustedSource string // the tool whose output the text came from
	Status          string
	DecidedBy       string
	DecisionReason  string
	DecidedAt       int64 // epoch ms; 0 when undecided
	CreatedAt       int64 // epoch ms
}

// ErrReviewNotPending is returned when a decision names a candidate that is not waiting.
var ErrReviewNotPending = errors.New("memory review: candidate is not pending")

// holdForReview queues a candidate instead of writing it to permanent memory. Credentials are
// scrubbed here, as the permanent sinks scrub them, so the queue never holds a value the sink
// would have removed.
func (mm *Manager) holdForReview(ctx context.Context, c ReviewCandidate) {
	holdCandidate(ctx, mm.store, c)
}

// holdCandidate is holdForReview for a caller that holds a store, not a Manager (consolidation).
func holdCandidate(ctx context.Context, store *db.Store, c ReviewCandidate) {
	if store == nil {
		return
	}
	c.Key, _ = redact.Credentials(c.Key)
	c.Value, _ = redact.Credentials(c.Value)
	var scopesJSON string
	if len(c.Scopes) > 0 {
		b, err := json.Marshal(c.Scopes)
		if err != nil {
			log.Warn().Err(err).Msg("memory review: scopes not encodable, candidate dropped")
			return
		}
		scopesJSON = string(b)
	}
	id := db.NewID()
	if err := db.NewMemoryReviewRepository(store).Insert(ctx, db.MemoryReviewRow{
		ID: id, Layer: c.Layer, Origin: c.Origin, Category: c.Category, Key: c.Key, Value: c.Value,
		Provenance: string(c.Provenance), ScopesJSON: scopesJSON, UntrustedSource: c.UntrustedSource,
	}); err != nil {
		log.Warn().Err(err).Str("origin", c.Origin).Msg("memory review: failed to hold candidate")
		return
	}
	log.Info().Str("review_id", id).Str("layer", c.Layer).Str("origin", c.Origin).
		Str("untrusted_source", c.UntrustedSource).
		Msg("memory candidate from outside-author text held for review, not written")
}

// ListReviewCandidates returns the candidates with the given status, oldest first. An empty status
// lists every candidate.
func (mm *Manager) ListReviewCandidates(ctx context.Context, status string) ([]ReviewCandidate, error) {
	rows, err := db.NewMemoryReviewRepository(mm.store).List(ctx, status)
	if err != nil {
		return nil, core.WrapError(core.ErrDatabase, "memory review list", err)
	}
	out := make([]ReviewCandidate, 0, len(rows))
	for _, row := range rows {
		c, err := reviewCandidateFromRow(row)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, nil
}

func reviewCandidateFromRow(row db.MemoryReviewRow) (ReviewCandidate, error) {
	c := ReviewCandidate{
		ID: row.ID, Layer: row.Layer, Origin: row.Origin, Category: row.Category, Key: row.Key, Value: row.Value,
		Provenance: Provenance(row.Provenance), UntrustedSource: row.UntrustedSource, Status: row.Status,
		DecidedBy: row.DecidedBy, DecisionReason: row.DecisionReason,
		DecidedAt: row.DecidedAt, CreatedAt: row.CreatedAt,
	}
	if row.ScopesJSON != "" {
		if err := json.Unmarshal([]byte(row.ScopesJSON), &c.Scopes); err != nil {
			return c, fmt.Errorf("memory review %s: scopes unreadable: %w", c.ID, err)
		}
	}
	return c, nil
}

func (mm *Manager) pendingReviewCandidate(ctx context.Context, id string) (ReviewCandidate, error) {
	row, err := db.NewMemoryReviewRepository(mm.store).Get(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return ReviewCandidate{}, fmt.Errorf("memory review: no candidate %q", id)
	}
	if err != nil {
		return ReviewCandidate{}, core.WrapError(core.ErrDatabase, "memory review read", err)
	}
	c, err := reviewCandidateFromRow(row)
	if err != nil {
		return c, err
	}
	if c.Status != ReviewPending {
		return c, fmt.Errorf("%w: %s is %s", ErrReviewNotPending, id, c.Status)
	}
	return c, nil
}

// ApproveReviewCandidate writes a held candidate to the store it was held from, then records the
// decision. The write goes first: a decision is recorded only for a candidate that landed.
func (mm *Manager) ApproveReviewCandidate(ctx context.Context, id, decidedBy string) error {
	c, err := mm.pendingReviewCandidate(ctx, id)
	if err != nil {
		return err
	}
	switch {
	case c.Layer == ReviewLayerSemantic && c.Origin == ReviewOriginConsolidation:
		_, err = upsertPromotedSemantic(ctx, mm.store, c.Category, c.Key, c.Value, c.Scopes)
	case c.Layer == ReviewLayerSemantic:
		err = mm.writeSemanticMemory(ctx, c.Category, c.Key, c.Value, c.Provenance)
	case c.Layer == ReviewLayerProcedural:
		err = mm.storeProceduralMemory(ctx, c.Key, c.Value, c.Provenance)
	default:
		err = fmt.Errorf("memory review %s: unknown layer %q", id, c.Layer)
	}
	if err != nil {
		return fmt.Errorf("memory review %s: write failed, candidate stays pending: %w", id, err)
	}
	return mm.decideReview(ctx, id, ReviewApproved, decidedBy, "")
}

// RejectReviewCandidate records that the operator kept a held candidate out of memory.
func (mm *Manager) RejectReviewCandidate(ctx context.Context, id, decidedBy, reason string) error {
	if _, err := mm.pendingReviewCandidate(ctx, id); err != nil {
		return err
	}
	return mm.decideReview(ctx, id, ReviewRejected, decidedBy, reason)
}

func (mm *Manager) decideReview(ctx context.Context, id, status, decidedBy, reason string) error {
	ok, err := db.NewMemoryReviewRepository(mm.store).Decide(ctx, id, status, decidedBy, reason)
	if err != nil {
		return core.WrapError(core.ErrDatabase, "memory review decide", err)
	}
	if !ok {
		return fmt.Errorf("%w: %s was decided by another caller", ErrReviewNotPending, id)
	}
	log.Info().Str("review_id", id).Str("status", status).Str("decided_by", decidedBy).Msg("memory review decided")
	return nil
}

// markEpisodicUntrusted records that an episodic row was made from outside-author text, so the
// consolidation that promotes it holds the group for review. It runs in the writer's transaction.
func markEpisodicUntrusted(ctx context.Context, tx *sql.Tx, episodicID, source string) error {
	return db.NewMemoryReviewRepository(tx).MarkEpisodicUntrusted(ctx, episodicID, source)
}

// episodicUntrustedSources returns the outside-author source of each listed episodic row that has
// one. A row with no entry was not made from outside-author text.
func episodicUntrustedSources(ctx context.Context, store *db.Store, ids []string) (map[string]string, error) {
	out, err := db.NewMemoryReviewRepository(store).EpisodicUntrustedSources(ctx, ids)
	if err != nil {
		return nil, core.WrapError(core.ErrDatabase, "episodic untrusted lookup", err)
	}
	return out, nil
}

// UntrustedTagPrefix marks a working-memory entry written in a turn that read outside-author text.
// The tag carries the source tool. A model can add such a tag, which only holds more for review;
// it cannot remove the one the framework adds.
const UntrustedTagPrefix = "untrusted:"

// UntrustedTag returns the working-memory tag for an outside-author source.
func UntrustedTag(source string) string { return UntrustedTagPrefix + source }

// UntrustedSourceFromTags returns the source named by the first untrusted tag, or "".
func UntrustedSourceFromTags(tags []string) string {
	for _, t := range tags {
		if src, ok := strings.CutPrefix(t, UntrustedTagPrefix); ok && src != "" {
			return src
		}
	}
	return ""
}
