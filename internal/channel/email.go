package channel

import (
	"context"

	"roboticus/internal/mail"
)

type EmailConfig struct {
	FromAddress    string   `mapstructure:"from_address"`
	SMTPHost       string   `mapstructure:"smtp_host"`
	SMTPPort       int      `mapstructure:"smtp_port"`
	SMTPSecurity   string   `mapstructure:"smtp_security"`
	IMAPHost       string   `mapstructure:"imap_host"`
	IMAPPort       int      `mapstructure:"imap_port"`
	IMAPSecurity   string   `mapstructure:"imap_security"`
	POP3Host       string   `mapstructure:"pop3_host"`
	POP3Port       int      `mapstructure:"pop3_port"`
	POP3Security   string   `mapstructure:"pop3_security"`
	Username       string   `mapstructure:"username"`
	Password       string   `mapstructure:"password"`
	OAuth2Token    string   `mapstructure:"oauth2_token"`
	AllowedSenders []string `mapstructure:"allowed_senders"`
	DenyOnEmpty    bool     `mapstructure:"deny_on_empty"`
	PollInterval   int      `mapstructure:"poll_interval"`
}

const (
	DefaultSMTPPort        = mail.DefaultSMTPPort
	DefaultIMAPPort        = mail.DefaultIMAPPort
	DefaultPOP3Port        = mail.DefaultPOP3Port
	DefaultPollIntervalSec = mail.DefaultPollIntervalSec
	DefaultMailSecurity    = mail.SecurityAuto
	MaxEmailBodyBytes      = mail.MaxBodyBytes
)

type EmailAdapter struct {
	cfg     EmailConfig
	service *mail.Service
	// authservID and dkim are set by SetSenderAuth. See verifySender.
	authservID string
	dkim       *DKIMVerifier
}

func NewEmailAdapter(cfg EmailConfig) *EmailAdapter {
	service := mail.NewService(mailConfig(cfg))
	effective := service.Config()
	cfg.SMTPPort = effective.SMTPPort
	cfg.IMAPPort = effective.IMAPPort
	cfg.POP3Port = effective.POP3Port
	cfg.SMTPSecurity = effective.SMTPSecurity
	cfg.IMAPSecurity = effective.IMAPSecurity
	cfg.POP3Security = effective.POP3Security
	cfg.PollInterval = effective.PollInterval
	cfg.DenyOnEmpty = effective.DenyOnEmpty
	return &EmailAdapter{cfg: cfg, service: service}
}

func NewEmailAdapterFromMailConfig(cfg mail.Config) *EmailAdapter {
	service := mail.NewService(cfg)
	effective := service.Config()
	return &EmailAdapter{cfg: emailConfig(effective), service: service}
}

func (e *EmailAdapter) PlatformName() string { return mail.PlatformEmail }

// SetSendLedger wires durable outbound dedup. Without it email is send-unconditionally, which is
// what it always was (KOP-110 (#344)): a retry of a turn that already sent mail produced a second, fully
// distinct message with a fresh random Message-ID and nothing in the framework could tell.
func (e *EmailAdapter) SetSendLedger(ledger mail.SendLedger) {
	e.service.SetSendLedger(ledger)
}

// SetThreadStore wires the durable thread model (KOP-293 gap 4). Without it a reply threads only
// until the next restart.
func (e *EmailAdapter) SetThreadStore(store mail.ThreadStore) {
	e.service.SetThreadStore(store)
}

func (e *EmailAdapter) PushMessage(msg InboundMessage) {
	e.service.PushMessage(mail.InboundMessage{
		ID:        msg.ID,
		From:      msg.SenderID,
		Subject:   metadataString(msg.Metadata, "subject"),
		Body:      msg.Content,
		Timestamp: msg.Timestamp,
		Metadata:  msg.Metadata,
	})
}

func (e *EmailAdapter) Recv(ctx context.Context) (*InboundMessage, error) {
	msg, err := e.service.Recv(ctx)
	if err != nil || msg == nil {
		return nil, err
	}
	auth := e.verifySender(ctx, msg.From, msg.RawMessage)
	msg.RawMessage = nil // transient: only the verdict travels on
	return &InboundMessage{
		ID:         msg.ID,
		Platform:   mail.PlatformEmail,
		SenderID:   msg.From,
		ChatID:     msg.From,
		Content:    msg.Body,
		Timestamp:  msg.Timestamp,
		Metadata:   msg.Metadata,
		SenderAuth: auth,
	}, nil
}

func (e *EmailAdapter) Send(ctx context.Context, msg OutboundMessage) error {
	return e.service.Send(ctx, mail.OutboundMessage{
		To:             msg.RecipientID,
		Body:           msg.Content,
		Metadata:       msg.Metadata,
		IdempotencyKey: msg.IdempotencyKey,
		ApprovalID:     msg.ApprovalID,
	})
}

func (e *EmailAdapter) StartIMAPPoller(ctx context.Context) error {
	return e.service.StartPoller(ctx)
}

func (e *EmailAdapter) StartMailPoller(ctx context.Context) error {
	return e.service.StartPoller(ctx)
}

func (e *EmailAdapter) PollOnce(ctx context.Context) error {
	return e.service.PollOnce(ctx)
}

func (e *EmailAdapter) smtpDomain() string {
	return e.service.SMTPDomain()
}

func (e *EmailAdapter) isSenderAllowed(sender string) bool {
	return e.service.SenderAllowed(sender)
}

func mailConfig(cfg EmailConfig) mail.Config {
	return mail.Config{
		FromAddress:    cfg.FromAddress,
		SMTPHost:       cfg.SMTPHost,
		SMTPPort:       cfg.SMTPPort,
		SMTPSecurity:   cfg.SMTPSecurity,
		IMAPHost:       cfg.IMAPHost,
		IMAPPort:       cfg.IMAPPort,
		IMAPSecurity:   cfg.IMAPSecurity,
		POP3Host:       cfg.POP3Host,
		POP3Port:       cfg.POP3Port,
		POP3Security:   cfg.POP3Security,
		Username:       cfg.Username,
		Password:       cfg.Password,
		OAuth2Token:    cfg.OAuth2Token,
		AllowedSenders: cfg.AllowedSenders,
		DenyOnEmpty:    cfg.DenyOnEmpty,
		PollInterval:   cfg.PollInterval,
	}
}

func emailConfig(cfg mail.Config) EmailConfig {
	return EmailConfig{
		FromAddress:    cfg.FromAddress,
		SMTPHost:       cfg.SMTPHost,
		SMTPPort:       cfg.SMTPPort,
		SMTPSecurity:   cfg.SMTPSecurity,
		IMAPHost:       cfg.IMAPHost,
		IMAPPort:       cfg.IMAPPort,
		IMAPSecurity:   cfg.IMAPSecurity,
		POP3Host:       cfg.POP3Host,
		POP3Port:       cfg.POP3Port,
		POP3Security:   cfg.POP3Security,
		Username:       cfg.Username,
		Password:       cfg.Password,
		OAuth2Token:    cfg.OAuth2Token,
		AllowedSenders: cfg.AllowedSenders,
		DenyOnEmpty:    cfg.DenyOnEmpty,
		PollInterval:   cfg.PollInterval,
	}
}

func metadataString(metadata map[string]any, key string) string {
	if metadata == nil {
		return ""
	}
	value, _ := metadata[key].(string)
	return value
}
