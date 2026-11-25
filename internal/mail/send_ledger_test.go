package mail

import (
	"bufio"
	"context"
	"errors"
	"net"
	"slices"
	"strings"
	"sync"
	"testing"
)

// ledgerRow is what the stub keeps per key, mirroring the columns the real outbox has.
type ledgerRow struct{ hash, outcome, detail string }

// stubLedger records claims and can be made to fail, so the service's behaviour under a broken
// outbox is testable rather than assumed. It follows the real outbox's rules: a duplicate needs the
// same hash, a different hash is a mismatch, and only a released claim of the same payload is won
// again.
type stubLedger struct {
	mu   sync.Mutex
	rows map[string]*ledgerRow
	err  error
}

func newStubLedger() *stubLedger { return &stubLedger{rows: map[string]*ledgerRow{}} }

func (l *stubLedger) ClaimSend(_ context.Context, key, _, hash string) (ClaimStatus, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.err != nil {
		return ClaimDuplicate, l.err
	}
	row, ok := l.rows[key]
	if !ok || (row.outcome == OutcomeReleased && row.hash == hash) {
		l.rows[key] = &ledgerRow{hash: hash, outcome: OutcomeClaimed}
		return ClaimWon, nil
	}
	if row.hash != "" && row.hash != hash {
		return ClaimPayloadMismatch, nil
	}
	return ClaimDuplicate, nil
}

func (l *stubLedger) RecordOutcome(_ context.Context, key, outcome, detail string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	row, ok := l.rows[key]
	if !ok {
		return errors.New("no row")
	}
	row.outcome, row.detail = outcome, detail
	return nil
}

func (l *stubLedger) row(key string) ledgerRow {
	l.mu.Lock()
	defer l.mu.Unlock()
	if r, ok := l.rows[key]; ok {
		return *r
	}
	return ledgerRow{}
}

func ledgerService(t *testing.T, l SendLedger) *Service {
	t.Helper()
	// No SMTP host is reachable, so smtpSend always fails. That is what makes the CLAIM observable
	// on its own: a send that was allowed reaches the dial and fails there, a send that was skipped
	// returns nil without ever getting that far.
	svc := NewService(Config{FromAddress: "agent@example.com", SMTPHost: "127.0.0.1", SMTPPort: 1})
	svc.SetSendLedger(l)
	return svc
}

// The core contract: the same logical message must not be handed to SMTP twice. A skipped duplicate
// returns nil (nothing went wrong -- the message was already sent), while an allowed send reaches
// the unreachable SMTP host and errors.
func TestSend_DuplicateKeyIsSkipped(t *testing.T) {
	l := newStubLedger()
	svc := ledgerService(t, l)
	msg := OutboundMessage{To: "ops@example.com", Body: "hello", IdempotencyKey: "turn-1:call-1"}
	l.rows[msg.IdempotencyKey] = &ledgerRow{
		hash: PayloadHash(msg.To, svc.cfg.FromAddress, defaultSubject, msg.Body, ""), outcome: OutcomeSent,
	} // already sent
	err := svc.Send(context.Background(), msg)
	if err != nil {
		t.Errorf("a duplicate is not an error, it is a message already delivered: %v", err)
	}
}

// ...and a first send is NOT skipped. Without this the test above passes for a service that refuses
// to send anything at all.
func TestSend_FirstSendIsAllowedThrough(t *testing.T) {
	svc := ledgerService(t, newStubLedger())

	err := svc.Send(context.Background(), OutboundMessage{
		To: "ops@example.com", Body: "hello", IdempotencyKey: "turn-1:call-1",
	})
	if err == nil {
		t.Fatal("the send was allowed through, so it must reach the unreachable SMTP host and fail; a nil error means it was silently skipped")
	}
}

// A failed send must RELEASE its claim. Otherwise the message's own failed attempt locks out its
// retry, and one SMTP blip becomes permanent silent mail loss -- caused by the dedup.
func TestSend_FailedSendReleasesTheClaim(t *testing.T) {
	l := newStubLedger()
	svc := ledgerService(t, l)
	const key = "turn-1:call-1"

	if err := svc.Send(context.Background(), OutboundMessage{To: "ops@example.com", Body: "x", IdempotencyKey: key}); err == nil {
		t.Fatal("the SMTP host is unreachable; this send must fail")
	}
	if row := l.row(key); row.outcome != OutcomeReleased || row.detail == "" {
		t.Errorf("the claim for a send that never went out was not released with the error text (%+v): its own retry would be suppressed and the cause lost", row)
	}
}

