package mail

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"roboticus/internal/textutil"
	"net"
	netmail "net/mail"
	"net/smtp"
	"net/textproto"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/rs/zerolog/log"
)

type Service struct {
	cfg    Config
	mu     sync.Mutex
	buffer []InboundMessage
	// threadStore is the thread model keyed by Message-ID (KOP-293 gap 4). See thread.go.
	threadStore ThreadStore
	seenPOP     map[string]bool
	// sendLedger, when wired, deduplicates outbound mail by idempotency key. See send_ledger.go.
	sendLedger SendLedger
}

func NewService(cfg Config) *Service {
	cfg = DefaultConfig(cfg)
	return &Service{
		cfg:         cfg,
		threadStore: NewMemoryThreadStore(),
		seenPOP:     make(map[string]bool),
	}
}

func (s *Service) Config() Config {
	return s.cfg
}

func (s *Service) PushMessage(msg InboundMessage) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.buffer = append(s.buffer, msg)
}

func (s *Service) Recv(context.Context) (*InboundMessage, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.buffer) == 0 {
		return nil, nil
	}
	msg := s.buffer[0]
	s.buffer = s.buffer[1:]
	return &msg, nil
}

// SendResult says what a send that returned no error did.
type SendResult int

const (
	// SendResultSent: the server accepted the message.
	SendResultSent SendResult = iota
	// SendResultDuplicate: the ledger already held this key and payload, so nothing was sent.
	SendResultDuplicate
)

func (s *Service) Send(ctx context.Context, msg OutboundMessage) error {
	_, err := s.SendWithResult(ctx, msg)
	return err
}

// SendWithResult is Send for a caller that must tell the agent the truth: it reports a ledger
// duplicate as SendResultDuplicate, not as a fresh send.
func (s *Service) SendWithResult(ctx context.Context, msg OutboundMessage) (SendResult, error) {
	subject := defaultSubject
	if subj, ok := msg.Metadata["subject"].(string); ok && subj != "" {
		subject = subj
	}
	if err := checkHeaderValues(msg.To, msg.Cc, subject); err != nil {
		return SendResultSent, err
	}

	// Claim BEFORE building or dialing. The window this closes is a successful SMTP handoff followed
	// by a crash, so anything recorded after the send is written too late to help (KOP-110 (#344)).
	// The claim is bound to the content, so a key cannot be reused for a different message.
	proceed, err := s.claimSend(ctx, msg, PayloadHash(RecipientsField(msg.To, msg.Cc), s.cfg.FromAddress, subject, msg.Body, msg.ApprovalID))
	if err != nil {
		return SendResultSent, err
	}
	if !proceed {
		return SendResultDuplicate, nil
	}

	headers, thread := s.composeHeaders(ctx, msg.To, msg.Cc, subject)
	stage, err := s.smtpSend(ctx, append([]string{msg.To}, msg.Cc...), headers+msg.Body)
	switch stage {
	case smtpNotAccepted:
		// Every failure before the first body byte proves the server did not accept the
		// message, so the claim must not outlive it: a retry of a message that never went out
		// has to be allowed through, or one SMTP blip silently cancels the message for good.
		s.recordOutcome(ctx, msg, OutcomeReleased, err.Error())
		if permanentSendFailure(err) {
			return SendResultSent, fmt.Errorf("email smtp send: %w: %w: %w", ErrSendNotAccepted, ErrSendRefused, err)
		}
		return SendResultSent, fmt.Errorf("email smtp send: %w: %w", ErrSendNotAccepted, err)
	case smtpUnknown:
		// The body was written but the server's final reply never arrived, so the message may
		// have been delivered. Releasing the claim would let the retry send a second copy; keeping
		// it may suppress a message that never arrived. Only a human can tell which, so the claim
		// stays and the row records why.
		s.recordOutcome(ctx, msg, OutcomeUnknown, err.Error())
		return SendResultSent, fmt.Errorf("email smtp send: %w: the claim is kept and a retry will not resend; check whether the message was delivered: %s", ErrSendOutcomeUnknown, err.Error())
	case smtpAccepted:
		if err != nil {
			// The server accepted the message (it answered the end of DATA); only the polite QUIT
			// failed. Reporting this as a failure would invite a retry that sends a second copy.
			log.Warn().Err(err).Str("to", msg.To).Str("error_text", err.Error()).
				Msg("mail: SMTP QUIT failed after the message was accepted; treating the send as successful")
		}
		s.recordOutcome(ctx, msg, OutcomeSent, errText(err))
		s.recordOutbound(ctx, thread)
	}

	log.Debug().Str("to", msg.To).Msg("email sent")
	return SendResultSent, nil
}

