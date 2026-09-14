package mail

import (
	"context"
	"fmt"
	"kopos/internal/textutil"
	netmail "net/mail"
	"net/smtp"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/rs/zerolog/log"
)

type Service struct {
	cfg     Config
	mu      sync.Mutex
	buffer  []InboundMessage
	threads map[string]string
	seenPOP map[string]bool
	// sendLedger, when wired, deduplicates outbound mail by idempotency key. See send_ledger.go.
	sendLedger SendLedger
}

func NewService(cfg Config) *Service {
	cfg = DefaultConfig(cfg)
	return &Service{
		cfg:     cfg,
		threads: make(map[string]string),
		seenPOP: make(map[string]bool),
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

func (s *Service) Send(ctx context.Context, msg OutboundMessage) error {
	// Claim BEFORE building or dialing. The window this closes is a successful SMTP handoff followed
	// by a crash, so anything recorded after the send is written too late to help (KOP-110 (#344)).
	if !s.claimSend(ctx, msg) {
		return nil
	}

	messageID := fmt.Sprintf("<%s@%s>", uuid.New().String(), s.smtpDomain())

	var headers strings.Builder
	fmt.Fprintf(&headers, "From: %s\r\n", s.cfg.FromAddress)
	fmt.Fprintf(&headers, "To: %s\r\n", msg.To)
	fmt.Fprintf(&headers, "Message-ID: %s\r\n", messageID)
	fmt.Fprintf(&headers, "Date: %s\r\n", time.Now().UTC().Format(time.RFC1123Z))

	subject := defaultSubject
	if s, ok := msg.Metadata["subject"].(string); ok && s != "" {
		subject = s
	}
	fmt.Fprintf(&headers, "Subject: %s\r\n", subject)

	s.mu.Lock()
	if lastMsgID, ok := s.threads[msg.To]; ok {
		fmt.Fprintf(&headers, "In-Reply-To: %s\r\n", lastMsgID)
		fmt.Fprintf(&headers, "References: %s\r\n", lastMsgID)
	}
	s.threads[msg.To] = messageID
	s.mu.Unlock()

	headers.WriteString("MIME-Version: 1.0\r\n")
	headers.WriteString("Content-Type: text/plain; charset=UTF-8\r\n")
	headers.WriteString("\r\n")

	if err := s.smtpSend(ctx, msg.To, headers.String()+msg.Body); err != nil {
		// The send failed, so the claim must not outlive it: a retry of a message that never went
		// out has to be allowed through, or one SMTP blip silently cancels the message for good.
		s.releaseSend(ctx, msg)
		return fmt.Errorf("email smtp send: %w", err)
	}

	log.Debug().Str("to", msg.To).Msg("email sent")
	return nil
}

// smtpSend delivers one message over a connection dialed with the configured
// SMTP transport security. STARTTLS (a local bridge such as Proton Bridge)
// connects plain and upgrades in-protocol; implicit-TLS and plain are dialed
// directly by dialMailTransport. Authentication runs only over a secured
// connection (after the STARTTLS upgrade or on an implicit-TLS dial).
func (s *Service) smtpSend(ctx context.Context, to, payload string) error {
	conn, err := dialMailTransport(ctx, s.cfg.SMTPHost, s.cfg.SMTPPort, s.cfg.SMTPSecurity)
	if err != nil {
		return fmt.Errorf("dial: %w", err)
	}
	client, err := smtp.NewClient(conn, s.cfg.SMTPHost)
	if err != nil {
		_ = conn.Close()
		return fmt.Errorf("client: %w", err)
	}
	defer func() { _ = client.Close() }()

	if wantsStartTLS(s.cfg.SMTPSecurity) {
		if err := client.StartTLS(mailTLSConfig(s.cfg.SMTPHost)); err != nil {
			return fmt.Errorf("starttls: %w", err)
		}
	}
	if s.cfg.Username != "" {
		if err := client.Auth(smtp.PlainAuth("", s.cfg.Username, s.cfg.Password, s.cfg.SMTPHost)); err != nil {
			return fmt.Errorf("auth: %w", err)
		}
	}
	if err := client.Mail(s.cfg.FromAddress); err != nil {
		return fmt.Errorf("mail from: %w", err)
	}
	if err := client.Rcpt(to); err != nil {
		return fmt.Errorf("rcpt to: %w", err)
	}
	w, err := client.Data()
	if err != nil {
		return fmt.Errorf("data: %w", err)
	}
	if _, err := w.Write([]byte(payload)); err != nil {
		return fmt.Errorf("write body: %w", err)
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("close body: %w", err)
	}
	return client.Quit()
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
