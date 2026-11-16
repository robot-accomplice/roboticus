package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"kopos/internal/mail"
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
	Folder string `json:"folder"`
	UID    int    `json:"uid"`
}

const mailRefSchema = `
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
type SearchMailTool struct{ Mailbox Mailbox }

func (t *SearchMailTool) Name() string    { return "search_mail" }
func (t *SearchMailTool) Risk() RiskLevel { return RiskCaution }
func (t *SearchMailTool) Description() string {
	return "Search one mail folder (read-only; does not mark mail as read). Returns the newest matches with a uid for read_mail, move_mail and archive_mail."
}

func (t *SearchMailTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(fmt.Sprintf(`{
		"type": "object",
		"properties": {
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
	if err := requireMailbox(t.Mailbox); err != nil {
		return nil, err
	}
	var p struct {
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
	q := mail.SearchQuery{Folder: p.Folder, From: p.From, Subject: p.Subject, Text: p.Text,
		SinceDays: p.Days, UnseenOnly: p.UnseenOnly, Limit: min(p.Limit, mail.MaxSearchLimit)}
	found, err := t.Mailbox.SearchMail(ctx, q)
	if err != nil {
		return nil, fmt.Errorf("searching mail: %w", err)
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
type ReadMailTool struct{ Mailbox Mailbox }

func (t *ReadMailTool) Name() string    { return "read_mail" }
func (t *ReadMailTool) Risk() RiskLevel { return RiskCaution }
func (t *ReadMailTool) Description() string {
	return "Read one email by uid from a folder (read-only; does not mark mail as read)."
}

func (t *ReadMailTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{"type": "object", "properties": {` + mailRefSchema + `}, "required": ["uid"]}`)
}

func (t *ReadMailTool) Execute(ctx context.Context, params string, _ *Context) (*Result, error) {
	if err := requireMailbox(t.Mailbox); err != nil {
		return nil, err
	}
	var ref mailRef
	if err := parseMailArgs(params, &ref); err != nil {
		return nil, err
	}
	if err := ref.check(); err != nil {
		return nil, err
	}
	m, err := t.Mailbox.ReadMail(ctx, ref.Folder, ref.UID)
	if err != nil {
		return nil, fmt.Errorf("reading mail: %w", err)
	}
	return &Result{Output: fmt.Sprintf("Folder: %s\nUID: %d\nFrom: %s\nDate: %s\nSubject: %s\nMessage-ID: %s\n\n%s\n",
		folderLabel(m.Folder), m.UID, m.From, m.Date, m.Subject, m.MessageID, m.Body)}, nil
}

// MoveMailTool moves one message to another folder.
type MoveMailTool struct{ Mailbox Mailbox }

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
	if err := requireMailbox(t.Mailbox); err != nil {
		return nil, err
	}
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
	if err := t.Mailbox.MoveMail(ctx, p.Folder, p.UID, p.Destination); err != nil {
		return nil, fmt.Errorf("moving mail: %w", err)
	}
	return &Result{Output: fmt.Sprintf("Moved uid %d from %s to %s.", p.UID, folderLabel(p.Folder), p.Destination)}, nil
}

// ArchiveMailTool moves one message to the folder the server marks \Archive.
type ArchiveMailTool struct{ Mailbox Mailbox }

func (t *ArchiveMailTool) Name() string    { return "archive_mail" }
func (t *ArchiveMailTool) Risk() RiskLevel { return RiskDangerous }
func (t *ArchiveMailTool) Description() string {
	return `Archive one email by uid: move it to the folder the server marks \Archive. Fails if no folder has that mark.`
}

func (t *ArchiveMailTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{"type": "object", "properties": {` + mailRefSchema + `}, "required": ["uid"]}`)
}

func (t *ArchiveMailTool) Execute(ctx context.Context, params string, _ *Context) (*Result, error) {
	if err := requireMailbox(t.Mailbox); err != nil {
		return nil, err
	}
	var ref mailRef
	if err := parseMailArgs(params, &ref); err != nil {
		return nil, err
	}
	if err := ref.check(); err != nil {
		return nil, err
	}
	dest, err := t.Mailbox.ArchiveMail(ctx, ref.Folder, ref.UID)
	if err != nil {
		return nil, fmt.Errorf("archiving mail: %w", err)
	}
	return &Result{Output: fmt.Sprintf("Archived uid %d from %s to %s.", ref.UID, folderLabel(ref.Folder), dest)}, nil
}

// ListMailFoldersTool lists the mail folders and their special use.
type ListMailFoldersTool struct{ Mailbox Mailbox }

func (t *ListMailFoldersTool) Name() string    { return "list_mail_folders" }
func (t *ListMailFoldersTool) Risk() RiskLevel { return RiskCaution }
func (t *ListMailFoldersTool) Description() string {
	return `List the mail folders. A special-use mark such as \Archive or \Sent follows the name.`
}

func (t *ListMailFoldersTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{"type": "object", "properties": {}}`)
}

func (t *ListMailFoldersTool) Execute(ctx context.Context, _ string, _ *Context) (*Result, error) {
	if err := requireMailbox(t.Mailbox); err != nil {
		return nil, err
	}
	folders, err := t.Mailbox.ListFolders(ctx)
	if err != nil {
		return nil, fmt.Errorf("listing mail folders: %w", err)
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