// checkHeaderValues refuses a CR or LF in To, Cc or Subject. All are written raw into the header
// block, so a line break would let the caller add headers. The check is here, not in each caller,
// so the channel path, the send_email tool and draft_email get the same guard.
func checkHeaderValues(to string, cc []string, subject string) error {
	for name, v := range map[string]string{"To": to, "Cc": strings.Join(cc, ", "), "Subject": subject} {
		if strings.ContainsAny(v, "\r\n") {
			return fmt.Errorf("%w: %s %q", ErrUnsafeHeader, name, v)
		}
	}
	return nil
}

// composeHeaders builds the header block, blank line included, for a new message to one
// recipient and its optional CC list. It gives the message a new Message-ID and threads it to the latest message with that
// correspondent. It only reads the thread store: the caller records the returned record once the
// message really went out.
func (s *Service) composeHeaders(ctx context.Context, to string, cc []string, subject string) (string, MessageRecord) {
	messageID := fmt.Sprintf("<%s@%s>", uuid.New().String(), s.smtpDomain())

	var headers strings.Builder
	fmt.Fprintf(&headers, "From: %s\r\n", s.cfg.FromAddress)
	fmt.Fprintf(&headers, "To: %s\r\n", to)
	if len(cc) > 0 {
		fmt.Fprintf(&headers, "Cc: %s\r\n", strings.Join(cc, ", "))
	}
	fmt.Fprintf(&headers, "Message-ID: %s\r\n", messageID)
	fmt.Fprintf(&headers, "Date: %s\r\n", time.Now().UTC().Format(time.RFC1123Z))
	fmt.Fprintf(&headers, "Subject: %s\r\n", subject)

	thread := s.outboundRecord(ctx, messageID, to, subject)
	if thread.InReplyTo != "" {
		fmt.Fprintf(&headers, "In-Reply-To: %s\r\n", thread.InReplyTo)
		headers.WriteString(referencesField(thread.References))
	}

	headers.WriteString("MIME-Version: 1.0\r\n")
	headers.WriteString("Content-Type: text/plain; charset=UTF-8\r\n")
	headers.WriteString("\r\n")
	return headers.String(), thread
}

// errText is the exact text of err, or empty for nil, for the ledger's detail column.
func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// smtpStage says how far a send got, which is what decides whether the message can have been
// delivered. It is returned alongside the error rather than parsed out of its text.
type smtpStage int

const (
	// smtpNotAccepted: the failure came at or before DATA, before any body byte was written, so the
	// server did not accept the message.
	smtpNotAccepted smtpStage = iota
	// smtpUnknown: the body write or the end-of-DATA reply failed. The server may have accepted the
	// message and the reply been lost, so the outcome cannot be known.
	smtpUnknown
	// smtpAccepted: the server answered the end of DATA with success. A non-nil error alongside
	// this stage came from QUIT after delivery and does not undo the send.
	smtpAccepted
)

// SMTPCheckResult is the outcome of CheckSMTP: the resolved endpoint, security
// mode, and whether dial + TLS + authentication + QUIT succeeded (KOP-406).
type SMTPCheckResult struct {
	Host     string `json:"host"`
	Port     int    `json:"port"`
	Security string `json:"security"`
	OK       bool   `json:"ok"`
	Error    string `json:"error,omitempty"`
}

// CheckSMTP dials the configured SMTP host, upgrades TLS when required,
// authenticates when credentials are configured, and sends QUIT. It sends no
// mail and writes no send-ledger/outbox row (KOP-406).
func (s *Service) CheckSMTP(ctx context.Context) (SMTPCheckResult, error) {
	res := SMTPCheckResult{
		Host:     s.cfg.SMTPHost,
		Port:     s.cfg.SMTPPort,
		Security: strings.TrimSpace(s.cfg.SMTPSecurity),
	}
	if strings.TrimSpace(s.cfg.SMTPHost) == "" {
		err := fmt.Errorf("smtp host is not configured")
		res.Error = err.Error()
		return res, err
	}
	client, transport, err := s.smtpDialAndAuth(ctx)
	if transport != 0 || err == nil || strings.TrimSpace(res.Security) == "" || strings.EqualFold(res.Security, SecurityAuto) {
		if t, terr := resolveMailTransport(s.cfg.SMTPHost, s.cfg.SMTPPort, s.cfg.SMTPSecurity); terr == nil {
			res.Security = t.String()
		}
	}
	if err != nil {
		res.Error = err.Error()
		return res, err
	}
	defer func() { _ = client.Close() }()
	res.Security = transport.String()
	if err := client.Quit(); err != nil {
		qerr := fmt.Errorf("quit: %w", err)
		res.Error = qerr.Error()
		return res, qerr
	}
	res.OK = true
	return res, nil
}

