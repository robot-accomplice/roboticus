package memory

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/rs/zerolog/log"

	"roboticus/internal/db"
)

// phaseFactExtractionName names the fact extraction step in the curation record.
const phaseFactExtractionName = "fact_extraction"

// Fact rows: the searchable sentence is a semantic row of this category. Its key is a hash of the
// sentence, so the same fact stated twice is one row (UNIQUE(category, key)); the later statement
// moves its date forward.
const (
	factCategory   = "fact"
	factKeyPrefix  = "fact:"
	factConfidence = 0.8
	factSource     = "session_messages"
)

// fact_extraction_log statuses.
const (
	factStatusOK        = "ok"
	factStatusError     = "error"
	factStatusUnparsed  = "unparsed"
	factStatusCancelled = "cancelled"
)

// factUnit is one principal message with the assistant messages around it.
type factUnit struct {
	msgID, sessionID, speaker, text, before, after, photo string
	at                                                    time.Time
	attempts                                              int
}

// phaseFactExtraction sends principal messages that have no extracted facts yet to the fact
// extractor and stores the facts it returns. It returns how many facts it wrote.
//
// It never runs at the same time as a turn: it stops before a message when a turn is in flight,
// and cancels a running request when one starts (principal, 2026-12-09). A cancelled message is
// sent again in a later run and the cancel does not count as an attempt.
func (p *ConsolidationPipeline) phaseFactExtraction(ctx context.Context, store *db.Store) int {
	cfg := p.FactExtraction
	if !cfg.Enabled {
		notePhase(ctx, phaseFactExtractionName, 0, "disabled by memory.fact_extraction.disabled")
		return 0
	}
	if p.FactExtractor == nil {
		notePhase(ctx, phaseFactExtractionName, 0, "no model service: fact extraction needs the maintenance model")
		return 0
	}
	if p.turnBusy() {
		notePhase(ctx, phaseFactExtractionName, 0, consolidationYieldedRestReason)
		return 0
	}
	units, err := pendingFactUnits(ctx, store, cfg.UnitsPerRun, cfg.MaxAttempts, cfg.ContextRunes, p.describesImages(ctx))
	if err != nil {
		log.Warn().Err(err).Msg("fact extraction: could not read pending messages")
		notePhase(ctx, phaseFactExtractionName, 0, "could not read pending messages: "+err.Error())
		return 0
	}
	if len(units) == 0 {
		notePhase(ctx, phaseFactExtractionName, 0, "no principal message waits for extraction")
		return 0
	}

	written, sent := 0, 0
	reason := ""
	for _, u := range units {
		if p.turnBusy() {
			reason = consolidationYieldedRestReason
			break
		}
		sent++
		n, yielded := p.extractUnit(ctx, store, u)
		written += n
		if yielded {
			reason = consolidationYieldedCancelReason
			break
		}
	}
	if written == 0 && reason == "" {
		reason = fmt.Sprintf("%d messages sent, no fact stated or no reply parsed (see fact_extraction_log)", sent)
	}
	notePhase(ctx, phaseFactExtractionName, len(units), reason)
	return written
}

func (p *ConsolidationPipeline) turnBusy() bool {
	return p.TurnBusy != nil && p.TurnBusy()
}

// extractUnit sends one unit, stores its facts and records the result. yielded is true when the
// request was cancelled because a turn started.
func (p *ConsolidationPipeline) extractUnit(ctx context.Context, store *db.Store, u factUnit) (written int, yielded bool) {
	cfg := p.FactExtraction
	var call FactCall
	var err error
	start := time.Now()
	byTurn := p.yieldingCall(ctx, cfg.TurnPoll, func(reqCtx context.Context) {
		call, err = p.FactExtractor.ExtractFacts(reqCtx, FactRequest{
			System:    factPrompt(u),
			User:      FactUnitText(u.at, u.before, u.text, u.after) + PhotoBlock(u.photo),
			MaxTokens: cfg.MaxTokens,
			Caller:    "memory_fact_extraction",
		})
	})
	rec := factLogRow{unit: u, call: call, millis: time.Since(start).Milliseconds(), attempts: u.attempts + 1}

	switch {
	case byTurn:
		rec.status, rec.attempts, yielded = factStatusCancelled, u.attempts, true
	case err != nil:
		rec.status, rec.err = factStatusError, err.Error()
	default:
		rec.facts, rec.strict, rec.status, rec.err = readFactReply(call.Response)
	}
	written, err = commitFactExtraction(ctx, store, rec)
	switch {
	case errors.Is(err, db.ErrMessageGone):
		log.Debug().Str("message_id", u.msgID).Msg("fact extraction: message deleted during the request; nothing written")
	case err != nil && rec.status == factStatusOK:
		// The facts did not commit: record the failure, so the message is tried again.
		rec.status, rec.err, rec.facts = factStatusError, "write: "+err.Error(), nil
		if _, rerr := commitFactExtraction(ctx, store, rec); rerr != nil && !errors.Is(rerr, db.ErrMessageGone) {
			log.Warn().Err(rerr).Str("message_id", u.msgID).Msg("fact extraction: could not record the result")
		}
	case err != nil:
		log.Warn().Err(err).Str("message_id", u.msgID).Msg("fact extraction: could not record the result")
	}
	return written, yielded
}