// A message with NO key cannot be deduped, and must still be sent. Refusing it would break every
// caller that has no idempotency key to offer.
func TestSend_NoKeyMeansNoDedupNotNoSend(t *testing.T) {
	l := newStubLedger()
	l.rows[""] = &ledgerRow{hash: "x", outcome: OutcomeSent} // even if something claimed the empty key, it must not gate anything
	svc := ledgerService(t, l)

	if err := svc.Send(context.Background(), OutboundMessage{To: "ops@example.com", Body: "x"}); err == nil {
		t.Error("a keyed-less message must be sent unconditionally; a nil error means it was skipped")
	}
}

// No ledger at all is the CLI/smoke/test configuration. It must behave exactly as before.
func TestSend_NoLedgerIsUnchangedBehaviour(t *testing.T) {
	svc := NewService(Config{FromAddress: "agent@example.com", SMTPHost: "127.0.0.1", SMTPPort: 1})

	if err := svc.Send(context.Background(), OutboundMessage{
		To: "ops@example.com", Body: "x", IdempotencyKey: "turn-1:call-1",
	}); err == nil {
		t.Error("with no ledger wired the send is unconditional and must reach SMTP")
	}
}

// fakeSMTPMode is how far the fake server cooperates.
type fakeSMTPMode int

const (
	fakeAcceptAll     fakeSMTPMode = iota // every command succeeds
	fakeDropAfterData                     // reads the whole body, then hangs up without the final 250
	fakeDropAtQuit                        // accepts the body with 250, then hangs up instead of answering QUIT
)

// fakeSMTP is a minimal SMTP server. It counts the messages whose body it fully received, because
// "how many copies reached the server" is the thing the ledger exists to bound.
type fakeSMTP struct {
	port int
	mu   sync.Mutex
	got  int
	conn int
	// rcpts and data are what the client sent, so a test can see every envelope recipient and
	// the exact header block, not only that a message arrived.
	rcpts []string
	data  string
}

func (f *fakeSMTP) received() int    { f.mu.Lock(); defer f.mu.Unlock(); return f.got }
func (f *fakeSMTP) connections() int { f.mu.Lock(); defer f.mu.Unlock(); return f.conn }
func (f *fakeSMTP) envelope() ([]string, string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.rcpts...), f.data
}

func newFakeSMTP(t *testing.T, mode fakeSMTPMode) *fakeSMTP {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	f := &fakeSMTP{port: ln.Addr().(*net.TCPAddr).Port}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			f.mu.Lock()
			f.conn++
			f.mu.Unlock()
			go f.serve(c, mode)
		}
	}()
	return f
}

func (f *fakeSMTP) serve(c net.Conn, mode fakeSMTPMode) {
	defer func() { _ = c.Close() }()
	r := bufio.NewReader(c)
	say := func(s string) { _, _ = c.Write([]byte(s + "\r\n")) }
	say("220 fake ready")
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		switch cmd := strings.ToUpper(strings.TrimSpace(line)); {
		case strings.HasPrefix(cmd, "DATA"):
			say("354 go ahead")
			var data strings.Builder
			for {
				l, err := r.ReadString('\n')
				if err != nil {
					return
				}
				if l == ".\r\n" {
					break
				}
				data.WriteString(l)
			}
			f.mu.Lock()
			f.got++
			f.data = data.String()
			f.mu.Unlock()
			if mode == fakeDropAfterData {
				return
			}
			say("250 queued")
		case strings.HasPrefix(cmd, "QUIT"):
			if mode == fakeDropAtQuit {
				return
			}
			say("221 bye")
			return
		case strings.HasPrefix(cmd, "RCPT TO:"):
			f.mu.Lock()
			f.rcpts = append(f.rcpts, strings.TrimSpace(line[len("RCPT TO:"):]))
			f.mu.Unlock()
			say("250 ok")
		default:
			say("250 ok")
		}
	}
}

func fakeService(t *testing.T, f *fakeSMTP, l SendLedger) *Service {
	t.Helper()
	svc := NewService(Config{
		FromAddress: "agent@example.com", SMTPHost: "127.0.0.1", SMTPPort: f.port, SMTPSecurity: SecurityPlain,
	})
	if l != nil {
		svc.SetSendLedger(l)
	}
	return svc
}

// DONE WHEN 1. A wired ledger that errors must STOP the send. Sending anyway is a guess that is wrong
// exactly on the retry and crash paths the ledger exists for. The fake server proves nothing was
// handed to SMTP, not even a connection.
func TestSend_LedgerErrorStopsTheSend(t *testing.T) {
	srv := newFakeSMTP(t, fakeAcceptAll)
	l := newStubLedger()
	l.err = errors.New("outbox unavailable: disk I/O error")
	svc := fakeService(t, srv, l)

	err := svc.Send(context.Background(), OutboundMessage{
		To: "ops@example.com", Body: "x", IdempotencyKey: "turn-1:call-1",
	})
	if !errors.Is(err, ErrLedgerUnavailable) {
		t.Fatalf("want ErrLedgerUnavailable, got %v", err)
	}
	if !strings.Contains(err.Error(), "disk I/O error") {
		t.Errorf("the error must carry the exact underlying text for root-cause analysis: %v", err)
	}
	if srv.connections() != 0 {
		t.Errorf("the send was stopped but %d connection(s) reached SMTP", srv.connections())
	}
}

