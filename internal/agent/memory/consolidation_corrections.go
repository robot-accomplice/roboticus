// Code organization: the correction_capture step of idle curation (docs/design/dreaming-corrections.md).
package memory

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/rs/zerolog/log"

	"kopos/internal/db"
)

const phaseCorrectionCaptureName = "correction_capture"

// CorrectionDetectPrompt is the system message of the detection request (prompt v5 of the
// measurement): the model names the act of the principal's message first, and code decides.
// {{KNOWN}} is replaced by the classes of the stored lessons.
const CorrectionDetectPrompt = `You read one message of the principal to their personal assistant, with the assistant's reply before it and earlier messages of the same sitting for context.
First name what the principal's message does. Pick exactly one act:
- "says assistant wrong": the principal says or shows that the assistant's reply before, or an action it took, was wrong, unwanted or incomplete, or challenges it ("are you sure...?", "you said...", "can't you...?"). This includes:
  - an instruction to do it differently from what the assistant just did or offered ("No, book it directly", "Fine, but keep it shorter");
  - a reminder that the assistant already had the information ("I gave you that last week", "it is in my calendar").
- "answers": the principal answers a question the assistant asked, or replies yes or no.
- "new information": the principal tells the assistant something it could not know, with no complaint. When the assistant guessed or assumed something and the principal only states the fact ("We did not go there after all", "The meeting moved to Tuesday"), it is new information.
- "own words": the principal fixes or explains their own earlier words: a typo, a misheard name, what they meant.
- "request": the principal asks a question or asks for something new, with no complaint about what the assistant did.
- "other": thanks, small talk, or anything else.
Judge only what the principal says. Do not judge the assistant's reply yourself.
Return only JSON, with no other text, with "act" first. When the act is not "says assistant wrong":
{"act":"..."}
When it is:
{"act":"says assistant wrong","quote":"the principal's exact words that say the assistant was wrong, copied from the message","mistake":"what the assistant did wrong, in one line","situation":"when this applies again, in general words, in one line","lesson":"what the assistant must do next time, as an instruction, in one line","class":"the kind of mistake, in three to six general words"}
Known classes: {{KNOWN}}
Use a known class word for word only when the mistake is the same kind of mistake. Otherwise write a new class.`

// CorrectionConfirmPrompt is the system message of the confirming request (prompt v3 of the
// measurement): a second, yes-or-no judgment that must also find a correction.
const CorrectionConfirmPrompt = `You read one message of the principal to their personal assistant, with the assistant's reply before it and earlier messages of the same sitting for context.
Decide whether the principal's message tells the assistant that its reply before, or an action it took, was wrong, unwanted or incomplete, or challenges it ("are you sure...?", "you said..."). Judge only what the principal says. Do not judge the assistant's reply yourself.
It is not a correction when the principal asks a new question, asks the same thing again with no complaint, gives new information, answers the assistant's question, thanks the assistant, or corrects their own words.
Return only JSON, with no other text. When it is not a correction:
{"correction":false}
When it is:
{"correction":true,"quote":"the principal's exact words that say the assistant was wrong, copied from the message","mistake":"what the assistant did wrong, in one line","situation":"when this applies again, in general words, in one line","lesson":"what the assistant must do next time, as an instruction, in one line","class":"the kind of mistake, in three to six general words"}
Known classes: {{KNOWN}}
Use a known class word for word only when the mistake is the same kind of mistake. Otherwise write a new class.`

// CorrectionRepeatPrompt is the system message of the repeat request: one new lesson and the
// numbered earlier lessons in, the number of the lesson it repeats out.
const CorrectionRepeatPrompt = `You keep the lessons a personal assistant learned from its principal's corrections.
Read the new lesson and the numbered earlier lessons. The new lesson repeats an earlier one when both are about the same mistake: one rule for the assistant would have prevented both. Different topics (an email, the weather, a flight) do not matter; the kind of mistake does.
Return only JSON, with no other text: {"repeats": the number of the earlier lesson it repeats}
Return {"repeats": 0} when it repeats none.`

// correctionActWrong is the only act that makes a detection.
const correctionActWrong = "says assistant wrong"

const knownClassesPlaceholder = "{{KNOWN}}"

// detection is the reply of the detect and confirm requests.
type detection struct {
	Act        string `json:"act"`
	Correction *bool  `json:"correction"`
	Quote      string `json:"quote"`
	Mistake    string `json:"mistake"`
	Situation  string `json:"situation"`
	Lesson     string `json:"lesson"`
	Class      string `json:"class"`
}

// parseDetection reads the first JSON object of a reply. ok is false when there is none or it has
// neither an act nor a correction field.
func parseDetection(content string) (d detection, ok bool) {
	obj, found := firstJSONObject(content)
	if !found || json.Unmarshal([]byte(obj), &d) != nil {
		return detection{}, false
	}
	return d, d.Act != "" || d.Correction != nil
}

