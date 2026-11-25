package mail

import (
	"context"
	"time"
)

const (
	PlatformEmail = "email"

	DefaultSMTPPort        = 587
	DefaultIMAPPort        = 993
	DefaultPOP3Port        = 995
	DefaultPollIntervalSec = 30
	MaxBodyBytes           = 1 << 20
	MaxIMAPLineBytes       = 1 << 20
	// MaxRawMessageBytes bounds the raw message held for sender verification. Larger than
	// MaxBodyBytes because it also carries headers and attachments. Over it, the raw message is
	// dropped and the sender cannot verify, which fails closed.
	MaxRawMessageBytes = 10 << 20

	defaultSubject = "Re: Conversation"

	SecurityAuto     = "auto"
	SecurityTLS      = "tls"
	SecurityPlain    = "plain"
	SecurityStartTLS = "starttls"
)

type Config struct {
	FromAddress  string
	SMTPHost     string
	SMTPPort     int
	SMTPSecurity string
	IMAPHost     string
	IMAPPort     int
	IMAPSecurity string
	POP3Host     string
	POP3Port     int
	POP3Security string
	Username     string
	Password     string
	OAuth2Token  string
	// TokenSource, when set, supplies the OAuth2 access token for IMAP and SMTP XOAUTH2 and
	// takes precedence over the static OAuth2Token. It refreshes an expired token.
	TokenSource    TokenSource
	AllowedSenders []string
	DenyOnEmpty    bool
	PollInterval   int
}

// TokenSource supplies a current OAuth2 access token. Invalidate drops the cached token after
// the server refused it, so the next Token call refreshes instead of presenting it again.
type TokenSource interface {
	Token(ctx context.Context) (string, error)
	Invalidate()
}

type InboundMessage struct {
	ID      string
	From    string
	Subject string
	Body    string
	// RawMessage is the whole message exactly as received (CRLF line ends, headers and body,
	// NOT truncated). A DKIM signature covers these exact bytes, and Authentication-Results
	// is read from its header block, so neither can be checked from the trimmed fields above.
	// It is transient: it can hold the full body and every header, so nothing may store or
	// log it wholesale. Verify it, record only the verdict, and drop it. Nil when the message
	// exceeded MaxRawMessageBytes or the transport could not supply it.
	RawMessage []byte
	Timestamp  time.Time
	Metadata   map[string]any
}

type OutboundMessage struct {
	To string
	// Cc lists the carbon-copy recipients. Each address gets its own RCPT TO and is named in the
	// Cc header: SMTP delivers to the envelope, so a header-only CC would reach nobody.
	Cc       []string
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
