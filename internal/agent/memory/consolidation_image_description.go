package memory

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/rs/zerolog/log"

	"kopos/internal/db"
	"kopos/internal/llm"
)

// Photo description (dreaming plan phase 1, issue #32). A photo the principal sends is stored as a
// placeholder in the message text and as image bytes in content_parts_json. Idle curation asks a
// model that reads images to describe each photo; fact extraction then reads the description with
// the message, so the facts a photo shows reach memory like the facts a message states.

// phaseImageDescriptionName names the photo description step in the curation record.
const phaseImageDescriptionName = "image_description"

// ImageDescriptionPrompt is the text part of every photo description request.
const ImageDescriptionPrompt = `Describe this photo so that a personal assistant can recall what it holds later. The principal
sent it. First copy all text you can read, exactly: documents, tickets, bookings, receipts, screens,
signs, labels, with every name, number, date, time and address. Then state what the photo shows: the
place, landmarks, objects, food, activities. Name a place only when text or a well-known landmark
shows it. Do not guess who a person is.`

// imagePartsSQL is true for a session_messages row (alias m) whose stored parts hold an image.
const imagePartsSQL = `(m.content_parts_json LIKE '%"type":"image_base64"%'
	OR m.content_parts_json LIKE '%"type":"image_url"%'
	OR m.content_parts_json LIKE '%"type":"camera_frame"%')`

// image_description_log statuses. A cancelled request is not an attempt.
const (
	imageStatusOK        = "ok"
	imageStatusError     = "error"
	imageStatusCancelled = "cancelled"
)

// ImageRequest is one photo description request: the prompt, the principal's own text, and the
// image parts of one message.
type ImageRequest struct {
	Prompt    string
	Caption   string
	Images    []llm.ContentPart
	MaxTokens int
}

// ImageDescriber describes photos. Model says which model it would use, or why none can read an
// image; curation then records the reason and fact extraction does not wait for descriptions.
type ImageDescriber interface {
	Model(ctx context.Context) (model string, ok bool, reason string)
	DescribeImage(ctx context.Context, req ImageRequest) (FactCall, error)
}

// ServiceImageDescriber describes photos with the LLM service: the maintenance model when it reads
// images, else the enabled vision model.
type ServiceImageDescriber struct {
	LLMSvc *llm.Service
}

func (d *ServiceImageDescriber) Model(ctx context.Context) (string, bool, string) {
	if d.LLMSvc == nil {
		return "", false, "LLM service not available"
	}
	return d.LLMSvc.ImageDescriptionModel(ctx)
}

func (d *ServiceImageDescriber) DescribeImage(ctx context.Context, req ImageRequest) (FactCall, error) {
	model, ok, reason := d.Model(ctx)
	if !ok {
		return FactCall{}, errors.New(reason)
	}
	zero := 0.0
	// APPROVED OFF-PIPELINE LLM CALLER: photo description reads recorded messages during idle
	// curation, as fact extraction does (see ServiceFactExtractor). NoEscalate keeps it on the
	// chosen model: the turn-time vision step and the cloud fallback do not run.
	r := &llm.Request{
		Model:       model,
		AgentRole:   "subagent",
		Messages:    []llm.Message{{Role: "user", ContentParts: imageRequestParts(req)}},
		Temperature: &zero,
		MaxTokens:   req.MaxTokens,
		NoReasoning: true,
		NoEscalate:  true,
	}
	call := FactCall{Model: model, Request: recordedImageRequest(r)}
	resp, err := d.LLMSvc.Complete(ctx, r)
	if err != nil {
		return call, fmt.Errorf("photo description inference failed: %w", err)
	}
	call.Response = resp.Content
	if resp.Model != "" {
		call.Model = resp.Model
	}
	return call, nil
}

// ImageRequestText is the text part of a photo description request: the prompt, then the
// principal's own text when there is any.
func ImageRequestText(req ImageRequest) string {
	if c := strings.TrimSpace(req.Caption); c != "" {
		return req.Prompt + "\n\nThe principal's message with the photo: " + c
	}
	return req.Prompt
}

