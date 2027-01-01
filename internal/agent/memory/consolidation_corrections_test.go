package memory

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/testutil"
)

// correctionModel answers by prompt: detect, confirm and repeat requests each get their own reply.
type correctionModel struct {
	detect, confirm, repeat string
	block                   bool   // the detect request waits until it is cancelled
	onBlock                 func() // runs when a blocked request starts waiting
	calls                   []FactRequest
}

func (m *correctionModel) ExtractFacts(ctx context.Context, req FactRequest) (FactCall, error) {
	m.calls = append(m.calls, req)
	call := FactCall{Model: "test-model", Request: "req:" + req.User}
	switch {
	case req.System == CorrectionRepeatPrompt:
		call.Response = m.repeat
	case strings.HasPrefix(req.System, CorrectionConfirmPrompt[:strings.Index(CorrectionConfirmPrompt, "Known classes")]):
		call.Response = m.confirm
	default:
		if m.block {
			if m.onBlock != nil {
				m.onBlock()
			}
			<-ctx.Done()
			return call, ctx.Err()
		}
		call.Response = m.detect
	}
	return call, nil
}

func (m *correctionModel) count(system string) int {
	n := 0
	for _, c := range m.calls {
		if c.System == system {
			n++
		}
	}
	return n
}

const (
	detectWrong = `{"act":"says assistant wrong","quote":"No, send it yourself","mistake":"Showed a draft instead of sending","situation":"When told to send an email","lesson":"Send it without asking for review","class":"asks for review when told to act"}`
	confirmYes  = `{"correction":true,"quote":"send it yourself","mistake":"m","situation":"s","lesson":"l","class":"c"}`
)

func correctionPipeline(m *correctionModel) *ConsolidationPipeline {
	p := factPipeline(m)
	p.CorrectionCapture = core.MemoryCorrectionCaptureConfig{}.Settings()
	return p
}

// seedCorrection stores an assistant reply and, gap later, a user message with authority (""= none)
// in a session of scope. It returns the session id and the user message id.
func seedCorrection(t *testing.T, store *db.Store, scope, authority, reply, msg string, at time.Time, gap time.Duration) (sid, msgID string) {
	t.Helper()
	sid = db.NewID()
	mustExec(t, store, `INSERT INTO sessions (id, agent_id, scope_key, status) VALUES (?, 'agent', ?, 'archived')`, sid, scope)
	msgID = addExchange(t, store, sid, authority, reply, msg, at, gap)
	return sid, msgID
}

// addExchange adds an assistant reply and a user message to session sid.
func addExchange(t *testing.T, store *db.Store, sid, authority, reply, msg string, at time.Time, gap time.Duration) string {
	t.Helper()
	msgID := db.NewID()
	mustExec(t, store, `INSERT INTO session_messages (id, session_id, role, content, created_at) VALUES (?, ?, 'assistant', ?, ?)`,
		db.NewID(), sid, reply, at.UnixMilli())
	mustExec(t, store, `INSERT INTO session_messages (id, session_id, role, content, created_at) VALUES (?, ?, 'user', ?, ?)`,
		msgID, sid, msg, at.Add(gap).UnixMilli())
	if authority != "" {
		mustExec(t, store, `INSERT INTO message_authority (message_id, authority) VALUES (?, ?)`, msgID, authority)
	}
	return msgID
}

func mustExec(t *testing.T, store *db.Store, q string, args ...any) {
	t.Helper()
	if _, err := store.ExecContext(context.Background(), q, args...); err != nil {
		t.Fatal(err)
	}
}

func correctionLog(t *testing.T, store *db.Store, msgID string) (status, reason string, attempts int) {
	t.Helper()
	err := store.QueryRowContext(context.Background(),
		`SELECT status, COALESCE(reason, ''), attempts FROM correction_log WHERE message_id = ?`, msgID).Scan(&status, &reason, &attempts)
	if err != nil {
		return "", "", -1
	}
	return status, reason, attempts
}

func lessonGroups(t *testing.T, store *db.Store) map[string]int {
	t.Helper()
	rows, err := store.QueryContext(context.Background(), `SELECT group_id, COUNT(*) FROM lesson_memory GROUP BY group_id`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string]int{}
	for rows.Next() {
		var g string
		var n int
		if err := rows.Scan(&g, &n); err != nil {
			t.Fatal(err)
		}
		out[g] = n
	}
	return out
}