// DONE WHEN 2. A failure at the end of DATA is an UNKNOWN outcome: the server may hold the message.
// The claim must be kept, so the retry cannot send a second copy, and the row must say "unknown"
// with the error text so a human can resolve it.
func TestSend_TimeoutAfterDataKeepsClaimAndRetryDoesNotSendTwice(t *testing.T) {
	srv := newFakeSMTP(t, fakeDropAfterData)
	l := newStubLedger()
	svc := fakeService(t, srv, l)
	msg := OutboundMessage{To: "ops@example.com", Body: "x", IdempotencyKey: "turn-1:call-1"}

	err := svc.Send(context.Background(), msg)
	if !errors.Is(err, ErrSendOutcomeUnknown) {
		t.Fatalf("a lost final reply must be reported as an unknown outcome, got %v", err)
	}
	row := l.row(msg.IdempotencyKey)
	if row.outcome != OutcomeUnknown || row.detail == "" {
		t.Fatalf("row = %+v, want outcome %q with the error text", row, OutcomeUnknown)
	}

	if err := svc.Send(context.Background(), msg); err != nil {
		t.Errorf("the retry is a suppressed duplicate, not an error: %v", err)
	}
	if got := srv.received(); got != 1 {
		t.Errorf("the server received %d copies, want exactly 1: the retry must not resend", got)
	}
	if row := l.row(msg.IdempotencyKey); row.outcome != OutcomeUnknown {
		t.Errorf("the retry changed the outcome to %q; an unknown row stays unknown until a human resolves it", row.outcome)
	}
}

// A failure of QUIT comes AFTER the server's final 250, so the message WAS accepted. Reporting it
// as a failure would invite the retry that sends the second copy.
func TestSend_QuitFailureAfterAcceptanceIsASuccess(t *testing.T) {
	srv := newFakeSMTP(t, fakeDropAtQuit)
	l := newStubLedger()
	svc := fakeService(t, srv, l)
	msg := OutboundMessage{To: "ops@example.com", Body: "x", IdempotencyKey: "turn-1:call-1"}

	if err := svc.Send(context.Background(), msg); err != nil {
		t.Fatalf("the message was accepted; a QUIT failure must not fail the send: %v", err)
	}
	if row := l.row(msg.IdempotencyKey); row.outcome != OutcomeSent {
		t.Errorf("outcome = %q, want %q", row.outcome, OutcomeSent)
	}
	if srv.received() != 1 {
		t.Errorf("server received %d copies, want 1", srv.received())
	}
}

// DONE WHEN 3. The key alone must not be enough: the same key with different content is a different
// message, never a retry, and must be refused rather than delivered or silently skipped.
func TestSend_PayloadDifferingFromTheClaimedOneIsRefused(t *testing.T) {
	srv := newFakeSMTP(t, fakeAcceptAll)
	l := newStubLedger()
	svc := fakeService(t, srv, l)
	const key = "turn-1:call-1"

	if err := svc.Send(context.Background(), OutboundMessage{To: "ops@example.com", Body: "approved text", IdempotencyKey: key}); err != nil {
		t.Fatal(err)
	}
	err := svc.Send(context.Background(), OutboundMessage{To: "ops@example.com", Body: "different text", IdempotencyKey: key})
	if !errors.Is(err, ErrPayloadMismatch) {
		t.Fatalf("a changed body under the same key must be refused with ErrPayloadMismatch, got %v", err)
	}
	// Same text, different approval: the approval is part of what was approved.
	err = svc.Send(context.Background(), OutboundMessage{To: "ops@example.com", Body: "approved text", IdempotencyKey: key, ApprovalID: "appr-9"})
	if !errors.Is(err, ErrPayloadMismatch) {
		t.Errorf("an approval id that was not part of the claim must be refused, got %v", err)
	}
	if srv.received() != 1 {
		t.Errorf("server received %d copies, want 1: a refused send must not reach SMTP", srv.received())
	}
}

// A retry of the SAME message is not a mismatch even though Send mints a fresh Message-ID and Date
// each time. This is why those headers are not in the hash.
func TestSend_ReleasedClaimIsWonAgainByItsOwnRetry(t *testing.T) {
	l := newStubLedger()
	svc := ledgerService(t, l) // unreachable SMTP: the first attempt is released
	msg := OutboundMessage{To: "ops@example.com", Body: "x", IdempotencyKey: "turn-1:call-1"}

	for i := 0; i < 2; i++ {
		if err := svc.Send(context.Background(), msg); err == nil || errors.Is(err, ErrPayloadMismatch) {
			t.Fatalf("attempt %d: want an SMTP dial error (the retry reached SMTP), got %v", i, err)
		}
	}
}

