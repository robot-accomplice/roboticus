package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	netmail "net/mail"
	"strings"
	"time"

	"github.com/rs/zerolog/log"

	"roboticus/internal/core"
	"roboticus/internal/mail"
)

// MailSender is the send seam of the send_email tool (KOP-293 gap 7).
// *mail.Service satisfies it; tests inject a fake.
type MailSender interface {
	SendWithResult(ctx context.Context, msg mail.OutboundMessage) (mail.SendResult, error)
}

const (
	// sendEmailMaxAttempts bounds the retry. Only a refusal that proves the
	// message did not go out is retried, so the bound limits delay, not copies.
	sendEmailMaxAttempts = 3
	// sendEmailBackoff is the wait before the second attempt. It doubles for
	// each later attempt.
	sendEmailBackoff = 2 * time.Second
	// sendEmailKeyPrefix names the tool in the outbox ledger key.
	sendEmailKeyPrefix = "send_email:"
)

// SendEmailTool sends one plain-text email from the configured account.
//
// It is RiskDangerous: the approval gate is the only control on the
// recipient. A repeated identical call in one session sends once, because
// the ledger key is the session plus the content.
type SendEmailTool struct {
	Sender         MailSender
	Accounts       map[string]MailSender // other accounts by name
	AccountAliases map[string]string     // lowercased email/username -> canonical account name
	// OperatorEmails are the operator's own addresses (OPERATOR.toml [identity] emails). A send
	// marked to_operator goes only to one of them.
	OperatorEmails []core.OperatorEmail
	// wait sleeps between attempts. Nil uses a timer that stops on ctx.
	wait func(ctx context.Context, d time.Duration) error
}

func (t *SendEmailTool) Name() string    { return toolNameSendEmail }
func (t *SendEmailTool) Risk() RiskLevel { return RiskDangerous }
func (t *SendEmailTool) Description() string {
	return "Send a plain-text email from the configured account. Needs approval. An identical email in the same session is sent only once."
}