// smtpDialAndAuth connects to the configured SMTP server, upgrades STARTTLS
// when required, and authenticates. Shared by smtpSend and CheckSMTP so live
// sends and connectivity checks exercise the exact same transport path.
func (s *Service) smtpDialAndAuth(ctx context.Context) (*smtp.Client, mailTransport, error) {
	transport, err := resolveMailTransport(s.cfg.SMTPHost, s.cfg.SMTPPort, s.cfg.SMTPSecurity)
	if err != nil {
		return nil, transport, settingsFailure{err}
	}
	conn, err := dialMailTransport(ctx, s.cfg.SMTPHost, s.cfg.SMTPPort, transport)
	if err != nil {
		return nil, transport, fmt.Errorf("dial: %w", err)
	}
	client, err := smtp.NewClient(conn, s.cfg.SMTPHost)
	if err != nil {
		_ = conn.Close()
		return nil, transport, fmt.Errorf("client: %w", err)
	}
	if transport == transportStartTLS {
		if err := client.StartTLS(mailTLSConfig(s.cfg.SMTPHost)); err != nil {
			_ = client.Close()
			return nil, transport, fmt.Errorf("starttls: %w", err)
		}
	}
	if s.cfg.Username != "" {
		auth := smtp.PlainAuth("", s.cfg.Username, s.cfg.Password, s.cfg.SMTPHost)
		if s.usesOAuth() {
			token, err := s.oauthToken(ctx)
			if err != nil {
				_ = client.Close()
				return nil, transport, err
			}
			auth = &xoauth2Auth{username: s.cfg.Username, token: token, host: s.cfg.SMTPHost}
		}
		if err := client.Auth(auth); err != nil {
			if s.usesOAuth() {
				s.invalidateOAuthToken()
			}
			_ = client.Close()
			return nil, transport, fmt.Errorf("auth: %w", clientAuthRefusal(err))
		}
	}
	return client, transport, nil
}

// smtpSend delivers one message over a connection dialed with the configured
// SMTP transport security. STARTTLS (a local bridge such as Proton Bridge)
// connects plain and upgrades in-protocol; implicit-TLS and plain are dialed
// directly by dialMailTransport. Authentication runs only over a secured
// connection (after the STARTTLS upgrade or on an implicit-TLS dial).
//
// The returned stage classifies the failure by how far the conversation got; see smtpStage.
func (s *Service) smtpSend(ctx context.Context, recipients []string, payload string) (smtpStage, error) {
	client, _, err := s.smtpDialAndAuth(ctx)
	if err != nil {
		return smtpNotAccepted, err
	}
	defer func() { _ = client.Close() }()
	if err := client.Mail(s.cfg.FromAddress); err != nil {
		return smtpNotAccepted, fmt.Errorf("mail from: %w", err)
	}
	for _, rcpt := range recipients {
		if err := client.Rcpt(rcpt); err != nil {
			return smtpNotAccepted, fmt.Errorf("rcpt to: %s: %w", rcpt, err)
		}
	}
	w, err := client.Data()
	if err != nil {
		return smtpNotAccepted, fmt.Errorf("data: %w", err)
	}
	// From here the server may have the message. w.Close is where it returns the final 250, so a
	// failure there is as ambiguous as one mid-write.
	if _, err := w.Write([]byte(payload)); err != nil {
		return smtpUnknown, fmt.Errorf("write body: %w", err)
	}
	if err := w.Close(); err != nil {
		return smtpUnknown, fmt.Errorf("close body: %w", err)
	}
	if err := client.Quit(); err != nil {
		return smtpAccepted, fmt.Errorf("quit: %w", err)
	}
	return smtpAccepted, nil
}

func (s *Service) StartPoller(ctx context.Context) error {
	if s.cfg.IMAPHost == "" && s.cfg.POP3Host == "" {
		log.Info().Msg("mail: no receive endpoint configured, skipping poller")
		return nil
	}

	interval := time.Duration(s.cfg.PollInterval) * time.Second
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	log.Info().
		Str("imap_host", s.cfg.IMAPHost).
		Str("pop3_host", s.cfg.POP3Host).
		Dur("interval", interval).
		Msg("mail poller started")

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			// Rule 14: the poller previously logged NOTHING per cycle (only a one-time
			// "started" line) and swallowed errors at DEBUG, so a non-functional poller (or
			// an allowlist silently eating all inbound) was invisible. Log every cycle's
			// outcome at INFO and failures at WARN so it is diagnosable from recorded state.
			report, err := s.PollOnceWithOptions(ctx, PollOptions{IMAPSearch: IMAPSearchUnseen, MarkSeen: true})
			if err != nil {
				log.Warn().Err(err).Msg("mail: poll cycle failed")
				continue
			}
			// A cycle that DELIVERED or DROPPED/skipped something is INFO (it changed state, and a
			// dropped operator/contact email must be visible); a routine "nothing new" cycle is
			// DEBUG so a 30s poll doesn't emit ~2,880 INFO lines/day of noise. The counters ride
			// whichever level so the poller stays diagnosable (Rule 14 / no-silent-failures).
			active := report.Delivered > 0 || len(report.DroppedSenders) > 0 || report.SkippedSender > 0 || report.SkippedSubject > 0
			ev := log.Debug()
			if active {
				ev = log.Info()
			}
			ev = ev.
				Int("searched", report.Searched).
				Int("delivered", report.Delivered).
				Int("skipped_sender", report.SkippedSender).
				Int("skipped_subject", report.SkippedSubject)
			if len(report.DroppedSenders) > 0 {
				ev = ev.Strs("dropped_senders", report.DroppedSenders)
			}
			ev.Msg("mail: poll cycle complete")
		}
	}
}