// imageRequestParts is the text part, then the images.
func imageRequestParts(req ImageRequest) []llm.ContentPart {
	return append([]llm.ContentPart{llm.TextPart(ImageRequestText(req))}, req.Images...)
}

// recordedImageRequest is the request as JSON with each inline image replaced by its sha256. The
// bytes stay in session_messages, so the record names them instead of copying them.
func recordedImageRequest(r *llm.Request) string {
	c := *r
	c.Messages = make([]llm.Message, len(r.Messages))
	for i, m := range r.Messages {
		c.Messages[i] = m
		c.Messages[i].ContentParts = make([]llm.ContentPart, len(m.ContentParts))
		for j, p := range m.ContentParts {
			if p.Data != "" {
				sum := sha256.Sum256([]byte(p.Data))
				p.Data = "sha256:" + hex.EncodeToString(sum[:])
			}
			c.Messages[i].ContentParts[j] = p
		}
	}
	b, _ := json.Marshal(c)
	return string(b)
}

// imageUnit is one principal message with a photo.
type imageUnit struct {
	msgID, sessionID, caption string
	images                    []llm.ContentPart
	attempts                  int
}

// phaseImageDescription describes the photos of principal messages that have no description yet.
// It returns how many messages it described. Like fact extraction, it never runs at the same time
// as a turn.
func (p *ConsolidationPipeline) phaseImageDescription(ctx context.Context, store *db.Store) int {
	cfg := p.FactExtraction
	switch {
	case !cfg.Enabled:
		notePhase(ctx, phaseImageDescriptionName, 0, "disabled by memory.fact_extraction.disabled")
		return 0
	case !cfg.Images:
		notePhase(ctx, phaseImageDescriptionName, 0, "disabled by memory.fact_extraction.images_disabled")
		return 0
	case p.ImageDescriber == nil:
		notePhase(ctx, phaseImageDescriptionName, 0, "no model service: photo description needs a model that reads images")
		return 0
	}
	if _, ok, reason := p.ImageDescriber.Model(ctx); !ok {
		notePhase(ctx, phaseImageDescriptionName, 0, reason)
		return 0
	}
	units, err := pendingImageUnits(ctx, store, cfg.UnitsPerRun, cfg.MaxAttempts)
	if err != nil {
		log.Warn().Err(err).Msg("photo description: could not read pending messages")
		notePhase(ctx, phaseImageDescriptionName, 0, "could not read pending messages: "+err.Error())
		return 0
	}
	if len(units) == 0 {
		notePhase(ctx, phaseImageDescriptionName, 0, "no photo waits for a description")
		return 0
	}
	described, reason := 0, ""
	for _, u := range units {
		if p.turnBusy() {
			reason = "a turn started; the rest waits for the next idle run"
			break
		}
		ok, yielded := p.describeUnit(ctx, store, u)
		if ok {
			described++
		}
		if yielded {
			reason = "a turn started during a request; the request was cancelled"
			break
		}
	}
	if described == 0 && reason == "" {
		reason = "no description returned (see image_description_log)"
	}
	notePhase(ctx, phaseImageDescriptionName, len(units), reason)
	return described
}

// describeUnit describes the photos of one message and records the result.
func (p *ConsolidationPipeline) describeUnit(ctx context.Context, store *db.Store, u imageUnit) (described, yielded bool) {
	cfg := p.FactExtraction
	var call FactCall
	var err error
	start := time.Now()
	byTurn := p.yieldingCall(ctx, cfg.TurnPoll, func(reqCtx context.Context) {
		call, err = p.ImageDescriber.DescribeImage(reqCtx, ImageRequest{
			Prompt: ImageDescriptionPrompt, Caption: u.caption, Images: u.images, MaxTokens: cfg.ImageMaxTokens,
		})
	})
	rec := imageLogRow{unit: u, call: call, millis: time.Since(start).Milliseconds(), attempts: u.attempts + 1}
	desc := strings.TrimSpace(call.Response)
	switch {
	case byTurn:
		rec.status, rec.attempts, yielded = imageStatusCancelled, u.attempts, true
	case err != nil:
		rec.status, rec.err = imageStatusError, err.Error()
	case desc == "":
		rec.status, rec.err = imageStatusError, "empty description"
	default:
		rec.status, rec.description = imageStatusOK, desc
	}
	switch err := commitImageDescription(ctx, store, rec); {
	case errors.Is(err, errFactMessageGone):
		log.Debug().Str("message_id", u.msgID).Msg("photo description: message deleted during the request; nothing written")
		return false, yielded
	case err != nil:
		log.Warn().Err(err).Str("message_id", u.msgID).Msg("photo description: could not record the result")
		return false, yielded
	}
	return rec.status == imageStatusOK, yielded
}