// commitFactExtraction writes the facts of r and its record, and only while the message still
// exists (db.ErrMessageGone otherwise). It returns how many facts it wrote.
func commitFactExtraction(ctx context.Context, store *db.Store, r factLogRow) (int, error) {
	facts := make([]db.StoredFact, 0, len(r.facts))
	for _, f := range r.facts {
		facts = append(facts, storedFact(r.unit, f))
	}
	rec := db.FactExtractionRecord{
		MessageID: r.unit.msgID, SessionID: r.unit.sessionID, Speaker: r.unit.speaker, Status: r.status,
		At: r.unit.at.UTC().Format("2006-01-02 15:04:05"), Attempts: r.attempts, Strict: r.strict,
		Model: r.call.Model, Request: r.call.Request, Response: r.call.Response, Error: r.err, Millis: r.millis,
	}
	if err := db.NewFactRepository(store).CommitFactExtraction(ctx, rec, facts); err != nil {
		return 0, err
	}
	return len(facts), nil
}

// storedFact is one extracted fact as it is written: its sentence as an observed semantic row
// keyed by a hash of the sentence (the same fact stated twice is one row), and its triple, linked
// to the sentence and to the message. The embedding of the sentence comes from the embedding
// backfill step of the same run.
func storedFact(u factUnit, f ExtractedFact) db.StoredFact {
	sentence := strings.TrimSpace(f.Sentence)
	if until := f.Until(); until != "" {
		sentence += " (until " + until + ")"
	}
	sum := sha256.Sum256([]byte(strings.ToLower(sentence)))
	return db.StoredFact{
		Category: factCategory, Key: factKeyPrefix + hex.EncodeToString(sum[:8]), Sentence: sentence,
		Provenance: string(ProvenanceObserved), Confidence: factConfidence,
		FactID:  knowledgeFactID(factSource, u.msgID, f.Subject, f.Predicate, f.Object),
		Subject: strings.TrimSpace(f.Subject), Relation: strings.TrimSpace(f.Predicate), Object: strings.TrimSpace(f.Object),
		SourceTable: factSource, ValidUntil: f.Until(),
	}
}

type factLogRow struct {
	unit     factUnit
	call     FactCall
	facts    []ExtractedFact
	status   string
	attempts int
	strict   bool
	millis   int64
	err      string
}

// describesImages is whether photo description runs, so fact extraction waits for it.
func (p *ConsolidationPipeline) describesImages(ctx context.Context) bool {
	if !p.FactExtraction.Images || p.ImageDescriber == nil || p.turnBusy() {
		return false
	}
	_, ok, _ := p.ImageDescriber.Model(ctx)
	return ok
}

// pendingFactUnits returns the principal messages that wait for extraction (db.PendingFactUnits),
// with the assistant messages around each and the description of its photo.
func pendingFactUnits(ctx context.Context, store *db.Store, limit, maxAttempts, contextRunes int, waitForImages bool) ([]factUnit, error) {
	repo := db.NewFactRepository(store)
	pending, err := repo.PendingFactUnits(ctx, limit, maxAttempts, waitForImages)
	if err != nil {
		return nil, err
	}
	units := make([]factUnit, 0, len(pending))
	for _, pu := range pending {
		u := factUnit{msgID: pu.MessageID, sessionID: pu.SessionID, speaker: pu.Speaker, text: pu.Text,
			at: time.UnixMilli(pu.AtMillis).UTC(), attempts: pu.Attempts}
		if pu.PhotoDescription != "" {
			u.photo = "described by " + pu.PhotoModel + "\n" + pu.PhotoDescription
		}
		u.before = neighbourReply(ctx, repo, &u, true, contextRunes)
		u.after = neighbourReply(ctx, repo, &u, false, contextRunes)
		units = append(units, u)
	}
	return units, nil
}

// neighbourReply returns the message next to u in its session (before or after), cut to n runes,
// when that message is the assistant's; otherwise "".
func neighbourReply(ctx context.Context, repo *db.FactRepository, u *factUnit, before bool, n int) string {
	role, content, ok, err := repo.NeighbourMessage(ctx, u.sessionID, u.msgID, u.at.UnixMilli(), before)
	if err != nil || !ok || role != "assistant" {
		return ""
	}
	if r := []rune(content); len(r) > n {
		return string(r[:n])
	}
	return content
}

// FactRun is what RunFactExtraction did.
type FactRun struct{ Images, Facts, Entities, Summaries, RepliesRetired, Embedded int }

// RunFactExtraction runs only photo description, fact extraction, entity typing, episode
// summaries, reply retirement and the embedding backfill: the steps a curation run uses to make new facts searchable. It is for tools
// that measure the step on a store copy (scripts/factproto -mode curation); the daemon runs the
// whole curation (Run).
func (p *ConsolidationPipeline) RunFactExtraction(ctx context.Context, store *db.Store) FactRun {
	var r FactRun
	r.Images = p.phaseImageDescription(ctx, store)
	r.Facts = p.phaseFactExtraction(ctx, store)
	r.Entities = p.phaseEntities(ctx, store)
	r.Summaries = p.phaseEpisodeSummaries(ctx, store)
	r.RepliesRetired = p.phaseRetireReplies(ctx, store)
	r.Embedded = p.phaseEmbeddingBackfill(ctx, store)
	return r
}

// factPrompt is the photo prompt for a message with a described photo, else the measured prompt.
func factPrompt(u factUnit) string {
	if u.photo != "" {
		return FactExtractionPhotoPrompt
	}
	return FactExtractionSystemPrompt
}
