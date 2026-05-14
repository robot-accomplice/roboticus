package mail

import (
	"context"
	"fmt"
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

func (s *Service) Send(_ context.Context, msg OutboundMessage) error {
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

	addr := fmt.Sprintf("%s:%d", s.cfg.SMTPHost, s.cfg.SMTPPort)
	auth := smtp.PlainAuth("", s.cfg.Username, s.cfg.Password, s.cfg.SMTPHost)
	if err := smtp.SendMail(addr, auth, s.cfg.FromAddress, []string{msg.To}, []byte(headers.String()+msg.Body)); err != nil {
		return fmt.Errorf("email smtp send: %w", err)
	}

	log.Debug().Str("to", msg.To).Msg("email sent")
	return nil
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
			if err := s.PollOnce(ctx); err != nil {
				log.Debug().Err(err).Msg("mail poll error")
			}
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
		return body[:MaxBodyBytes]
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