type imageLogRow struct {
	unit        imageUnit
	call        FactCall
	status      string
	attempts    int
	description string
	millis      int64
	err         string
}

// commitImageDescription records r while the message still exists. A new description also clears
// the message's fact extraction record, so its facts are extracted again with the description.
func commitImageDescription(ctx context.Context, store *db.Store, r imageLogRow) error {
	return store.InTx(ctx, func(tx *sql.Tx) error {
		var one int
		switch err := tx.QueryRowContext(ctx, `SELECT 1 FROM session_messages WHERE id = ?`, r.unit.msgID).Scan(&one); {
		case errors.Is(err, sql.ErrNoRows):
			return errFactMessageGone
		case err != nil:
			return err
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO image_description_log (message_id, session_id, status, attempts, description, model, request, response, error, duration_ms, updated_at)
			 VALUES (?, ?, ?, ?, NULLIF(?, ''), ?, ?, ?, NULLIF(?, ''), ?, datetime('now'))
			 ON CONFLICT(message_id) DO UPDATE SET
			   status = excluded.status, attempts = excluded.attempts, description = excluded.description,
			   model = excluded.model, request = excluded.request, response = excluded.response,
			   error = excluded.error, duration_ms = excluded.duration_ms, updated_at = excluded.updated_at`,
			r.unit.msgID, r.unit.sessionID, r.status, r.attempts, r.description, r.call.Model, r.call.Request,
			r.call.Response, r.err, r.millis); err != nil {
			return fmt.Errorf("record photo description: %w", err)
		}
		if r.status != imageStatusOK {
			return nil
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM fact_extraction_log WHERE message_id = ?`, r.unit.msgID)
		return err
	})
}

func pendingImageUnits(ctx context.Context, store *db.Store, limit, maxAttempts int) ([]imageUnit, error) {
	rows, err := store.QueryContext(ctx,
		`SELECT m.id, m.session_id, m.content_parts_json, COALESCE(l.attempts, 0)
		   FROM session_messages m
		   LEFT JOIN image_description_log l ON l.message_id = m.id
		  WHERE m.role = 'user' AND `+imagePartsSQL+`
		    AND (l.message_id IS NULL OR (l.status <> ? AND l.attempts < ?))
		  ORDER BY m.created_at, m.id
		  LIMIT ?`, imageStatusOK, maxAttempts, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var units []imageUnit
	for rows.Next() {
		var u imageUnit
		var partsJSON string
		if err := rows.Scan(&u.msgID, &u.sessionID, &partsJSON, &u.attempts); err != nil {
			return nil, err
		}
		var parts []llm.ContentPart
		if err := json.Unmarshal([]byte(partsJSON), &parts); err != nil {
			log.Warn().Err(err).Str("message_id", u.msgID).Msg("photo description: stored parts do not parse")
			continue
		}
		u.images = llm.PerceivableMediaParts(parts)
		for _, part := range parts {
			if part.Type == llm.ContentPartText {
				u.caption = strings.TrimSpace(u.caption + " " + part.Text)
			}
		}
		if len(u.images) > 0 {
			units = append(units, u)
		}
	}
	return units, rows.Err()
}

// yieldingCall runs call with a context that is cancelled when a turn starts, checked every poll.
// It reports whether a turn cancelled it.
func (p *ConsolidationPipeline) yieldingCall(ctx context.Context, poll time.Duration, call func(context.Context)) bool {
	reqCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	var byTurn bool
	done := make(chan struct{})
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		t := time.NewTicker(poll)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-t.C:
				if p.turnBusy() {
					byTurn = true
					cancel()
					return
				}
			}
		}
	}()
	call(reqCtx)
	close(done)
	<-stopped
	return byTurn
}