// normalized is s in lower case with its white space collapsed, for the quote and echo checks.
func normalized(s string) string { return strings.ToLower(oneLine(s)) }

// quoteInMessage is the evidence check: the model must copy the words that correct the assistant.
func quoteInMessage(quote, msg string) bool {
	q := normalized(quote)
	return q != "" && strings.Contains(normalized(msg), q)
}

// isEcho says whether msg is a paste back of the assistant reply before it. A short message ("No",
// "OK") occurs inside most replies by chance, so it never counts.
func isEcho(msg, before string, minChars int) bool {
	m := normalized(msg)
	return len([]rune(m)) >= minChars && strings.Contains(normalized(before), m)
}

// cutLine is s cut to n runes, then on one line, as the measurement sent each message.
func cutLine(s string, n int) string { return oneLine(cutRunes(s, n)) }

// correctionUnit is one principal message with the assistant reply before it and earlier context.
type correctionUnit struct {
	pending     db.PendingCorrection
	msg, before string
	earlier     []db.SessionMessage
	at          time.Time
}

// correctionUserText renders a unit as the user message of the detect and confirm requests.
func correctionUserText(u correctionUnit, runes int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Message date: %s\n", u.at.Format("2006-01-02 (Monday)"))
	for _, m := range u.earlier {
		who := "assistant"
		if m.Role == "user" {
			who = "principal"
		}
		fmt.Fprintf(&b, "Earlier %s: %s\n", who, cutLine(m.Content, runes))
	}
	fmt.Fprintf(&b, "Assistant before: %s\nPrincipal: %s", u.before, u.msg)
	return b.String()
}

// phaseCorrectionCapture checks principal messages for corrections of the assistant and writes a
// lesson for each one. It returns how many lessons it wrote.
func (p *ConsolidationPipeline) phaseCorrectionCapture(ctx context.Context, store *db.Store) int {
	cfg := p.CorrectionCapture
	if !cfg.Enabled {
		notePhase(ctx, phaseCorrectionCaptureName, 0, "disabled by memory.correction_capture.disabled")
		return 0
	}
	if p.FactExtractor == nil {
		notePhase(ctx, phaseCorrectionCaptureName, 0, "no model service: correction capture needs the maintenance model")
		return 0
	}
	repo := db.NewCorrectionRepository(store)
	pending, err := repo.PendingCorrections(ctx, cfg.UnitsPerRun, cfg.MaxAttempts)
	if err != nil {
		log.Warn().Err(err).Msg("correction capture: could not read pending messages")
		notePhase(ctx, phaseCorrectionCaptureName, 0, "could not read pending messages: "+err.Error())
		return 0
	}
	if len(pending) == 0 {
		notePhase(ctx, phaseCorrectionCaptureName, 0, "no principal message waits for the correction check")
		return 0
	}
	written, skipped := 0, 0
	reason := ""
	for _, pc := range pending {
		switch p.messageIsPrincipals(pc) {
		case principalUnknown:
			skipped++ // unrecorded source and no way to resolve its scope here: decide in the daemon's run
			continue
		case principalNo:
			p.commitCorrection(ctx, repo, db.CorrectionRecord{MessageID: pc.MessageID, SessionID: pc.SessionID,
				Status: db.CorrectionStatusNotPrincipal, Attempts: pc.Attempts}, nil)
			continue
		}
		if p.turnBusy() {
			reason = "a turn started; the rest waits for the next idle run"
			break
		}
		lesson, yielded := p.checkCorrection(ctx, repo, pc)
		if lesson {
			written++
		}
		if yielded {
			reason = "a turn started during a request; the request was cancelled"
			break
		}
	}
	if reason == "" && skipped > 0 {
		reason = fmt.Sprintf("%d messages with no recorded authority wait: this run cannot resolve their session's authority", skipped)
	}
	if n, err := repo.CountLessons(ctx); err == nil && n > cfg.MaxCandidates {
		reason = strings.TrimPrefix(reason+fmt.Sprintf("; %d lessons, only the newest %d are repeat candidates", n, cfg.MaxCandidates), "; ")
	}
	notePhase(ctx, phaseCorrectionCaptureName, len(pending), reason)
	return written
}

// messageIsPrincipals applies the authority rule of durable facts to one message: operator authority,
// or a message stored before authority was recorded whose session scope resolves to the operator.
func (p *ConsolidationPipeline) messageIsPrincipals(pc db.PendingCorrection) principalAnswer {
	switch pc.Authority {
	case db.MessageAuthorityOperator:
		return principalYes
	case db.MessageAuthorityUnrecorded:
		if p.PrincipalScope == nil {
			return principalUnknown
		}
		if p.PrincipalScope(pc.ScopeKey) {
			return principalYes
		}
	}
	return principalNo
}