// S1: the principal corrects the agent, the agent records a lesson, and the same mistake made again
// joins the first lesson's group. The group size over time is the S1 measure, so a repeat must not
// start a new group, and a lesson must carry what the agent needs to act on it later.
func TestCorrectionCaptureWritesLessonsAndGroupsRepeats(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	at := time.Now().UTC().Add(-2 * time.Hour)
	m := &correctionModel{detect: detectWrong, confirm: confirmYes, repeat: `{"repeats": 1}`}
	p := correctionPipeline(m)

	_, first := seedCorrection(t, store, "telegram:42", db.MessageAuthorityOperator, "Here is a draft for review.", "No, send it yourself", at, time.Minute)
	if n := p.phaseCorrectionCapture(ctx, store); n != 1 {
		t.Fatalf("lessons written = %d, want 1", n)
	}
	if got := m.count(CorrectionRepeatPrompt); got != 0 {
		t.Fatalf("repeat requests with no earlier lesson = %d, want 0", got)
	}
	var lesson, situation, quote string
	if err := store.QueryRowContext(ctx, `SELECT lesson, situation, quote FROM lesson_memory WHERE message_id = ?`, first).
		Scan(&lesson, &situation, &quote); err != nil {
		t.Fatal(err)
	}
	if lesson != "Send it without asking for review" || situation != "When told to send an email" || quote != "No, send it yourself" {
		t.Fatalf("lesson row = %q / %q / %q", lesson, situation, quote)
	}

	_, second := seedCorrection(t, store, "telegram:42", db.MessageAuthorityOperator, "Draft attached, shall I send?", "No, send it yourself", at.Add(time.Hour), time.Minute)
	if n := p.phaseCorrectionCapture(ctx, store); n != 1 {
		t.Fatalf("second run lessons written = %d, want 1", n)
	}
	groups := lessonGroups(t, store)
	if len(groups) != 1 {
		t.Fatalf("groups = %v, want one group of 2: the repeat must join the first lesson", groups)
	}
	if status, reason, _ := correctionLog(t, store, second); status != db.CorrectionStatusOK || !strings.Contains(reason, "repeats group") {
		t.Fatalf("second record = %s %q", status, reason)
	}
}

// A lesson changes how the agent behaves, so only the principal may cause one. A mail or a peer
// that "corrects" the agent must not reach the model; a message stored before authority was
// recorded is judged by its session scope, and waits when this run cannot resolve it.
func TestCorrectionCaptureOnlyThePrincipalsMessages(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	at := time.Now().UTC().Add(-2 * time.Hour)
	m := &correctionModel{detect: detectWrong, confirm: confirmYes}
	p := correctionPipeline(m)

	_, peer := seedCorrection(t, store, "telegram:77", "peer", "Here is a draft.", "No, send it yourself", at, time.Minute)
	_, legacy := seedCorrection(t, store, "telegram:42", db.MessageAuthorityUnrecorded, "Here is a draft.", "No, send it yourself", at.Add(time.Hour), time.Minute)
	p.phaseCorrectionCapture(ctx, store)
	if status, _, _ := correctionLog(t, store, peer); status != db.CorrectionStatusNotPrincipal {
		t.Fatalf("peer message status = %q, want not_principal", status)
	}
	if status, _, _ := correctionLog(t, store, legacy); status != "" {
		t.Fatalf("unresolvable legacy message status = %q, want no record (it waits)", status)
	}
	if len(m.calls) != 0 {
		t.Fatalf("model calls = %d, want 0", len(m.calls))
	}

	p.PrincipalScope = func(scope string) bool { return scope == "telegram:42" }
	if n := p.phaseCorrectionCapture(ctx, store); n != 1 {
		t.Fatalf("lessons once the scope resolves = %d, want 1", n)
	}
}

// Precision is the gate: a wrong lesson changes behaviour. Each check that can stop a detection must
// stop it, and record why, so a missed correction can be traced to the check that dropped it.
func TestCorrectionCaptureChecksStopFalseDetections(t *testing.T) {
	cases := []struct {
		name, reply, msg, detect, confirm, wantReason string
		wantCalls                                     int
	}{
		{"other act", "Pool time.", "We are in Madeira until the twelfth", `{"act":"new information"}`, confirmYes, "not a correction: new information", 1},
		{"quote not in message", "Here is a draft.", "No, send it yourself", `{"act":"says assistant wrong","quote":"you are wrong"}`, confirmYes, "quote not in message", 1},
		{"confirm says no", "Here is a draft.", "No, send it yourself", detectWrong, `{"correction":false}`, "not confirmed", 2},
		{"confirm quote invented", "Here is a draft.", "No, send it yourself", detectWrong, `{"correction":true,"quote":"bad bot"}`, "not confirmed", 2},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			store := testutil.TempStore(t)
			m := &correctionModel{detect: c.detect, confirm: c.confirm}
			p := correctionPipeline(m)
			_, id := seedCorrection(t, store, "telegram:42", db.MessageAuthorityOperator, c.reply, c.msg, time.Now().UTC().Add(-time.Hour), time.Minute)
			if n := p.phaseCorrectionCapture(context.Background(), store); n != 0 {
				t.Fatalf("lessons = %d, want 0", n)
			}
			if status, reason, _ := correctionLog(t, store, id); status != db.CorrectionStatusOK || reason != c.wantReason {
				t.Fatalf("record = %s %q, want ok %q", status, reason, c.wantReason)
			}
			if len(m.calls) != c.wantCalls {
				t.Fatalf("model calls = %d, want %d", len(m.calls), c.wantCalls)
			}
		})
	}
}