func (t *SendEmailTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {` + mailAccountSchema + `,
			"to": {"type": "string", "description": "One recipient address"},
			"to_operator": {"type": "boolean", "description": "Set true when the email is for the operator, the person you serve (\"send me\"). The tool then sends only to the operator's own address."},
			"cc": {"type": "array", "items": {"type": "string"}, "description": "Optional carbon-copy addresses"},
			"subject": {"type": "string", "description": "Subject line"},
			"body": {"type": "string", "description": "Plain-text body"}
		},
		"required": ["to", "subject", "body"]
	}`)
}

func (t *SendEmailTool) Execute(ctx context.Context, params string, tctx *Context) (*Result, error) {
	var p struct {
		mailAccount
		To         string   `json:"to"`
		ToOperator bool     `json:"to_operator"`
		Cc         []string `json:"cc"`
		Subject    string   `json:"subject"`
		Body       string   `json:"body"`
	}
	if err := parseMailArgs(params, &p); err != nil {
		return nil, err
	}
	addr, err := netmail.ParseAddress(strings.TrimSpace(p.To))
	if err != nil {
		return nil, fmt.Errorf("to is not one valid email address: %w", err)
	}
	if p.ToOperator {
		if err := t.checkOperatorRecipient(addr.Address); err != nil {
			return nil, err
		}
	}
	cc, err := parseCcAddresses(p.Cc)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.Subject) == "" || strings.TrimSpace(p.Body) == "" {
		return nil, fmt.Errorf("subject and body are required")
	}

	sender, err := pickAccountWithAliases(p.Account, t.Sender, t.Accounts, t.AccountAliases)
	if err != nil {
		return nil, err
	}
	if sender == nil {
		return nil, fmt.Errorf("email sending is not configured")
	}
	msg := mail.OutboundMessage{
		To:             addr.Address,
		Cc:             cc,
		Body:           p.Body,
		Metadata:       map[string]any{"subject": p.Subject},
		IdempotencyKey: sendEmailKey(tctx, p.Account, mail.RecipientsField(addr.Address, cc), p.Subject, p.Body),
	}
	result, attempts, err := t.sendWithRetry(ctx, sender, msg)
	if err != nil {
		return nil, fmt.Errorf("send_email to %s from account %s failed after %d attempt(s): %w", msg.To, accountLabel(p.Account), attempts, err)
	}
	if result == mail.SendResultDuplicate {
		return &Result{Output: fmt.Sprintf("Not sent again: this session already sent an identical email to %s (subject %q).", msg.To, p.Subject)}, nil
	}
	return &Result{Output: fmt.Sprintf("Sent to %s%s (subject %q).", msg.To, ccClause(cc), p.Subject)}, nil
}

// parseCcAddresses validates each CC address. One bad address refuses the whole
// send: dropping it silently would send a message the operator did not approve.
func parseCcAddresses(raw []string) ([]string, error) {
	cc := make([]string, 0, len(raw))
	for _, r := range raw {
		addr, err := netmail.ParseAddress(strings.TrimSpace(r))
		if err != nil {
			return nil, fmt.Errorf("cc %q is not one valid email address: %w", r, err)
		}
		cc = append(cc, addr.Address)
	}
	return cc, nil
}

// ccClause names the CC recipients in the result, which is the evidence the
// model reports from.
func ccClause(cc []string) string {
	if len(cc) == 0 {
		return ""
	}
	return " (cc " + strings.Join(cc, ", ") + ")"
}

// sendWithRetry retries ONLY mail.ErrSendNotAccepted: the server refused the
// message before any body byte, so no copy exists and the ledger claim was
// released. It does not retry mail.ErrSendRefused, a failure that a retry
// cannot change (a 5xx reply, a certificate, a login the client will not send):
// the retries only delayed the answer. Every other error stops at once. ErrSendOutcomeUnknown most of all:
// the message may be out, and a retry could send a second copy.
func (t *SendEmailTool) sendWithRetry(ctx context.Context, sender MailSender, msg mail.OutboundMessage) (mail.SendResult, int, error) {
	wait := t.wait
	if wait == nil {
		wait = waitOrDone
	}
	delay := sendEmailBackoff
	for attempt := 1; ; attempt++ {
		result, err := sender.SendWithResult(ctx, msg)
		if err == nil || !errors.Is(err, mail.ErrSendNotAccepted) || errors.Is(err, mail.ErrSendRefused) || attempt == sendEmailMaxAttempts {
			return result, attempt, err
		}
		log.Warn().Err(err).Str("to", msg.To).Str("key", msg.IdempotencyKey).Int("attempt", attempt).
			Dur("retry_in", delay).Str("error_text", err.Error()).
			Msg("send_email: server did not accept the message; retrying")
		if werr := wait(ctx, delay); werr != nil {
			return result, attempt, errors.Join(err, werr)
		}
		delay *= 2
	}
}

// sendEmailKey binds the ledger claim to the session and the content. No
// session means no key, so no dedup: a key without a session would block the
// same text to the same person forever, in every later session. Every account
// shares one ledger, so a non-primary account adds its name: otherwise a send
// from it would be refused as a duplicate of the same text from the primary.
// The primary keeps the old key, so claims made before accounts existed hold.
func sendEmailKey(tctx *Context, account, to, subject, body string) string {
	if tctx == nil || tctx.SessionID == "" {
		return ""
	}
	if account != "" && account != core.EmailPrimaryAccountName {
		return sendEmailKeyPrefix + account + ":" + tctx.SessionID + ":" + mail.PayloadHash(to, "", subject, body, "")
	}
	return sendEmailKeyPrefix + tctx.SessionID + ":" + mail.PayloadHash(to, "", subject, body, "")
}

func waitOrDone(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// ApprovalQuestion describes one email to the person who must approve it (ApprovalDescriber).
// The subject and the body are both quoted: a person approves what the mail SAYS, not its address
// fields alone.
//
// THE ACCOUNT IS NAMED WHENEVER IT IS NOT THE PRIMARY ONE. Execute routes on it (pickAccount), so
// the model chooses WHICH MAILBOX speaks. A question that hides that asks the reader to approve
// mail sent as somebody else.
func (t *SendEmailTool) ApprovalQuestion(args, _ string) string {
	var p struct {
		mailAccount
		To      string   `json:"to"`
		Cc      []string `json:"cc"`
		Subject string   `json:"subject"`
		Body    string   `json:"body"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(args)), &p); err != nil {
		return ""
	}
	to := strings.TrimSpace(p.To)
	body := strings.TrimSpace(p.Body)
	if to == "" || body == "" {
		return ""
	}
	if cc := strings.TrimSpace(strings.Join(p.Cc, ", ")); cc != "" {
		to += ", copying " + cc
	}
	from := ""
	if account := strings.TrimSpace(p.Account); account != "" && account != core.EmailPrimaryAccountName {
		from = fmt.Sprintf(" from the %s account", account)
	}
	return fmt.Sprintf("May I send this email%s to %s?\n\nSubject: %s\n\n%s",
		from, to, quoteForApproval(p.Subject), quoteForApproval(body))
}

// checkOperatorRecipient refuses a send meant for the operator to an address that is not the
// operator's own. The model once took another person's address from memory as the operator's and
// sent the operator's email to that person. The error says what to do, and nothing is sent.
func (t *SendEmailTool) checkOperatorRecipient(to string) error {
	if len(t.OperatorEmails) == 0 {
		return fmt.Errorf("nothing was sent: the operator's own email address is not set (OPERATOR.toml [identity] emails); ask the operator for it")
	}
	own := make([]string, 0, len(t.OperatorEmails))
	for _, e := range t.OperatorEmails {
		if strings.EqualFold(strings.TrimSpace(e.Address), to) {
			return nil
		}
		own = append(own, e.String())
	}
	return fmt.Errorf("nothing was sent: %s is not the operator's own address; the operator's addresses are %s", to, strings.Join(own, ", "))
}
