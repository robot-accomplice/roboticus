package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"roboticus/internal/core"
	"roboticus/internal/mail"
)

// Mailbox is the folder and message seam the mailbox tools need (KOP-293 gap
// 5). *mail.Service satisfies it; tests inject a fake. Every message is named
// by its IMAP UID in a folder, so a move of one message does not change the
// name of another.
type Mailbox interface {
	SearchMail(ctx context.Context, q mail.SearchQuery) ([]mail.MailSummary, error)
	ReadMail(ctx context.Context, folder string, uid int) (mail.MailItem, error)
	MoveMail(ctx context.Context, folder string, uid int, dest string) error
	ArchiveMail(ctx context.Context, folder string, uid int) (string, error)
	ListFolders(ctx context.Context) ([]mail.MailFolder, error)
}

// mailRef names one message: a folder ("" means INBOX) and a UID in it.
type mailRef struct {
	mailAccount
	Folder string `json:"folder"`
	UID    int    `json:"uid"`
}

// mailAccount is the optional "account" argument every mail tool takes (KOP-293
// gap 2). It is embedded in each tool's argument struct.
type mailAccount struct {
	Account string `json:"account"`
}

const mailAccountSchema = `
			"account": {"type": "string", "description": "Mail account name from config. Omit it, or send \"` + core.EmailPrimaryAccountName + `\", for the main account."}`

// pickAccount returns the seam for the named account. "" and "default" mean the
// primary. An unknown name is an error that lists the known names: a silent fall
// back to the primary would read, move or send in a mailbox the caller did not name.
func pickAccount[T any](name string, primary T, others map[string]T) (T, error) {
	return pickAccountWithAliases(name, primary, others, nil)
}

// pickAccountWithAliases resolves name against canonical account names and optional
// lowercased aliases (such as configured email addresses). Unknown names still fail
// closed and list each known account (along with its email alias when known) so the
// model does not retry unconfigured addresses in a loop.
func pickAccountWithAliases[T any](name string, primary T, others map[string]T, aliases map[string]string) (T, error) {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" || trimmed == core.EmailPrimaryAccountName {
		return primary, nil
	}
	if seam, ok := others[trimmed]; ok {
		return seam, nil
	}
	if len(aliases) > 0 {
		if canonical, ok := aliases[strings.ToLower(trimmed)]; ok {
			if canonical == "" || canonical == core.EmailPrimaryAccountName {
				return primary, nil
			}
			if seam, ok := others[canonical]; ok {
				return seam, nil
			}
		}
	}
	var zero T
	knownKeys := append([]string{core.EmailPrimaryAccountName}, slices.Sorted(maps.Keys(others))...)
	known := make([]string, 0, len(knownKeys))
	for _, k := range knownKeys {
		if addr := accountDisplayAlias(k, aliases); addr != "" {
			known = append(known, fmt.Sprintf("%s (%s)", k, addr))
		} else {
			known = append(known, k)
		}
	}
	return zero, fmt.Errorf("unknown mail account %q: known accounts are %s", name, strings.Join(known, ", "))
}

func accountDisplayAlias(canonical string, aliases map[string]string) string {
	if len(aliases) == 0 {
		return ""
	}
	var best string
	for alias, target := range aliases {
		if target != canonical {
			continue
		}
		if strings.Contains(alias, "@") && (best == "" || !strings.Contains(best, "@") || alias < best) {
			best = alias
		} else if best == "" || (!strings.Contains(best, "@") && alias < best) {
			best = alias
		}
	}
	return best
}

// accountLabel names the account in tool errors, so an operator can tell which
// mailbox failed when more than one is configured.
func accountLabel(name string) string {
	if name == "" {
		return core.EmailPrimaryAccountName
	}
	return name
}

const mailRefSchema = mailAccountSchema + `,
			"folder": {"type": "string", "description": "Folder that holds the message (default INBOX)"},
			"uid": {"type": "integer", "description": "Message UID from search_mail"}`

func parseMailArgs(params string, into any) error {
	if strings.TrimSpace(params) == "" {
		return nil
	}
	if err := json.Unmarshal([]byte(params), into); err != nil {
		return fmt.Errorf("invalid arguments: %w", err)
	}
	return nil
}

func (r mailRef) check() error {
	if r.UID <= 0 {
		return fmt.Errorf("uid is required: use the uid that search_mail prints")
	}
	return nil
}

func folderLabel(folder string) string {
	if folder == "" {
		return "INBOX"
	}
	return folder
}

func requireMailbox(m Mailbox) error {
	if m == nil {
		return fmt.Errorf("email mailbox is not configured")
	}
	return nil
}

// SearchMailTool finds messages in one folder. It never marks mail as read.
type SearchMailTool struct {
	Mailbox        Mailbox
	Accounts       map[string]Mailbox // other accounts by name
	AccountAliases map[string]string  // lowercased email/username -> canonical account name
}

func (t *SearchMailTool) Name() string    { return toolNameSearchMail }
func (t *SearchMailTool) Risk() RiskLevel { return RiskCaution }
func (t *SearchMailTool) Description() string {
	return "Search one mail folder (read-only; does not mark mail as read). Returns the newest matches with a uid for read_mail, move_mail and archive_mail."
}

