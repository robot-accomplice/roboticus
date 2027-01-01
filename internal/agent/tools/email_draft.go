package tools

import (
	"context"
	"encoding/json"
	"fmt"
	netmail "net/mail"
	"strings"

	"roboticus/internal/mail"
)

// MailDrafter is the seam of the draft_email tool (KOP-293 gap 6).
// *mail.Service satisfies it; tests inject a fake.
type MailDrafter interface {
	SaveDraft(ctx context.Context, to, subject, body string) (mail.DraftResult, error)
}

// DraftEmailTool saves an email in the operator's \Drafts folder. Nothing is
// sent: the operator reviews and sends it from the mail client. It is
// RiskDangerous because it writes into the operator's mailbox.
type DraftEmailTool struct {
	Drafter        MailDrafter
	Accounts       map[string]MailDrafter // other accounts by name
	AccountAliases map[string]string      // lowercased email/username -> canonical account name
}

func (t *DraftEmailTool) Name() string    { return "draft_email" }
func (t *DraftEmailTool) Risk() RiskLevel { return RiskDangerous }
func (t *DraftEmailTool) Description() string {
	return `Save a plain-text email as a draft in the folder the server marks \Drafts, for the operator to review and send. Does not send.`
}

func (t *DraftEmailTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {` + mailAccountSchema + `,
			"to": {"type": "string", "description": "One recipient address"},
			"subject": {"type": "string", "description": "Subject line"},
			"body": {"type": "string", "description": "Plain-text body"}
		},
		"required": ["to", "subject", "body"]
	}`)
}

func (t *DraftEmailTool) Execute(ctx context.Context, params string, _ *Context) (*Result, error) {
	var p struct {
		mailAccount
		To      string `json:"to"`
		Subject string `json:"subject"`
		Body    string `json:"body"`
	}
	if err := parseMailArgs(params, &p); err != nil {
		return nil, err
	}
	addr, err := netmail.ParseAddress(strings.TrimSpace(p.To))
	if err != nil {
		return nil, fmt.Errorf("to is not one valid email address: %w", err)
	}
	if strings.TrimSpace(p.Subject) == "" || strings.TrimSpace(p.Body) == "" {
		return nil, fmt.Errorf("subject and body are required")
	}
	drafter, err := pickAccountWithAliases(p.Account, t.Drafter, t.Accounts, t.AccountAliases)
	if err != nil {
		return nil, err
	}
	if drafter == nil {
		return nil, fmt.Errorf("email drafts are not configured")
	}
	draft, err := drafter.SaveDraft(ctx, addr.Address, p.Subject, p.Body)
	if err != nil {
		return nil, fmt.Errorf("saving draft in account %s: %w", accountLabel(p.Account), err)
	}
	return &Result{Output: fmt.Sprintf("Saved a draft to %s in %s (uid %d). It is not delivered until the operator reviews it.",
		addr.Address, draft.Folder, draft.UID)}, nil
}
