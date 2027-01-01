package tools

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"roboticus/internal/core"
	"roboticus/internal/mail"
	"roboticus/internal/mailsim"
)

// scriptedSender returns the scripted errors in order, then success.
type scriptedSender struct {
	errs  []error
	calls []mail.OutboundMessage
}

func (s *scriptedSender) SendWithResult(_ context.Context, msg mail.OutboundMessage) (mail.SendResult, error) {
	s.calls = append(s.calls, msg)
	if i := len(s.calls) - 1; i < len(s.errs) && s.errs[i] != nil {
		return mail.SendResultSent, s.errs[i]
	}
	return mail.SendResultSent, nil
}

func noWait(context.Context, time.Duration) error { return nil }

const sendArgs = `{"to": "zack@example.com", "subject": "Board pack", "body": "Attached."}`

// A refusal before DATA proves no copy went out, so a retry cannot duplicate
// the message. Not retrying would turn one greylist answer into a lost email.
func TestSendEmailRetriesOnlyWhenTheServerProvablyRefused(t *testing.T) {
	notAccepted := fmt.Errorf("rcpt to: 450 greylisted: %w", mail.ErrSendNotAccepted)
	sender := &scriptedSender{errs: []error{notAccepted, notAccepted}}
	tool := &SendEmailTool{Sender: sender, wait: noWait}

	res, err := tool.Execute(context.Background(), sendArgs, &Context{SessionID: "s1"})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if len(sender.calls) != 3 || !strings.HasPrefix(res.Output, "Sent to zack@example.com") {
		t.Fatalf("calls = %d, output %q; want the third attempt to send", len(sender.calls), res.Output)
	}
}

// A failure that a retry cannot change (here the client refusing to send a password, as in the
// port 465 incident) is reported at once. Three attempts only delayed the answer by six seconds.
func TestSendEmailDoesNotRetryARefusal(t *testing.T) {
	refused := fmt.Errorf("email smtp send: %w: %w: auth: unencrypted connection", mail.ErrSendNotAccepted, mail.ErrSendRefused)
	sender := &scriptedSender{errs: []error{refused, refused, refused}}
	tool := &SendEmailTool{Sender: sender, wait: noWait}
	if _, err := tool.Execute(context.Background(), sendArgs, &Context{SessionID: "s1"}); err == nil || len(sender.calls) != 1 {
		t.Fatalf("err = %v, calls = %d; want one attempt and the error", err, len(sender.calls))
	}
}

// The bound is what stops a server that always refuses from holding the turn.
func TestSendEmailStopsAfterTheAttemptBound(t *testing.T) {
	notAccepted := fmt.Errorf("rcpt to: 450: %w", mail.ErrSendNotAccepted)
	sender := &scriptedSender{errs: []error{notAccepted, notAccepted, notAccepted, notAccepted}}
	tool := &SendEmailTool{Sender: sender, wait: noWait}

	_, err := tool.Execute(context.Background(), sendArgs, &Context{SessionID: "s1"})
	if err == nil || len(sender.calls) != sendEmailMaxAttempts {
		t.Fatalf("err = %v, calls = %d; want a failure after %d attempts", err, len(sender.calls), sendEmailMaxAttempts)
	}
}

// After the body is written the message may be out. A retry here is the
// duplicate email the ledger exists to stop, so the tool must not retry.
func TestSendEmailNeverRetriesAnUnknownOutcomeOrALedgerFailure(t *testing.T) {
	for _, sendErr := range []error{
		fmt.Errorf("email smtp send: %w", mail.ErrSendOutcomeUnknown),
		fmt.Errorf("%w: db locked", mail.ErrLedgerUnavailable),
		fmt.Errorf("%w: key reused", mail.ErrPayloadMismatch),
	} {
		sender := &scriptedSender{errs: []error{sendErr}}
		tool := &SendEmailTool{Sender: sender, wait: noWait}
		_, err := tool.Execute(context.Background(), sendArgs, &Context{SessionID: "s1"})
		if !errors.Is(err, sendErr) || len(sender.calls) != 1 {
			t.Errorf("%v: err = %v, calls = %d; want one attempt and the error returned", sendErr, err, len(sender.calls))
		}
	}
}

// A display name or a second address must not reach the To header as typed.
func TestSendEmailRefusesAnInvalidRecipient(t *testing.T) {
	sender := &scriptedSender{}
	tool := &SendEmailTool{Sender: sender, wait: noWait}
	for _, to := range []string{"", "not an address", "a@example.com, b@example.com"} {
		args := fmt.Sprintf(`{"to": %q, "subject": "s", "body": "b"}`, to)
		if _, err := tool.Execute(context.Background(), args, nil); err == nil {
			t.Errorf("to %q: no error, want a refusal", to)
		}
	}
	if len(sender.calls) != 0 {
		t.Fatalf("sent %d messages for invalid recipients, want none", len(sender.calls))
	}
}

