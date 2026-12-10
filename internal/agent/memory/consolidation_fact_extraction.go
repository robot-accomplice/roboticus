package memory

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/rs/zerolog/log"

	"kopos/internal/db"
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
			reason = "a turn started; the rest waits for the next idle run"
			break
		}
		sent++
		n, yielded := p.extractUnit(ctx, store, u)
		written += n
		if yielded {
			reason = "a turn started during a request; the request was cancelled"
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
			System:    FactExtractionSystemPrompt,
			User:      FactUnitText(u.at, u.before, u.text, u.after) + PhotoBlock(u.photo),
			MaxTokens: cfg.MaxTokens,
		})
	})
	rec := factLogRow{unit: u, call: call, millis: time.Since(start).Milliseconds(), attempts: u.attempts + 1}

	switch {
	case byTurn:
		rec.status, rec.attempts, yielded = factStatusCancelled, u.attempts, true
	case err != nil:
		rec.status, rec.err = factStatusError, err.Error()
	default:
		facts, strict, parsed := ParseFactReply(call.Response)
		rec.strict = strict
		if !parsed {
			rec.status = factStatusUnparsed
			break
		}
		rec.status, rec.facts = factStatusOK, facts
	}
	written, err = commitFactExtraction(ctx, store, rec)
	switch {
	case errors.Is(err, errFactMessageGone):
		log.Debug().Str("message_id", u.msgID).Msg("fact extraction: message deleted during the request; nothing written")
	case err != nil && rec.status == factStatusOK:
		// The facts did not commit: record the failure, so the message is tried again.
		rec.status, rec.err, rec.facts = factStatusError, "write: "+err.Error(), nil
		if _, rerr := commitFactExtraction(ctx, store, rec); rerr != nil && !errors.Is(rerr, errFactMessageGone) {
			log.Warn().Err(rerr).Str("message_id", u.msgID).Msg("fact extraction: could not record the result")
		}
	case err != nil:
		log.Warn().Err(err).Str("message_id", u.msgID).Msg("fact extraction: could not record the result")
	}
	return written, yielded
}

// errFactMessageGone means the message was deleted (with its session) while its request ran.
var errFactMessageGone = errors.New("message no longer exists")

// commitFactExtraction writes the facts of r and its record in one transaction, and only while the
// message still exists. A session deleted during the request then keeps nothing of it: the session
// delete removes what was written before it, and this check stops what would be written after it.
func commitFactExtraction(ctx context.Context, store *db.Store, r factLogRow) (int, error) {
	err := store.InTx(ctx, func(tx *sql.Tx) error {
		var one int
		switch err := tx.QueryRowContext(ctx, `SELECT 1 FROM session_messages WHERE id = ?`, r.unit.msgID).Scan(&one); {
		case errors.Is(err, sql.ErrNoRows):
			return errFactMessageGone
		case err != nil:
			return err
		}
		for _, f := range r.facts {
			if err := writeExtractedFact(ctx, tx, r.unit, f); err != nil {
				return err
			}
		}
		r.written = len(r.facts)
		return recordFactExtraction(ctx, tx, r)
	})
	if err != nil {
		return 0, err
	}
	return len(r.facts), nil
}

// writeExtractedFact stores one fact: its sentence as an active semantic row dated at the message,
// and its triple in knowledge_facts, linked to the sentence and to the message. The embedding of
// the sentence comes from the embedding backfill step of the same run.
func writeExtractedFact(ctx context.Context, q db.Querier, u factUnit, f ExtractedFact) error {
	sentence := strings.TrimSpace(f.Sentence)
	if until := f.Until(); until != "" {
		sentence += " (until " + until + ")"
	}
	sum := sha256.Sum256([]byte(strings.ToLower(sentence)))
	key := factKeyPrefix + hex.EncodeToString(sum[:8])
	at := u.at.UTC().Format("2006-01-02 15:04:05")
	if _, err := q.ExecContext(ctx,
		`INSERT INTO semantic_memory (id, category, key, value, confidence, provenance, source_label, created_at, updated_at, effective_date)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(category, key) DO UPDATE SET
		   updated_at = MAX(updated_at, excluded.updated_at),
		   effective_date = MAX(COALESCE(effective_date, ''), excluded.effective_date)`,
		db.NewID(), factCategory, key, sentence, factConfidence, string(ProvenanceObserved), u.speaker, at, at, at); err != nil {
		return fmt.Errorf("store fact sentence: %w", err)
	}
	var semID string
	if err := q.QueryRowContext(ctx,
		`SELECT id FROM semantic_memory WHERE category = ? AND key = ?`, factCategory, key).Scan(&semID); err != nil {
		return fmt.Errorf("read fact sentence id: %w", err)
	}
	factID := knowledgeFactID(factSource, u.msgID, f.Subject, f.Predicate, f.Object)
	if _, err := q.ExecContext(ctx,
		`INSERT INTO knowledge_facts (id, subject, relation, object, source_table, source_id, confidence, speaker, valid_until, semantic_id)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, NULLIF(?, ''), ?)
		 ON CONFLICT(id) DO UPDATE SET
		   speaker = excluded.speaker, valid_until = excluded.valid_until,
		   semantic_id = excluded.semantic_id, updated_at = datetime('now')`,
		factID, strings.TrimSpace(f.Subject), strings.TrimSpace(f.Predicate), strings.TrimSpace(f.Object),
		factSource, u.msgID, factConfidence, u.speaker, f.Until(), semID); err != nil {
		return fmt.Errorf("store fact triple: %w", err)
	}
	return nil
}