// The regression the fail-closed change must not cause: with no ledger, or with no key, nothing can
// be duplicated, so the message must still be delivered. Checked against a real server so a
// silently skipped send cannot pass.
func TestSend_NilLedgerAndEmptyKeyStillSend(t *testing.T) {
	srv := newFakeSMTP(t, fakeAcceptAll)

	if err := fakeService(t, srv, nil).Send(context.Background(), OutboundMessage{
		To: "ops@example.com", Body: "x", IdempotencyKey: "turn-1:call-1",
	}); err != nil {
		t.Fatalf("nil ledger: %v", err)
	}
	broken := newStubLedger()
	broken.err = errors.New("must not be consulted without a key")
	if err := fakeService(t, srv, broken).Send(context.Background(), OutboundMessage{To: "ops@example.com", Body: "x"}); err != nil {
		t.Fatalf("empty key: %v", err)
	}
	if srv.received() != 2 {
		t.Errorf("server received %d messages, want 2", srv.received())
	}
}

// The hash must change with every field the approval covers, and must not blur field boundaries.
func TestPayloadHash_BindsEveryFieldAndKeepsBoundaries(t *testing.T) {
	base := PayloadHash("to@x", "from@x", "subj", "body", "")
	for name, other := range map[string]string{
		"recipient":   PayloadHash("to2@x", "from@x", "subj", "body", ""),
		"from":        PayloadHash("to@x", "from2@x", "subj", "body", ""),
		"subject":     PayloadHash("to@x", "from@x", "subj2", "body", ""),
		"body":        PayloadHash("to@x", "from@x", "subj", "body2", ""),
		"approval id": PayloadHash("to@x", "from@x", "subj", "body", "appr-1"),
		"boundary":    PayloadHash("to@x", "from@x", "subjb", "ody", ""),
	} {
		if other == base {
			t.Errorf("changing the %s did not change the hash", name)
		}
	}
	if PayloadHash("to@x", "from@x", "subj", "body", "") != base {
		t.Error("the hash must be stable for identical content")
	}
	if len(base) != 64 {
		t.Errorf("want 64 hex characters, got %q", base)
	}
}

// A CC recipient that is only named in the header never gets the message: SMTP delivers to the
// envelope (RCPT TO), not to the header. Each CC address must be on both, or the agent reports a
// CC that nobody received.
func TestSend_CcGetsEnvelopeRecipientAndHeader(t *testing.T) {
	srv := newFakeSMTP(t, fakeAcceptAll)
	err := fakeService(t, srv, nil).Send(context.Background(), OutboundMessage{
		To: "ops@example.com", Cc: []string{"jon@example.com", "amy@example.com"}, Body: "x",
	})
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	rcpts, data := srv.envelope()
	want := []string{"<ops@example.com>", "<jon@example.com>", "<amy@example.com>"}
	if !slices.Equal(rcpts, want) {
		t.Errorf("RCPT TO = %v, want %v", rcpts, want)
	}
	if !strings.Contains(data, "Cc: jon@example.com, amy@example.com\r\n") {
		t.Errorf("message has no Cc header naming both addresses:\n%s", data)
	}
}

// A line break in a CC address would let the caller inject headers, as it would in To.
func TestSend_CcWithLineBreakIsRefused(t *testing.T) {
	srv := newFakeSMTP(t, fakeAcceptAll)
	err := fakeService(t, srv, nil).Send(context.Background(), OutboundMessage{
		To: "ops@example.com", Cc: []string{"jon@example.com\r\nBcc: evil@example.com"}, Body: "x",
	})
	if !errors.Is(err, ErrUnsafeHeader) || srv.received() != 0 {
		t.Fatalf("err = %v, received = %d; want ErrUnsafeHeader and nothing sent", err, srv.received())
	}
}

// Adding a CC changes who gets the message, so the claim must change with it. With no CC the
// field must equal the plain recipient, or every claim made before CC existed stops matching.
func TestRecipientsField_KeepsOldHashWithoutCcAndBindsCc(t *testing.T) {
	if RecipientsField("to@x", nil) != "to@x" {
		t.Error("no CC must leave the recipient field unchanged")
	}
	if RecipientsField("to@x", []string{"cc@x"}) == "to@x" {
		t.Error("a CC must change the recipient field")
	}
	if RecipientsField("to@x", []string{"a@x"}) == RecipientsField("to@x", []string{"b@x"}) {
		t.Error("two different CC lists share a recipient field")
	}
}
