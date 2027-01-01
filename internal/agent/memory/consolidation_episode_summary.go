package memory

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/rs/zerolog/log"

	"roboticus/internal/core"
	"roboticus/internal/db"
)

// phaseEpisodeSummaryName names the episode summary step in the curation record.
const (
	phaseEpisodeSummaryName          = "episode_summary"
	consolidationYieldedRestReason   = "a turn started; the rest waits for the next idle run"
	consolidationYieldedCancelReason = "a turn started during a request; the request was cancelled"
)

// episodeSummaryImportance is the importance of a summary row: the value the post-turn reflection
// gave an active episode (episodeMemoryDisposition), so the summary decays as the episode did.
const episodeSummaryImportance = 8

// EpisodeSummaryPrompt is the system message of an episode summary request. It is a separate request
// from fact extraction: each change to the extraction prompt so far changed how the model worded
// the facts, and recall fell (docs/decisions/2026-12-09-fact-extraction-model.md).
const EpisodeSummaryPrompt = `You write the record of one turn of a conversation between the principal and their personal assistant, for the assistant's long-term memory.
The turn is the principal's message and the assistant's reply. Lines starting with "Earlier " are earlier messages of the same sitting. They are context only: use them to make the record complete, never record them.
Return only JSON, with no other text:
{"request":"...","answer":"...","commitments":["..."],"open":["..."]}
- request: what the principal asked or said, in one line that is complete on its own. When the message refers to something ("it", "the ride", "that one"), name it from the earlier messages.
- answer: what the assistant answered or did, in one line, with the names, dates, times and numbers it gave.
- commitments: each thing the assistant said it will do later, with the time when it gave one. [] when none.
- open: each question the turn left open. [] when none.
Write dates as dates (2026-12-12), never as "tomorrow" or "on Friday". The message date is given.
Return {"skip":true} only for small talk: the message is a greeting, thanks or "okay", and the reply gives no information. A request, a plan, news of what happened, a choice or a correction is always worth a record, even when the reply only asks a question back.`

// EpisodeRecord is the model's record of one turn.
type EpisodeRecord struct {
	Skip        bool     `json:"skip,omitempty"`
	Request     string   `json:"request"`
	Answer      string   `json:"answer"`
	Commitments []string `json:"commitments"`
	Open        []string `json:"open"`
}

// ParseEpisodeRecord reads the model's reply. A code fence or prose around the JSON object is
// accepted, as for fact extraction. ok is false when no object parses, or when the record is not a
// skip and has no request.
func ParseEpisodeRecord(content string) (EpisodeRecord, bool) {
	var s EpisodeRecord
	if json.Unmarshal([]byte(strings.TrimSpace(content)), &s) != nil {
		m := factReplyObject.FindString(content)
		if m == "" || json.Unmarshal([]byte(m), &s) != nil {
			return EpisodeRecord{}, false
		}
	}
	s.Request, s.Answer = oneLine(s.Request), oneLine(s.Answer)
	s.Commitments, s.Open = nonEmptyLines(s.Commitments), nonEmptyLines(s.Open)
	return s, s.Skip || s.Request != ""
}

