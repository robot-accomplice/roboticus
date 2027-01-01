package daemon

import (
	"context"
	"database/sql"
	"strings"
	"sync"
	"testing"
	"time"

	"roboticus/internal/agent/policy"
	"roboticus/internal/channel"
	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/pipeline"
	"roboticus/internal/testutil"
)

// pressAnswerer is a connector that records what the daemon showed for each press.
type pressAnswerer struct {
	fakeAdapter
	mu      sync.Mutex
	answers []pressAnswer
}

type pressAnswer struct {
	text  string
	final bool
}

func (p *pressAnswerer) AnswerApprovalPress(_ context.Context, _, _ string, _ channel.ApprovalPress, text string, final bool) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.answers = append(p.answers, pressAnswer{text, final})
	return nil
}

// recordingNotifier records which requests were asked about, synchronously.
type recordingNotifier struct {
	mu  sync.Mutex
	ids []string
}

func (n *recordingNotifier) NotifyPending(req policy.ApprovalRequest) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.ids = append(n.ids, req.ID)
}
func (n *recordingNotifier) CanReachOperator(policy.Requester) error { return nil }

const (
	pressApprovalID = "sess-1:call-1"
	pressOperator   = "777"
)

type pressFixture struct {
	d        *Daemon
	repo     *db.ApprovalsRepository
	answerer *pressAnswerer
	notifier *recordingNotifier
}

// newPressFixture builds a daemon with one pending request that the operator's own Telegram turn
// asked for. The operator is telegram:777 and holds an email address as well.
func newPressFixture(t *testing.T, requesterPlatform, requesterID string) pressFixture {
	t.Helper()
	store := testutil.TempStore(t)
	cfg := core.DefaultConfig()
	cfg.Security.OperatorSenderIDs = []string{"telegram:" + pressOperator, "email:jon@example.com"}
	mgr := policy.NewApprovalManager(policy.ApprovalsConfig{Enabled: true})
	repo := db.NewApprovalsRepository(store)
	mgr.SetPersister(approvalPersister{repo: repo})
	notifier := &recordingNotifier{}
	mgr.SetNotifier(notifier)
	router := channel.NewRouter(nil)
	answerer := &pressAnswerer{fakeAdapter: fakeAdapter{name: "telegram"}}
	router.Register(answerer)
	if err := repo.Create(context.Background(), db.ApprovalRow{
		ID: pressApprovalID, ToolName: "send_email", ToolInput: `{"to":"a@b.c"}`, SessionID: "sess-1",
		TimeoutAt: time.Now().Add(time.Hour), RequesterSenderID: requesterID, RequesterPlatform: requesterPlatform,
	}); err != nil {
		t.Fatalf("create request: %v", err)
	}
	return pressFixture{
		d:    &Daemon{cfg: &cfg, store: store, approvalMgr: mgr, router: router},
		repo: repo, answerer: answerer, notifier: notifier,
	}
}

func press(id, sender string, decision channel.ApprovalDecision, token string) channel.InboundMessage {
	return channel.InboundMessage{
		ID: "callback:" + id, Platform: "telegram", SenderID: sender, ChatID: sender,
		ApprovalPress: &channel.ApprovalPress{Decision: decision, Token: token, CallbackID: id, MessageRef: "55"},
	}
}

func (f pressFixture) status(t *testing.T) (string, string) {
	t.Helper()
	row, err := f.repo.Get(context.Background(), pressApprovalID)
	if err != nil || row == nil {
		t.Fatalf("get request: %v", err)
	}
	return row.Status, row.DecidedBy
}

type refusalRow struct {
	approvalID, pressToken, attempted, channel, actor, reason sql.NullString
	createdAt                                                 int64
}

