package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"roboticus/internal/mail"
)

// InboxReader is the read-only inbox seam EmailInboxTool needs. *mail.Service
// satisfies it via ListRecent; tests inject a fake.
type InboxReader interface {
	ListRecent(ctx context.Context, sinceDays, limit int) ([]mail.RecentMessage, error)
}

// EmailInboxTool lets the agent read recent messages from the configured
// mailbox so it can summarize them. It is READ-ONLY — the underlying fetch uses
// BODY.PEEK, so summarizing the inbox never marks the user's mail as seen.
type EmailInboxTool struct {
	Reader         InboxReader
	Accounts       map[string]InboxReader // other accounts by name
	AccountAliases map[string]string      // lowercased email/username -> canonical account name
}

func (t *EmailInboxTool) Name() string { return toolNameReadInbox }

// ParallelSafe opts this read-only tool in to concurrent execution within one model response.
func (t *EmailInboxTool) ParallelSafe() bool { return true }

func (t *EmailInboxTool) Description() string {
	return "Read recent emails from the configured inbox (read-only; does not mark mail as read) so they can be summarized. Parameters: days (lookback window, default 10), limit (max messages, default 25)."
}

func (t *EmailInboxTool) Risk() RiskLevel { return RiskCaution }

func (t *EmailInboxTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {` + mailAccountSchema + `,
			"days": {"type": "integer", "description": "Lookback window in days (default 10)"},
			"limit": {"type": "integer", "description": "Maximum messages to read (default 25, max 100)"}
		}
	}`)
}

func (t *EmailInboxTool) Execute(ctx context.Context, params string, _ *Context) (*Result, error) {
	var p struct {
		mailAccount
		Days  int `json:"days"`
		Limit int `json:"limit"`
	}
	if strings.TrimSpace(params) != "" {
		if err := json.Unmarshal([]byte(params), &p); err != nil {
			return nil, fmt.Errorf("invalid arguments: %w", err)
		}
	}
	if p.Days <= 0 {
		p.Days = 10
	}
	if p.Limit <= 0 {
		p.Limit = 25
	}
	if p.Limit > 100 {
		p.Limit = 100
	}

	reader, err := pickAccountWithAliases(p.Account, t.Reader, t.Accounts, t.AccountAliases)
	if err != nil {
		return nil, err
	}
	if reader == nil {
		return nil, fmt.Errorf("email inbox is not configured")
	}
	msgs, err := reader.ListRecent(ctx, p.Days, p.Limit)
	if err != nil {
		return nil, fmt.Errorf("reading inbox in account %s: %w", accountLabel(p.Account), err)
	}
	if len(msgs) == 0 {
		return &Result{Output: fmt.Sprintf("No emails found in the last %d days.", p.Days)}, nil
	}

	var sb strings.Builder
	fmt.Fprintf(&sb, "%d message(s) from the last %d days:\n\n", len(msgs), p.Days)
	for i, m := range msgs {
		fmt.Fprintf(&sb, "--- Message %d ---\nFrom: %s\nDate: %s\nSubject: %s\n\n%s\n\n",
			i+1, m.From, m.Date, m.Subject, m.Body)
	}
	return &Result{Output: sb.String()}, nil
}