type factLogRow struct {
	unit     factUnit
	call     FactCall
	facts    []ExtractedFact
	status   string
	attempts int
	strict   bool
	written  int
	millis   int64
	err      string
}

func recordFactExtraction(ctx context.Context, q db.Querier, r factLogRow) error {
	_, err := q.ExecContext(ctx,
		`INSERT INTO fact_extraction_log (message_id, session_id, status, attempts, strict_parse, facts_written, model, request, response, error, duration_ms, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, NULLIF(?, ''), ?, datetime('now'))
		 ON CONFLICT(message_id) DO UPDATE SET
		   status = excluded.status, attempts = excluded.attempts, strict_parse = excluded.strict_parse,
		   facts_written = excluded.facts_written, model = excluded.model, request = excluded.request,
		   response = excluded.response, error = excluded.error, duration_ms = excluded.duration_ms,
		   updated_at = excluded.updated_at`,
		r.unit.msgID, r.unit.sessionID, r.status, r.attempts, r.strict, r.written,
		r.call.Model, r.call.Request, r.call.Response, r.err, r.millis)
	return err
}

// pendingFactUnits returns up to limit principal messages, oldest first, that have no successful
// extraction and fewer than maxAttempts failed ones. A message waits until its exchange is
// finished: its session is closed, or a reply follows it.
// describesImages is whether photo description runs, so fact extraction waits for it.
func (p *ConsolidationPipeline) describesImages(ctx context.Context) bool {
	if !p.FactExtraction.Images || p.ImageDescriber == nil {
		return false
	}
	_, ok, _ := p.ImageDescriber.Model(ctx)
	return ok
}

// pendingFactUnits returns the principal messages that wait for extraction. When waitForImages is
// true, a message with a photo waits until its description is stored or its attempts ran out; the
// description then follows the message text.
func pendingFactUnits(ctx context.Context, store *db.Store, limit, maxAttempts, contextRunes int, waitForImages bool) ([]factUnit, error) {
	rows, err := store.QueryContext(ctx,
		`SELECT m.id, m.session_id, m.content, m.created_at, s.scope_key, COALESCE(l.attempts, 0),
		        COALESCE(d.description, ''), COALESCE(d.model, '')
		   FROM session_messages m
		   JOIN sessions s ON s.id = m.session_id
		   LEFT JOIN fact_extraction_log l ON l.message_id = m.id
		   LEFT JOIN image_description_log d ON d.message_id = m.id AND d.status = '`+imageStatusOK+`'
		  WHERE m.role = 'user' AND TRIM(m.content) <> ''
		    AND (l.message_id IS NULL OR (l.status <> ? AND l.attempts < ?))
		    AND NOT (? AND `+imagePartsSQL+` AND NOT EXISTS (
		          SELECT 1 FROM image_description_log w
		           WHERE w.message_id = m.id AND (w.status = '`+imageStatusOK+`' OR w.attempts >= ?)))
		    AND (s.status <> 'active' OR EXISTS (
		          SELECT 1 FROM session_messages r
		           WHERE r.session_id = m.session_id AND r.role = 'assistant' AND r.created_at >= m.created_at AND r.id <> m.id))
		  ORDER BY m.created_at, m.id
		  LIMIT ?`, factStatusOK, maxAttempts, waitForImages, maxAttempts, limit)
	if err != nil {
		return nil, err
	}
	var units []factUnit
	for rows.Next() {
		var u factUnit
		var atMillis int64
		var desc, descModel string
		if err := rows.Scan(&u.msgID, &u.sessionID, &u.text, &atMillis, &u.speaker, &u.attempts, &desc, &descModel); err != nil {
			_ = rows.Close()
			return nil, err
		}
		u.at = time.UnixMilli(atMillis).UTC()
		if desc != "" {
			u.photo = "described by " + descModel + "\n" + desc
		}
		units = append(units, u)
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range units {
		u := &units[i]
		u.before = neighbourReply(ctx, store, u, "<", "DESC", contextRunes)
		u.after = neighbourReply(ctx, store, u, ">", "ASC", contextRunes)
	}
	return units, nil
}

// neighbourReply returns the message next to u in its session (before or after), cut to n runes,
// when that message is the assistant's; otherwise "".
func neighbourReply(ctx context.Context, store *db.Store, u *factUnit, cmp, order string, n int) string {
	var role, content string
	err := store.QueryRowContext(ctx,
		`SELECT role, content FROM session_messages
		  WHERE session_id = ? AND role IN ('user', 'assistant')
		    AND (created_at `+cmp+` ? OR (created_at = ? AND id `+cmp+` ?))
		  ORDER BY created_at `+order+`, id `+order+` LIMIT 1`,
		u.sessionID, u.at.UnixMilli(), u.at.UnixMilli(), u.msgID).Scan(&role, &content)
	if err != nil || role != "assistant" {
		return ""
	}
	if r := []rune(content); len(r) > n {
		return string(r[:n])
	}
	return content
}

// RunFactExtraction runs only photo description, fact extraction and the embedding backfill, the
// steps a curation run uses to make new facts searchable. It is for tools that measure the step on a store
// copy (scripts/factproto -mode curation); the daemon runs the whole curation (Run).
func (p *ConsolidationPipeline) RunFactExtraction(ctx context.Context, store *db.Store) (images, facts, embedded int) {
	images = p.phaseImageDescription(ctx, store)
	return images, p.phaseFactExtraction(ctx, store), p.phaseEmbeddingBackfill(ctx, store)
}