// The key binds the session and the content. Without the session, the same
// text to the same person would be blocked forever; without the content, a
// second, different email in the session would be refused.
func TestSendEmailKeyIsSessionAndContent(t *testing.T) {
	a := sendEmailKey(&Context{SessionID: "s1"}, "", "z@k.ae", "S", "B")
	if a == "" || a != sendEmailKey(&Context{SessionID: "s1"}, "", "z@k.ae", "S", "B") {
		t.Fatalf("key %q is not stable for the same session and content", a)
	}
	if a == sendEmailKey(&Context{SessionID: "s2"}, "", "z@k.ae", "S", "B") {
		t.Error("two sessions share a key")
	}
	if a == sendEmailKey(&Context{SessionID: "s1"}, "", "z@k.ae", "S", "B2") {
		t.Error("two bodies share a key")
	}
	if sendEmailKey(nil, "", "z@k.ae", "S", "B") != "" {
		t.Error("no session must mean no key")
	}
}

func TestSendEmailRiskAndSemantics(t *testing.T) {
	tool := &SendEmailTool{}
	if tool.Risk() != RiskDangerous {
		t.Errorf("risk = %v, want RiskDangerous: an email cannot be taken back", tool.Risk())
	}
	if got := OperationClassForName(tool.Name()); got != OperationDataWrite {
		t.Errorf("class = %v, want data_write", got)
	}
}

// memLedger is an in-memory mail.SendLedger with the release rule of the real
// outbox: a released claim with the same payload is won again.
type memLedger struct {
	mu   sync.Mutex
	rows map[string][2]string // key -> {hash, outcome}
}

func (l *memLedger) ClaimSend(_ context.Context, key, _, hash string) (mail.ClaimStatus, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	row, ok := l.rows[key]
	switch {
	case !ok || (row[1] == mail.OutcomeReleased && row[0] == hash):
		l.rows[key] = [2]string{hash, mail.OutcomeClaimed}
		return mail.ClaimWon, nil
	case row[0] != hash:
		return mail.ClaimPayloadMismatch, nil
	}
	return mail.ClaimDuplicate, nil
}

func (l *memLedger) RecordOutcome(_ context.Context, key, outcome, _ string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	row := l.rows[key]
	row[1] = outcome
	l.rows[key] = row
	return nil
}

