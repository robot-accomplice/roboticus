package mail

import "time"

const (
	PlatformEmail = "email"

	DefaultSMTPPort        = 587
	DefaultIMAPPort        = 993
	DefaultPOP3Port        = 995
	DefaultPollIntervalSec = 30
	MaxBodyBytes           = 1 << 20
	MaxIMAPLineBytes       = 1 << 20

	defaultSubject = "Re: Conversation"

	SecurityAuto     = "auto"
	SecurityTLS      = "tls"
	SecurityPlain    = "plain"
	SecurityStartTLS = "starttls"
)

type Config struct {
	FromAddress    string
	SMTPHost       string
	SMTPPort       int
	SMTPSecurity   string
	IMAPHost       string
	IMAPPort       int
	IMAPSecurity   string
	POP3Host       string
	POP3Port       int
	POP3Security   string
	Username       string
	Password       string
	OAuth2Token    string
	AllowedSenders []string
	DenyOnEmpty    bool
	PollInterval   int
}

type InboundMessage struct {
	ID        string
	From      string
	Subject   string
	Body      string
	Timestamp time.Time
	Metadata  map[string]any
}

type OutboundMessage struct {
	To       string
	Body     string
	Metadata map[string]any
	// IdempotencyKey identifies this logical message. When set AND a send ledger is wired, Send
	// claims it before dialing SMTP, so a resend of the same message is skipped rather than
	// delivered a second time. Empty means no dedup: the message is sent unconditionally.
	IdempotencyKey string
	// ApprovalID is the approval that authorised this message, when one did. It is part of the
	// payload hash only when non-empty, so an approval for one message cannot be shown to match a
	// different message sent under the same key. Empty for messages that needed no approval.
	ApprovalID string
}

type PollOptions struct {
	IMAPSearch      string
	SubjectContains string
	MarkSeen        bool
}

type PollReport struct {
	Searched       int
	Delivered      int
	SkippedSender  int
	SkippedSubject int
	SampleSubjects []string
	// DroppedSenders is a bounded, distinct sample of the from-addresses rejected by the
	// allowlist this cycle. Surfaced so a dropped operator/contact email is VISIBLE at INFO
	// (Rule 14 / no-silent-failures) — the allowlist silently eating real inbound was
	// invisible because the per-message drop logged only at DEBUG.
	DroppedSenders []string
}

func DefaultConfig(cfg Config) Config {
	if cfg.SMTPPort == 0 {
		cfg.SMTPPort = DefaultSMTPPort
	}
	if cfg.IMAPPort == 0 {
		cfg.IMAPPort = DefaultIMAPPort
	}
	if cfg.POP3Port == 0 {
		cfg.POP3Port = DefaultPOP3Port
	}
	if cfg.SMTPSecurity == "" {
		cfg.SMTPSecurity = SecurityAuto
	}
	if cfg.IMAPSecurity == "" {
		cfg.IMAPSecurity = SecurityAuto
	}
	if cfg.POP3Security == "" {
		cfg.POP3Security = SecurityAuto
	}
	if cfg.PollInterval == 0 {
		cfg.PollInterval = DefaultPollIntervalSec
	}
	return cfg
}