// Checks in code cost no model time: a pasted-back reply is not a correction, a message with no
// reply before it in the window has nothing to correct. But "No" occurs inside most replies, so a
// short message must still reach the model.
func TestCorrectionCaptureChecksInCode(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	at := time.Now().UTC().Add(-5 * time.Hour)
	m := &correctionModel{detect: `{"act":"answers"}`}
	p := correctionPipeline(m)

	reply := "I did not run recall_memory: only the operator may instruct on channel email."
	_, echo := seedCorrection(t, store, "telegram:42", db.MessageAuthorityOperator, reply, reply, at, time.Minute)
	_, late := seedCorrection(t, store, "telegram:42", db.MessageAuthorityOperator, "Anything else?", "No, send it yourself", at, 2*time.Hour)
	_, short := seedCorrection(t, store, "telegram:42", db.MessageAuthorityOperator, "No rain today. Want the forecast?", "No", at, time.Minute)
	p.phaseCorrectionCapture(ctx, store)

	if status, _, _ := correctionLog(t, store, echo); status != db.CorrectionStatusEcho {
		t.Fatalf("echo status = %q", status)
	}
	if status, _, _ := correctionLog(t, store, late); status != db.CorrectionStatusNoReply {
		t.Fatalf("reply outside the window: status = %q, want no_reply", status)
	}
	if status, reason, _ := correctionLog(t, store, short); status != db.CorrectionStatusOK || reason != "not a correction: answers" {
		t.Fatalf("short message: %s %q, want it sent to the model", status, reason)
	}
	if len(m.calls) != 1 {
		t.Fatalf("model calls = %d, want 1 (the short message only)", len(m.calls))
	}
}

// A turn has the model server first. A request cancelled because a turn started is not an attempt,
// and the message is checked again in a later run; a reply that does not parse is an attempt, and
// stops after max_attempts.
func TestCorrectionCaptureYieldsAndRetries(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	m := &correctionModel{block: true}
	p := correctionPipeline(m)
	p.FactExtraction.TurnPoll = time.Millisecond
	var busy atomic.Bool
	p.TurnBusy = busy.Load
	_, id := seedCorrection(t, store, "telegram:42", db.MessageAuthorityOperator, "Here is a draft.", "No, send it yourself", time.Now().UTC().Add(-time.Hour), time.Minute)

	m.onBlock = func() { busy.Store(true) } // a turn starts while the request runs
	p.phaseCorrectionCapture(ctx, store)
	if status, _, attempts := correctionLog(t, store, id); status != factStatusCancelled || attempts != 0 {
		t.Fatalf("cancelled request: %s attempts=%d, want cancelled attempts=0", status, attempts)
	}

	busy.Store(false)
	m.block, m.detect = false, "not json"
	for i := 0; i < p.CorrectionCapture.MaxAttempts+2; i++ {
		p.phaseCorrectionCapture(ctx, store)
	}
	if status, _, attempts := correctionLog(t, store, id); status != factStatusUnparsed || attempts != p.CorrectionCapture.MaxAttempts {
		t.Fatalf("unparsed: %s attempts=%d, want unparsed attempts=%d", status, attempts, p.CorrectionCapture.MaxAttempts)
	}
}

// Deleting a session is the principal's own act: its lessons and their records go with it, and a
// lesson that repeated a deleted one keeps its group.
func TestCorrectionCaptureSessionDeleteRemovesLessons(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	at := time.Now().UTC().Add(-3 * time.Hour)
	p := correctionPipeline(&correctionModel{detect: detectWrong, confirm: confirmYes, repeat: `{"repeats": 1}`})
	sid1, _ := seedCorrection(t, store, "telegram:42", db.MessageAuthorityOperator, "Here is a draft.", "No, send it yourself", at, time.Minute)
	sid2, _ := seedCorrection(t, store, "telegram:42", db.MessageAuthorityOperator, "Here is a draft.", "No, send it yourself", at.Add(time.Hour), time.Minute)
	p.phaseCorrectionCapture(ctx, store)
	p.phaseCorrectionCapture(ctx, store)
	if err := db.NewSessionRepository(store).DeleteSession(ctx, sid1); err != nil {
		t.Fatal(err)
	}
	var lessons, logs int
	if err := store.QueryRowContext(ctx, `SELECT (SELECT COUNT(*) FROM lesson_memory WHERE session_id = ?1), (SELECT COUNT(*) FROM correction_log WHERE session_id = ?1)`, sid1).Scan(&lessons, &logs); err != nil {
		t.Fatal(err)
	}
	if lessons != 0 || logs != 0 {
		t.Fatalf("after delete: %d lessons, %d records of the session, want 0", lessons, logs)
	}
	if g := lessonGroups(t, store); len(g) != 1 {
		t.Fatalf("groups after delete = %v, want the remaining lesson in one group", g)
	}
	_ = sid2
}