func startSendSim(t *testing.T, mb *mailsim.Mailbox) *mail.Service {
	t.Helper()
	srv, err := mailsim.ListenSMTP(mb, 0)
	if err != nil {
		t.Fatalf("ListenSMTP: %v", err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	svc := mail.NewService(mail.Config{
		FromAddress:  "assistant@example.com",
		SMTPHost:     "127.0.0.1",
		SMTPPort:     srv.Port(),
		SMTPSecurity: mail.SecurityPlain,
	})
	svc.SetSendLedger(&memLedger{rows: map[string][2]string{}})
	return svc
}

// End to end through the real SMTP client: the email lands, and a repeat of
// the same call in the same session sends nothing and says so.
func TestSendEmailThroughTheSimulatorSendsOnce(t *testing.T) {
	mb := mailsim.NewMailbox()
	tool := &SendEmailTool{Sender: startSendSim(t, mb), wait: noWait}
	tctx := &Context{SessionID: "s1"}

	first, err := tool.Execute(context.Background(), sendArgs, tctx)
	if err != nil {
		t.Fatalf("first send: %v", err)
	}
	second, err := tool.Execute(context.Background(), sendArgs, tctx)
	if err != nil {
		t.Fatalf("second send: %v", err)
	}

	sent := mb.Sent()
	if len(sent) != 1 {
		t.Fatalf("simulator holds %d messages, want 1", len(sent))
	}
	if sent[0].To != "zack@example.com" || sent[0].Subject != "Board pack" {
		t.Fatalf("sent %s / %q, want the requested recipient and subject", sent[0].To, sent[0].Subject)
	}
	if !strings.HasPrefix(first.Output, "Sent to") || !strings.HasPrefix(second.Output, "Not sent again") {
		t.Fatalf("outputs %q / %q, want a send then a truthful duplicate report", first.Output, second.Output)
	}
}

// A greylisted recipient refuses at RCPT TO every time. The tool must try the
// bound, report the failure, and leave nothing in the simulator.
func TestSendEmailThroughTheSimulatorReportsARefusal(t *testing.T) {
	mb := mailsim.NewMailbox()
	if err := mb.AddFailure(mailsim.Failure{Recipient: "zack@example.com", Code: 450, Step: mailsim.StepRcpt}); err != nil {
		t.Fatalf("AddFailure: %v", err)
	}
	tool := &SendEmailTool{Sender: startSendSim(t, mb), wait: noWait}

	_, err := tool.Execute(context.Background(), sendArgs, &Context{SessionID: "s1"})
	if !errors.Is(err, mail.ErrSendNotAccepted) {
		t.Fatalf("err = %v, want ErrSendNotAccepted", err)
	}
	if !strings.Contains(err.Error(), fmt.Sprintf("after %d attempt(s)", sendEmailMaxAttempts)) {
		t.Fatalf("err = %v, want the attempt count", err)
	}
	if got := mb.Sent(); len(got) != 0 {
		t.Fatalf("simulator holds %+v, want nothing", got)
	}
}

// "Send it with me in CC" is a real operator request. Without a cc field the
// model could only drop the CC or claim one it never sent.
func TestSendEmailPassesCcToTheSender(t *testing.T) {
	sender := &scriptedSender{}
	tool := &SendEmailTool{Sender: sender, wait: noWait}
	args := `{"to": "zack@example.com", "cc": ["jon@example.com"], "subject": "Board pack", "body": "Attached."}`
	res, err := tool.Execute(context.Background(), args, &Context{SessionID: "s1"})
	if err != nil {
		t.Fatal(err)
	}
	if len(sender.calls) != 1 || len(sender.calls[0].Cc) != 1 || sender.calls[0].Cc[0] != "jon@example.com" {
		t.Fatalf("sender got cc %v, want [jon@example.com]", sender.calls[0].Cc)
	}
	// The result is the evidence the model reports from: it must name the CC.
	if !strings.HasPrefix(res.Output, "Sent to zack@example.com") || !strings.Contains(res.Output, "jon@example.com") {
		t.Fatalf("result %q does not name the cc recipient", res.Output)
	}
}

func TestSendEmailRefusesAnInvalidCc(t *testing.T) {
	sender := &scriptedSender{}
	tool := &SendEmailTool{Sender: sender, wait: noWait}
	args := `{"to": "zack@example.com", "cc": ["jon@example.com", "not an address"], "subject": "s", "body": "b"}`
	_, err := tool.Execute(context.Background(), args, nil)
	if err == nil || !strings.Contains(err.Error(), "not an address") {
		t.Fatalf("err = %v, want a refusal that names the bad cc address", err)
	}
	if len(sender.calls) != 0 {
		t.Fatalf("sent %d messages with an invalid cc, want none", len(sender.calls))
	}
}

// A CC changes who gets the message, so the same text with a CC is a new send,
// not a duplicate of the send without it.
func TestSendEmailKeyBindsCc(t *testing.T) {
	sender := &scriptedSender{}
	tool := &SendEmailTool{Sender: sender, wait: noWait}
	tctx := &Context{SessionID: "s1"}
	if _, err := tool.Execute(context.Background(), sendArgs, tctx); err != nil {
		t.Fatal(err)
	}
	withCc := `{"to": "zack@example.com", "cc": ["jon@example.com"], "subject": "Board pack", "body": "Attached."}`
	if _, err := tool.Execute(context.Background(), withCc, tctx); err != nil {
		t.Fatal(err)
	}
	if sender.calls[0].IdempotencyKey == sender.calls[1].IdempotencyKey {
		t.Fatal("the key is the same with and without a cc; the cc send would be refused as a duplicate")
	}
}

// A send for the operator goes only to the operator's own address. In the incident the model took
// a family member's address from memory as the operator's, and the operator's email reached her.
func TestSendEmailToOperatorGoesOnlyToTheOperatorsAddress(t *testing.T) {
	cases := []struct {
		name     string
		own      []core.OperatorEmail
		args     string
		wantSent bool
	}{
		{"another person's address", []core.OperatorEmail{{Address: "me@example.com", Label: "personal"}}, `{"to": "family@example.com", "to_operator": true, "subject": "Hello", "body": "Hi"}`, false},
		{"own address, other case", []core.OperatorEmail{{Address: "Me@Example.com", Label: "personal"}}, `{"to": "me@example.com", "to_operator": true, "subject": "Hello", "body": "Hi"}`, true},
		{"own address not set", nil, `{"to": "me@example.com", "to_operator": true, "subject": "Hello", "body": "Hi"}`, false},
		{"not for the operator", []core.OperatorEmail{{Address: "me@example.com", Label: "personal"}}, `{"to": "family@example.com", "subject": "Hello", "body": "Hi"}`, true},
	}
	for _, c := range cases {
		sender := &scriptedSender{}
		tool := &SendEmailTool{Sender: sender, OperatorEmails: c.own, wait: noWait}
		_, err := tool.Execute(context.Background(), c.args, &Context{SessionID: "s1"})
		if sent := len(sender.calls) == 1; sent != c.wantSent || (err == nil) != c.wantSent {
			t.Errorf("%s: sent = %v, err = %v; want sent = %v", c.name, sent, err, c.wantSent)
		}
		if !c.wantSent && (err == nil || !strings.Contains(err.Error(), "nothing was sent")) {
			t.Errorf("%s: err = %v, want a refusal that says nothing was sent", c.name, err)
		}
		if c.own == nil && (err == nil || !strings.Contains(err.Error(), "not set")) {
			t.Errorf("%s: err = %v, want it to say the address is not set", c.name, err)
		}
	}
}