func (f pressFixture) refusals(t *testing.T) []refusalRow {
	t.Helper()
	rows, err := f.d.store.QueryContext(context.Background(),
		`SELECT approval_id, press_token, attempted, channel, actor, reason, created_at
		   FROM approval_decision_refusals ORDER BY created_at`)
	if err != nil {
		t.Fatalf("read refusals: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var out []refusalRow
	for rows.Next() {
		var r refusalRow
		if err := rows.Scan(&r.approvalID, &r.pressToken, &r.attempted, &r.channel, &r.actor, &r.reason, &r.createdAt); err != nil {
			t.Fatalf("scan refusal: %v", err)
		}
		out = append(out, r)
	}
	return out
}

// The operator presses Approve once. The request is decided through the one decision path, and the
// row names the channel and the identity that decided it. The buttons are replaced with the outcome.
func TestApprovalPress_OperatorDecidesOnceAndTheRowNamesWhoAndWhere(t *testing.T) {
	f := newPressFixture(t, "telegram", pressOperator)
	f.d.handleApprovalPress(context.Background(),
		press("1", pressOperator, channel.ApprovalDecisionApprove, channel.ApprovalPressToken(pressApprovalID)))

	status, decidedBy := f.status(t)
	if status != "approved" || decidedBy != "operator_chat:telegram:"+pressOperator {
		t.Fatalf("status=%q decided_by=%q, want approved by operator_chat:telegram:%s", status, decidedBy, pressOperator)
	}
	if len(f.answerer.answers) != 1 || !f.answerer.answers[0].final ||
		!strings.Contains(f.answerer.answers[0].text, "send_email") {
		t.Fatalf("answers = %+v, want one final outcome naming the tool", f.answerer.answers)
	}
	if got := f.refusals(t); len(got) != 0 {
		t.Fatalf("a good press recorded refusals: %+v", got)
	}
}

// REPLAY. A second press of the same button, or the same press delivered again after the decision,
// must not decide anything, and it must leave a trail: the ticket's "refused and logged".
func TestApprovalPress_ASecondPressIsRefusedAndRecorded(t *testing.T) {
	f := newPressFixture(t, "telegram", pressOperator)
	token := channel.ApprovalPressToken(pressApprovalID)
	f.d.handleApprovalPress(context.Background(), press("1", pressOperator, channel.ApprovalDecisionApprove, token))
	f.d.handleApprovalPress(context.Background(), press("2", pressOperator, channel.ApprovalDecisionDeny, token))

	if status, _ := f.status(t); status != "approved" {
		t.Fatalf("status = %q: the replayed Reject changed a decided request", status)
	}
	refusals := f.refusals(t)
	if len(refusals) != 1 {
		t.Fatalf("refusals = %+v, want one for the replay", refusals)
	}
	r := refusals[0]
	if r.reason.String != db.RefusalNotPending || r.pressToken.String != token || r.attempted.String != "denied" ||
		r.channel.String != "telegram" || r.actor.String != pressOperator || r.createdAt == 0 {
		t.Fatalf("refusal = %+v, want not_pending with the token, channel, presser and time", r)
	}
}

// SPOOFING. A press from someone who is not an operator decides nothing, the request stays open for
// the operator, and the attempt is recorded against the request it named.
func TestApprovalPress_ANonOperatorPressIsRefusedAndTheRequestStaysOpen(t *testing.T) {
	f := newPressFixture(t, "telegram", pressOperator)
	f.d.handleApprovalPress(context.Background(),
		press("1", "666", channel.ApprovalDecisionApprove, channel.ApprovalPressToken(pressApprovalID)))

	if status, _ := f.status(t); status != "pending" {
		t.Fatalf("status = %q, want pending: a stranger's press decided the request", status)
	}
	refusals := f.refusals(t)
	if len(refusals) != 1 || refusals[0].reason.String != db.RefusalNotOperator ||
		refusals[0].approvalID.String != pressApprovalID || refusals[0].actor.String != "666" {
		t.Fatalf("refusals = %+v, want one not_operator refusal naming the request and the presser", refusals)
	}
	if len(f.answerer.answers) != 1 || f.answerer.answers[0].final {
		t.Fatalf("answers = %+v, want one non-final answer: the operator's buttons must stay", f.answerer.answers)
	}
}

// A button whose token names no waiting request (forged, or for a request that timed out) is
// refused and recorded with the token it carried.
func TestApprovalPress_AnUnknownTokenIsRefusedWithItsToken(t *testing.T) {
	f := newPressFixture(t, "telegram", pressOperator)
	forged := channel.ApprovalPressToken("sess-9:call-9")
	f.d.handleApprovalPress(context.Background(), press("1", pressOperator, channel.ApprovalDecisionApprove, forged))

	if status, _ := f.status(t); status != "pending" {
		t.Fatalf("status = %q, want pending", status)
	}
	refusals := f.refusals(t)
	if len(refusals) != 1 || refusals[0].pressToken.String != forged || refusals[0].approvalID.Valid {
		t.Fatalf("refusals = %+v, want one refusal carrying the forged token and no request id", refusals)
	}
}

// EMAIL NEVER APPROVES (Jonathan Machen, CTO, 2026-11-13). An operator's "yes" by email, even one
// that passes sender authentication, decides nothing. It is recorded, the question is asked again
// on a channel that can decide, and the message reaches the model as data.
func TestApprovalDecision_AnEmailAnswerIsDataAndTheQuestionIsAskedAgain(t *testing.T) {
	f := newPressFixture(t, "email", "jon@example.com")
	msg := channel.InboundMessage{Platform: "email", SenderID: "jon@example.com", ChatID: "jon@example.com", Content: "yes"}
	claim := &pipeline.ChannelClaimContext{
		Platform: "email", SenderID: "jon@example.com", ChatID: "jon@example.com",
		OperatorSenderIDs: f.d.cfg.Security.OperatorSenderIDs,
		SenderAuth:        &core.SenderAuthResult{Authenticated: true},
	}

	reply := f.d.handleInboundApprovalDecision(context.Background(), msg, claim, channel.ApprovalDecisionApprove, "")

	if reply != "" {
		t.Fatalf("reply = %q, want \"\" so the email reaches the model as data", reply)
	}
	if status, _ := f.status(t); status != "pending" {
		t.Fatalf("status = %q, want pending: an email decided the request", status)
	}
	refusals := f.refusals(t)
	if len(refusals) != 1 || refusals[0].reason.String != db.RefusalChannelCannotDecide ||
		refusals[0].channel.String != "email" || refusals[0].approvalID.String != pressApprovalID {
		t.Fatalf("refusals = %+v, want one channel_cannot_decide refusal for the request", refusals)
	}
	if len(f.notifier.ids) != 1 || f.notifier.ids[0] != pressApprovalID {
		t.Fatalf("notified = %v, want the question asked again for %s", f.notifier.ids, pressApprovalID)
	}
}