func (t *SearchMailTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(fmt.Sprintf(`{
		"type": "object",
		"properties": {
`+mailAccountSchema+`,
			"folder": {"type": "string", "description": "Folder to search (default INBOX)"},
			"from": {"type": "string", "description": "Text in the From header"},
			"subject": {"type": "string", "description": "Text in the subject"},
			"text": {"type": "string", "description": "Text anywhere in the message"},
			"days": {"type": "integer", "description": "Only messages from the last N days"},
			"unseen_only": {"type": "boolean", "description": "Only unread messages"},
			"limit": {"type": "integer", "description": "Maximum results (default %d, max %d)"}
		}
	}`, mail.DefaultSearchLimit, mail.MaxSearchLimit))
}

func (t *SearchMailTool) Execute(ctx context.Context, params string, _ *Context) (*Result, error) {
	var p struct {
		mailAccount
		Folder     string `json:"folder"`
		From       string `json:"from"`
		Subject    string `json:"subject"`
		Text       string `json:"text"`
		Days       int    `json:"days"`
		UnseenOnly bool   `json:"unseen_only"`
		Limit      int    `json:"limit"`
	}
	if err := parseMailArgs(params, &p); err != nil {
		return nil, err
	}
	mb, err := t.mailbox(p.Account)
	if err != nil {
		return nil, err
	}
	q := mail.SearchQuery{Folder: p.Folder, From: p.From, Subject: p.Subject, Text: p.Text,
		SinceDays: p.Days, UnseenOnly: p.UnseenOnly, Limit: min(p.Limit, mail.MaxSearchLimit)}
	found, err := mb.SearchMail(ctx, q)
	if err != nil {
		return nil, fmt.Errorf("searching mail in account %s: %w", accountLabel(p.Account), err)
	}
	folder := folderLabel(p.Folder)
	if len(found) == 0 {
		return &Result{Output: fmt.Sprintf("No messages in %s match.", folder)}, nil
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "%d message(s) in %s, newest first:\n", len(found), folder)
	for _, m := range found {
		fmt.Fprintf(&sb, "- uid %d | %s | From: %s | Subject: %s\n", m.UID, m.Date, m.From, m.Subject)
	}
	return &Result{Output: sb.String()}, nil
}

// ReadMailTool reads one message by UID. It never marks mail as read.
type ReadMailTool struct {
	Mailbox        Mailbox
	Accounts       map[string]Mailbox // other accounts by name
	AccountAliases map[string]string  // lowercased email/username -> canonical account name
}

func (t *ReadMailTool) Name() string    { return "read_mail" }
func (t *ReadMailTool) Risk() RiskLevel { return RiskCaution }
func (t *ReadMailTool) Description() string {
	return "Read one email by uid from a folder (read-only; does not mark mail as read)."
}

func (t *ReadMailTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{"type": "object", "properties": {` + mailRefSchema + `}, "required": ["uid"]}`)
}

func (t *ReadMailTool) Execute(ctx context.Context, params string, _ *Context) (*Result, error) {
	var ref mailRef
	if err := parseMailArgs(params, &ref); err != nil {
		return nil, err
	}
	if err := ref.check(); err != nil {
		return nil, err
	}
	mb, err := t.mailbox(ref.Account)
	if err != nil {
		return nil, err
	}
	m, err := mb.ReadMail(ctx, ref.Folder, ref.UID)
	if err != nil {
		return nil, fmt.Errorf("reading mail in account %s: %w", accountLabel(ref.Account), err)
	}
	return &Result{Output: fmt.Sprintf("Folder: %s\nUID: %d\nFrom: %s\nDate: %s\nSubject: %s\nMessage-ID: %s\n\n%s\n",
		folderLabel(m.Folder), m.UID, m.From, m.Date, m.Subject, m.MessageID, m.Body)}, nil
}

// MoveMailTool moves one message to another folder.
type MoveMailTool struct {
	Mailbox        Mailbox
	Accounts       map[string]Mailbox // other accounts by name
	AccountAliases map[string]string  // lowercased email/username -> canonical account name
}

func (t *MoveMailTool) Name() string    { return "move_mail" }
func (t *MoveMailTool) Risk() RiskLevel { return RiskDangerous }
func (t *MoveMailTool) Description() string {
	return "Move one email by uid to another folder. Use list_mail_folders for folder names."
}

func (t *MoveMailTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{"type": "object", "properties": {` + mailRefSchema + `,
			"destination": {"type": "string", "description": "Folder to move the message to"}
		}, "required": ["uid", "destination"]}`)
}