// Text is the searchable text of the record: "Asked: ... Answered: ... Committed: ... Open: ...",
// with the empty parts left out.
func (s EpisodeRecord) Text() string {
	parts := []string{"Asked: " + s.Request}
	if s.Answer != "" {
		parts = append(parts, "Answered: "+s.Answer)
	}
	if len(s.Commitments) > 0 {
		parts = append(parts, "Committed: "+strings.Join(s.Commitments, "; "))
	}
	if len(s.Open) > 0 {
		parts = append(parts, "Open: "+strings.Join(s.Open, "; "))
	}
	return strings.Join(parts, " | ")
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

func nonEmptyLines(in []string) []string {
	var out []string
	for _, s := range in {
		if s = oneLine(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// EpisodeSummaryText is the user message of an episode summary request: the message date, the
// earlier messages of the sitting, then the turn. Each message is cut to n runes.
func EpisodeSummaryText(at time.Time, earlier []db.ContextMessage, principal, reply string, n int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Message date: %s\n", at.Format("2006-01-02 (Monday)"))
	for _, m := range earlier {
		who := "principal"
		if m.Role == "assistant" {
			who = "assistant"
		}
		fmt.Fprintf(&b, "Earlier %s: %s\n", who, oneLine(cutRunes(m.Content, n)))
	}
	fmt.Fprintf(&b, "Principal: %s\nAssistant: %s", oneLine(cutRunes(principal, n)), oneLine(cutRunes(reply, n)))
	return b.String()
}

func cutRunes(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

// phaseEpisodeSummaries writes the record of each finished turn that has none yet (dreaming plan
// F2): what the principal asked, what the assistant answered, what it committed to, what is still
// open. It runs after fact extraction and yields to a turn as fact extraction does. It returns
// how many records it wrote.
func (p *ConsolidationPipeline) phaseEpisodeSummaries(ctx context.Context, store *db.Store) int {
	cfg := p.EpisodeSummary
	if !cfg.Enabled {
		notePhase(ctx, phaseEpisodeSummaryName, 0, "disabled by memory.episode_summary.disabled")
		return 0
	}
	if p.FactExtractor == nil {
		notePhase(ctx, phaseEpisodeSummaryName, 0, "no model service: episode summaries need the maintenance model")
		return 0
	}
	// A turn waits for the facts of its message while fact extraction runs, so its record can name them.
	factMaxAttempts := 0
	if p.FactExtraction.Enabled {
		factMaxAttempts = p.FactExtraction.MaxAttempts
	}
	repo := db.NewEpisodeSummaryRepository(store)
	pending, err := repo.PendingEpisodes(ctx, cfg.UnitsPerRun, cfg.MaxAttempts, factMaxAttempts)
	if err != nil {
		log.Warn().Err(err).Msg("episode summary: could not read pending turns")
		notePhase(ctx, phaseEpisodeSummaryName, 0, "could not read pending turns: "+err.Error())
		return 0
	}
	if len(pending) == 0 {
		notePhase(ctx, phaseEpisodeSummaryName, 0, "no finished turn waits for a summary")
		return 0
	}
	written, sent := 0, 0
	reason := ""
	for _, e := range pending {
		if p.turnBusy() {
			reason = consolidationYieldedRestReason
			break
		}
		sent++
		ok, yielded := p.summarizeEpisode(ctx, repo, e)
		if ok {
			written++
		}
		if yielded {
			reason = consolidationYieldedCancelReason
			break
		}
	}
	if written == 0 && reason == "" {
		reason = fmt.Sprintf("%d turns sent, none worth a record or no reply parsed (see episode_summary_log)", sent)
	}
	notePhase(ctx, phaseEpisodeSummaryName, len(pending), reason)
	return written
}

// summarizeEpisode sends one turn, stores its record and the log row. yielded is true when the
// request was cancelled because a turn started.
func (p *ConsolidationPipeline) summarizeEpisode(ctx context.Context, repo *db.EpisodeSummaryRepository, e db.PendingEpisode) (written, yielded bool) {
	cfg := p.EpisodeSummary
	at := time.UnixMilli(e.AtMillis).UTC()
	earlier, err := repo.SittingBefore(ctx, e.SessionID, e.MessageID, e.AtMillis, cfg.ContextMessages, core.SittingGap)
	if err != nil {
		log.Warn().Err(err).Str("message_id", e.MessageID).Msg("episode summary: could not read the sitting; sending the turn alone")
	}
	var call FactCall
	start := time.Now()
	byTurn := p.yieldingCall(ctx, p.FactExtraction.TurnPoll, func(reqCtx context.Context) {
		call, err = p.FactExtractor.ExtractFacts(reqCtx, FactRequest{
			System: EpisodeSummaryPrompt, User: EpisodeSummaryText(at, earlier, e.Text, e.Reply, cfg.ContextRunes), MaxTokens: cfg.MaxTokens,
			Caller: "memory_episode_summary",
		})
	})
	rec := db.EpisodeSummaryRecord{
		MessageID: e.MessageID, SessionID: e.SessionID, At: at.Format("2006-01-02 15:04:05"),
		Attempts: e.Attempts + 1, UntrustedSource: recordTaint(e.UntrustedSource, earlier), Model: call.Model,
		Request: call.Request, Response: call.Response, Millis: time.Since(start).Milliseconds(),
	}
	var row *db.EpisodeSummaryRow
	switch {
	case byTurn:
		rec.Status, rec.Attempts, yielded = factStatusCancelled, e.Attempts, true
	case err != nil:
		rec.Status, rec.Error = factStatusError, err.Error()
	default:
		s, ok := ParseEpisodeRecord(call.Response)
		switch {
		case !ok:
			rec.Status = factStatusUnparsed
		case s.Skip:
			rec.Status = db.EpisodeSummaryStatusSkipped
		default:
			row, err = p.episodeSummaryRow(ctx, repo, e, s)
			if err != nil {
				rec.Status, rec.Error, row = factStatusError, err.Error(), nil
				break
			}
			rec.Status = db.EpisodeSummaryStatusOK
		}
	}
	err = repo.CommitEpisodeSummary(ctx, rec, row)
	switch {
	case errors.Is(err, db.ErrMessageGone):
		log.Debug().Str("message_id", e.MessageID).Msg("episode summary: message deleted during the request; nothing written")
		return false, yielded
	case err != nil:
		log.Warn().Err(err).Str("message_id", e.MessageID).Msg("episode summary: could not write the result")
		return false, yielded
	}
	return row != nil, yielded
}

// recordTaint is the taint mark of a record (KOP-311): the turn's own mark, else the mark of any
// context message. The model reads the context to resolve "it" and "that", so an earlier reply made
// from a mail can carry the mail's words into the record of a clean turn.
func recordTaint(own string, earlier []db.ContextMessage) string {
	if own != "" {
		return own
	}
	for _, m := range earlier {
		if m.UntrustedSource != "" {
			return m.UntrustedSource
		}
	}
	return ""
}

// episodeSummaryRow is the episodic row of s: its text, and in content_json the record, the message
// and the ids of the facts extracted from the message (fact extraction already stores them, so the
// record does not repeat them).
func (p *ConsolidationPipeline) episodeSummaryRow(ctx context.Context, repo *db.EpisodeSummaryRepository, e db.PendingEpisode, s EpisodeRecord) (*db.EpisodeSummaryRow, error) {
	factIDs, err := repo.MessageFactIDs(ctx, e.MessageID)
	if err != nil {
		return nil, fmt.Errorf("read the facts of the message: %w", err)
	}
	raw, err := json.Marshal(struct {
		EpisodeRecord
		MessageID string   `json:"message_id"`
		FactIDs   []string `json:"fact_ids,omitempty"`
	}{s, e.MessageID, factIDs})
	if err != nil {
		return nil, err
	}
	return &db.EpisodeSummaryRow{Content: s.Text(), ContentJSON: string(raw), Importance: episodeSummaryImportance}, nil
}