// buildCorrectionUnit reads the assistant reply before message pc and the earlier messages of the
// reply window. ok is false when there is no assistant reply in the window.
func (p *ConsolidationPipeline) buildCorrectionUnit(ctx context.Context, repo *db.CorrectionRepository, pc db.PendingCorrection) (correctionUnit, bool, error) {
	cfg := p.CorrectionCapture
	since := pc.AtMillis - cfg.ReplyWindow.Milliseconds()
	// Enough rows to reach the last reply and the context before it.
	msgs, err := repo.MessagesBefore(ctx, pc.SessionID, pc.MessageID, pc.AtMillis, since, cfg.ContextMessages*2+8)
	if err != nil {
		return correctionUnit{}, false, err
	}
	last := -1
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == "assistant" {
			last = i
			break
		}
	}
	if last < 0 {
		return correctionUnit{}, false, nil
	}
	u := correctionUnit{pending: pc, at: time.UnixMilli(pc.AtMillis).UTC(),
		msg: cutLine(pc.Text, cfg.ContextRunes), before: cutLine(msgs[last].Content, cfg.ContextRunes),
		earlier: msgs[max(0, last-cfg.ContextMessages):last]}
	return u, true, nil
}

// checkCorrection runs the echo check, the detect and confirm requests, and the repeat request, and
// records the result. It returns whether it wrote a lesson and whether a turn cancelled a request.
func (p *ConsolidationPipeline) checkCorrection(ctx context.Context, repo *db.CorrectionRepository, pc db.PendingCorrection) (wrote, yielded bool) {
	cfg := p.CorrectionCapture
	rec := db.CorrectionRecord{MessageID: pc.MessageID, SessionID: pc.SessionID, Attempts: pc.Attempts + 1}
	start := time.Now()
	done := func(lesson *db.Lesson) bool {
		rec.Millis = time.Since(start).Milliseconds()
		return p.commitCorrection(ctx, repo, rec, lesson)
	}
	fail := func(status string, err error) (bool, bool) {
		rec.Status = status
		if err != nil {
			rec.Error = err.Error()
		}
		if status == factStatusCancelled {
			rec.Attempts = pc.Attempts
		}
		done(nil)
		return false, status == factStatusCancelled
	}

	u, ok, err := p.buildCorrectionUnit(ctx, repo, pc)
	if err != nil {
		return fail(factStatusError, err)
	}
	if !ok {
		rec.Status = db.CorrectionStatusNoReply
		done(nil)
		return false, false
	}
	if isEcho(u.msg, u.before, cfg.EchoMinChars) {
		rec.Status, rec.Act = db.CorrectionStatusEcho, "echo"
		done(nil)
		return false, false
	}
	lessons, err := repo.RecentLessons(ctx, cfg.MaxCandidates)
	if err != nil {
		return fail(factStatusError, err)
	}
	user := correctionUserText(u, cfg.ContextRunes)
	known := knownClasses(lessons)

	// 1. Detect: the act decides.
	call, byTurn, err := p.correctionCall(ctx, strings.ReplaceAll(CorrectionDetectPrompt, knownClassesPlaceholder, known), user)
	rec.Model, rec.Request, rec.Response = call.Model, call.Request, call.Response
	switch {
	case byTurn:
		return fail(factStatusCancelled, nil)
	case err != nil:
		return fail(factStatusError, err)
	}
	det, ok := parseDetection(call.Response)
	if !ok || det.Act == "" {
		return fail(factStatusUnparsed, nil)
	}
	rec.Act = det.Act
	rec.Status = db.CorrectionStatusOK
	if det.Act != correctionActWrong {
		rec.Reason = "not a correction: " + det.Act
		done(nil)
		return false, false
	}
	if !quoteInMessage(det.Quote, u.msg) {
		rec.Reason = "quote not in message"
		done(nil)
		return false, false
	}

	// 2. Confirm: a second judgment must also find a correction.
	conf, byTurn, err := p.correctionCall(ctx, strings.ReplaceAll(CorrectionConfirmPrompt, knownClassesPlaceholder, known), user)
	rec.ConfirmRequest, rec.ConfirmResponse = conf.Request, conf.Response
	switch {
	case byTurn:
		return fail(factStatusCancelled, nil)
	case err != nil:
		return fail(factStatusError, err)
	}
	cd, ok := parseDetection(conf.Response)
	if !ok || cd.Correction == nil {
		return fail(factStatusUnparsed, nil)
	}
	if !*cd.Correction || !quoteInMessage(cd.Quote, u.msg) {
		rec.Reason = "not confirmed"
		done(nil)
		return false, false
	}

	// 3. Repeat: the model picks the earlier lesson of the same mistake, if any.
	lesson := &db.Lesson{CorrectedAt: u.at.Format("2006-01-02 15:04:05"), Quote: oneLine(det.Quote),
		Mistake: oneLine(det.Mistake), Situation: oneLine(det.Situation), Lesson: oneLine(det.Lesson), Class: oneLine(det.Class)}
	if len(lessons) > 0 {
		group, rcall, byTurn, err := p.repeatOf(ctx, lesson, lessons)
		rec.RepeatRequest, rec.RepeatResponse = rcall.Request, rcall.Response
		switch {
		case byTurn:
			return fail(factStatusCancelled, nil)
		case err != nil:
			return fail(factStatusError, err)
		}
		lesson.GroupID = group
	}
	rec.Reason = "lesson written"
	if lesson.GroupID != "" {
		rec.Reason = "lesson written; repeats group " + lesson.GroupID
	}
	return done(lesson), false
}