func (s *Service) PollOnce(ctx context.Context) error {
	_, err := s.PollOnceWithOptions(ctx, PollOptions{IMAPSearch: IMAPSearchUnseen, MarkSeen: true})
	return err
}

func (s *Service) PollOnceWithOptions(ctx context.Context, opts PollOptions) (PollReport, error) {
	if s.cfg.IMAPHost != "" {
		return s.pollIMAP(ctx, opts)
	}
	if s.cfg.POP3Host != "" {
		return PollReport{}, s.pollPOP3(ctx)
	}
	return PollReport{}, nil
}

func (s *Service) smtpDomain() string {
	parts := strings.SplitN(s.cfg.FromAddress, "@", 2)
	if len(parts) == 2 {
		return parts[1]
	}
	return s.cfg.SMTPHost
}

func (s *Service) SMTPDomain() string {
	return s.smtpDomain()
}

func (s *Service) isSenderAllowed(sender string) bool {
	// The agent's own mail is never inbound, whatever the allowlist says. A reply to itself came
	// back as a new message and the agent answered it again, every few minutes (2026-12-05).
	if own := normalizedEmailAddress(s.cfg.FromAddress); own != "" && normalizedEmailAddress(sender) == own {
		log.Warn().Msg("mail: dropped a message from the agent's own address; an agent never answers its own mail")
		return false
	}
	if len(s.cfg.AllowedSenders) == 0 {
		return !s.cfg.DenyOnEmpty
	}
	lower := normalizedEmailAddress(sender)
	for _, allowed := range s.cfg.AllowedSenders {
		if normalizedEmailAddress(allowed) == lower {
			return true
		}
	}
	return false
}

func (s *Service) SenderAllowed(sender string) bool {
	return s.isSenderAllowed(sender)
}

func truncateBody(body string) string {
	if len(body) > MaxBodyBytes {
		return textutil.TruncateBytes(body, MaxBodyBytes)
	}
	return body
}

func normalizedEmailAddress(value string) string {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return ""
	}
	if addr, err := netmail.ParseAddress(trimmed); err == nil {
		return strings.ToLower(strings.TrimSpace(addr.Address))
	}
	return strings.ToLower(trimmed)
}

// settingsFailure marks a send failure that comes from the mail settings, not from the server or
// the network. The same settings fail the same way on every retry.
type settingsFailure struct{ err error }

func (e settingsFailure) Error() string { return e.err.Error() }
func (e settingsFailure) Unwrap() error { return e.err }

// clientAuthRefusal marks an auth error that net/smtp raised itself, without a server reply and
// without a network failure: for example "unencrypted connection", where the client will not send
// the password on a connection it does not know is TLS. Nothing on the server changes that.
func clientAuthRefusal(err error) error {
	var reply *textproto.Error
	var netErr net.Error
	if errors.As(err, &reply) || errors.As(err, &netErr) || errors.Is(err, io.EOF) {
		return err
	}
	return settingsFailure{err}
}

// permanentSendFailure reports whether a failure before DATA will fail again on a retry: an SMTP
// 5xx reply, a certificate or TLS-mode error, or a settings failure. A 4xx reply (greylisting,
// a busy server) and a network failure are transient, and a retry can succeed.
func permanentSendFailure(err error) bool {
	var settings settingsFailure
	if errors.As(err, &settings) {
		return true
	}
	var reply *textproto.Error
	if errors.As(err, &reply) {
		return reply.Code >= smtpPermanentReplyMin
	}
	var certVerify *tls.CertificateVerificationError
	var unknownCA x509.UnknownAuthorityError
	var hostname x509.HostnameError
	var invalid x509.CertificateInvalidError
	var tlsMode tls.RecordHeaderError
	return errors.As(err, &certVerify) || errors.As(err, &unknownCA) || errors.As(err, &hostname) ||
		errors.As(err, &invalid) || errors.As(err, &tlsMode)
}

// smtpPermanentReplyMin is the first SMTP reply code of the permanent-failure class (RFC 5321 4.2.1).
const smtpPermanentReplyMin = 500