func (t *MoveMailTool) Execute(ctx context.Context, params string, _ *Context) (*Result, error) {
	var p struct {
		mailRef
		Destination string `json:"destination"`
	}
	if err := parseMailArgs(params, &p); err != nil {
		return nil, err
	}
	if err := p.check(); err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.Destination) == "" {
		return nil, fmt.Errorf("destination is required: use a name from list_mail_folders")
	}
	mb, err := t.mailbox(p.Account)
	if err != nil {
		return nil, err
	}
	if err := mb.MoveMail(ctx, p.Folder, p.UID, p.Destination); err != nil {
		return nil, fmt.Errorf("moving mail in account %s: %w", accountLabel(p.Account), err)
	}
	return &Result{Output: fmt.Sprintf("Moved uid %d from %s to %s.", p.UID, folderLabel(p.Folder), p.Destination)}, nil
}

// ArchiveMailTool moves one message to the folder the server marks \Archive.
type ArchiveMailTool struct {
	Mailbox        Mailbox
	Accounts       map[string]Mailbox // other accounts by name
	AccountAliases map[string]string  // lowercased email/username -> canonical account name
}

func (t *ArchiveMailTool) Name() string    { return "archive_mail" }
func (t *ArchiveMailTool) Risk() RiskLevel { return RiskDangerous }
func (t *ArchiveMailTool) Description() string {
	return `Archive one email by uid: move it to the folder the server marks \Archive. Fails if no folder has that mark.`
}

func (t *ArchiveMailTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{"type": "object", "properties": {` + mailRefSchema + `}, "required": ["uid"]}`)
}

func (t *ArchiveMailTool) Execute(ctx context.Context, params string, _ *Context) (*Result, error) {
	var ref mailRef
	if err := parseMailArgs(params, &ref); err != nil {
		return nil, err
	}
	if err := ref.check(); err != nil {
		return nil, err
	}
	mb, err := t.mailbox(ref.Account)
	if err != nil {
		return nil, err
	}
	dest, err := mb.ArchiveMail(ctx, ref.Folder, ref.UID)
	if err != nil {
		return nil, fmt.Errorf("archiving mail in account %s: %w", accountLabel(ref.Account), err)
	}
	return &Result{Output: fmt.Sprintf("Archived uid %d from %s to %s.", ref.UID, folderLabel(ref.Folder), dest)}, nil
}

// ListMailFoldersTool lists the mail folders and their special use.
type ListMailFoldersTool struct {
	Mailbox        Mailbox
	Accounts       map[string]Mailbox // other accounts by name
	AccountAliases map[string]string  // lowercased email/username -> canonical account name
}

func (t *ListMailFoldersTool) Name() string { return toolNameListMailFolders }

// ParallelSafe opts this read-only tool in to concurrent execution within one model response.
func (t *ListMailFoldersTool) ParallelSafe() bool { return true }
func (t *ListMailFoldersTool) Risk() RiskLevel    { return RiskCaution }
func (t *ListMailFoldersTool) Description() string {
	return `List the mail folders. A special-use mark such as \Archive or \Sent follows the name.`
}

func (t *ListMailFoldersTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{"type": "object", "properties": {` + mailAccountSchema + `}}`)
}

func (t *ListMailFoldersTool) Execute(ctx context.Context, params string, _ *Context) (*Result, error) {
	var p mailAccount
	if err := parseMailArgs(params, &p); err != nil {
		return nil, err
	}
	mb, err := t.mailbox(p.Account)
	if err != nil {
		return nil, err
	}
	folders, err := mb.ListFolders(ctx)
	if err != nil {
		return nil, fmt.Errorf("listing mail folders in account %s: %w", accountLabel(p.Account), err)
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "%d folder(s):\n", len(folders))
	for _, f := range folders {
		if f.SpecialUse != "" {
			fmt.Fprintf(&sb, "- %s (%s)\n", f.Name, f.SpecialUse)
		} else {
			fmt.Fprintf(&sb, "- %s\n", f.Name)
		}
	}
	return &Result{Output: sb.String()}, nil
}

func (t *SearchMailTool) mailbox(account string) (Mailbox, error) {
	mb, err := pickAccountWithAliases(account, t.Mailbox, t.Accounts, t.AccountAliases)
	if err != nil {
		return nil, err
	}
	return mb, requireMailbox(mb)
}

func (t *ReadMailTool) mailbox(account string) (Mailbox, error) {
	mb, err := pickAccountWithAliases(account, t.Mailbox, t.Accounts, t.AccountAliases)
	if err != nil {
		return nil, err
	}
	return mb, requireMailbox(mb)
}

func (t *MoveMailTool) mailbox(account string) (Mailbox, error) {
	mb, err := pickAccountWithAliases(account, t.Mailbox, t.Accounts, t.AccountAliases)
	if err != nil {
		return nil, err
	}
	return mb, requireMailbox(mb)
}

func (t *ArchiveMailTool) mailbox(account string) (Mailbox, error) {
	mb, err := pickAccountWithAliases(account, t.Mailbox, t.Accounts, t.AccountAliases)
	if err != nil {
		return nil, err
	}
	return mb, requireMailbox(mb)
}

func (t *ListMailFoldersTool) mailbox(account string) (Mailbox, error) {
	mb, err := pickAccountWithAliases(account, t.Mailbox, t.Accounts, t.AccountAliases)
	if err != nil {
		return nil, err
	}
	return mb, requireMailbox(mb)
}