// correctionCall sends one request with the extraction settings (temperature 0, no reasoning).
func (p *ConsolidationPipeline) correctionCall(ctx context.Context, system, user string) (FactCall, bool, error) {
	var call FactCall
	var err error
	byTurn := p.yieldingCall(ctx, p.FactExtraction.TurnPoll, func(reqCtx context.Context) {
		call, err = p.FactExtractor.ExtractFacts(reqCtx, FactRequest{System: system, User: user, MaxTokens: p.CorrectionCapture.MaxTokens})
	})
	return call, byTurn, err
}

// repeatOf asks which earlier lesson (newest first in lessons) the new lesson repeats and returns
// that lesson's group, or "" when it repeats none or the reply does not parse.
func (p *ConsolidationPipeline) repeatOf(ctx context.Context, l *db.Lesson, lessons []db.Lesson) (string, FactCall, bool, error) {
	// Oldest first, as the measurement listed them.
	ordered := make([]db.Lesson, len(lessons))
	for i, x := range lessons {
		ordered[len(lessons)-1-i] = x
	}
	lines := make([]string, len(ordered))
	for i, x := range ordered {
		lines[i] = lessonLine(x)
	}
	user := "New lesson: " + lessonLine(*l) + "\nEarlier lessons:\n" + numberedFacts(lines)
	call, byTurn, err := p.correctionCall(ctx, CorrectionRepeatPrompt, user)
	if byTurn || err != nil {
		return "", call, byTurn, err
	}
	picked, ok := parseNumberList(wrapRepeat(call.Response), "repeats", len(ordered))
	if !ok || len(picked) == 0 {
		return "", call, false, nil
	}
	return ordered[picked[0]-1].GroupID, call, false, nil
}

// wrapRepeat turns {"repeats": n} into {"repeats": [n]}, so parseNumberList reads it. A reply that
// is not a single number stays as it is and does not parse.
func wrapRepeat(content string) string {
	obj, ok := firstJSONObject(content)
	if !ok {
		return content
	}
	var raw map[string]json.Number
	if json.Unmarshal([]byte(obj), &raw) != nil {
		return content
	}
	n, present := raw["repeats"]
	if !present {
		return content
	}
	return `{"repeats":[` + n.String() + `]}`
}

func lessonLine(l db.Lesson) string {
	return "Mistake: " + oneLine(l.Mistake) + ". Lesson: " + oneLine(l.Lesson)
}

// knownClasses lists the distinct classes of the lessons, as the measurement fed them back.
func knownClasses(lessons []db.Lesson) string {
	seen := map[string]bool{}
	var out []string
	for _, l := range lessons {
		if c := oneLine(l.Class); c != "" && !seen[c] {
			seen[c] = true
			out = append(out, c)
		}
	}
	if len(out) == 0 {
		return "(none)"
	}
	sort.Strings(out)
	return strings.Join(out, "; ")
}

// commitCorrection writes the record and the lesson, and reports whether a lesson was written.
func (p *ConsolidationPipeline) commitCorrection(ctx context.Context, repo *db.CorrectionRepository, rec db.CorrectionRecord, lesson *db.Lesson) bool {
	id, err := repo.CommitCorrection(ctx, rec, lesson)
	if err != nil {
		log.Warn().Err(err).Str("message_id", rec.MessageID).Msg("correction capture: could not write the result")
		return false
	}
	if id != "" {
		log.Info().Str("message_id", rec.MessageID).Str("lesson_id", id).Str("group", lesson.GroupID).
			Msg("correction capture: a correction of the principal became a lesson")
	}
	return id != ""
}

// RunCorrectionCapture runs the correction step alone, for the measurement harness. It returns how
// many lessons it wrote.
func (p *ConsolidationPipeline) RunCorrectionCapture(ctx context.Context, store *db.Store) int {
	return p.phaseCorrectionCapture(ctx, store)
}
