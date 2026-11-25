// Package mailsim is a mail service simulator for local testing.
//
// It exists so the Executive Assistant and Project Manager mail flows can be
// exercised end to end with no external mail account and no real credentials.
// The fake servers in this package answer only the protocol subset that
// internal/mail actually issues. They are not general purpose mail servers.
package mailsim

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/pelletier/go-toml/v2"
)

// Failure step names. A scripted failure is returned at one SMTP step.
const (
	StepRcpt = "rcpt"
	StepData = "data"
)

// Message is one mail item held in memory.
//
// The same type serves both directions. An inbound message is what the IMAP
// server offers to the engine. An outbound message is what the SMTP server
// accepted from the engine.
type Message struct {
	// ID is the IMAP UID within the folder that holds the message. A UID is
	// never reused in a folder, so it stays stable when other messages leave.
	// The sequence number is the position in the folder and can shift.
	ID int
	// MessageID is the Message-ID header the IMAP server sends. Inject sets it,
	// so the engine's thread model has an id to reply to.
	MessageID string
	From      string
	To        string
	Subject   string
	Body      string
	// ContentType is the Content-Type header the IMAP server sends. It is empty for a plain text
	// message, which then has no Content-Type header.
	ContentType string
	// Raw is the complete payload the SMTP client wrote, headers included. It
	// is empty for an injected inbound message.
	Raw  string
	Seen bool
	// Draft is the IMAP \Draft flag. APPEND sets it for a saved draft.
	Draft bool
}

// Failure makes one recipient fail. The SMTP server returns Code at Step.
type Failure struct {
	Recipient string `toml:"recipient"`
	Code      int    `toml:"code"`
	Step      string `toml:"step"`
}

// Fixture is the on-disk seed for a simulator run.
type Fixture struct {
	Inbox    []FixtureMessage `toml:"inbox"`
	Failures []Failure        `toml:"failure"`
}

// FixtureMessage seeds one inbound message.
type FixtureMessage struct {
	From    string `toml:"from"`
	Subject string `toml:"subject"`
	Body    string `toml:"body"`
}

// InboxName is the folder that receives injected mail.
const InboxName = "INBOX"

// Mailbox is the shared state of a simulator run. Both servers read and write
// it, so it owns the folders, the UIDs and the seen flags. It is safe for
// concurrent use.
type Mailbox struct {
	mu       sync.Mutex
	folders  []*folder // INBOX is always folders[0]
	sent     []Message
	failures map[string]Failure
	bearer   string // the only XOAUTH2 initial response accepted; "" accepts any credential
}

// folder is one IMAP mailbox. Messages are held in sequence order.
type folder struct {
	name       string
	specialUse string // an RFC 6154 attribute such as \Archive, or ""
	msgs       []*Message
	uidNext    int
}

// FolderInfo is one folder as LIST reports it.
type FolderInfo struct {
	Name       string
	SpecialUse string
}

// NewMailbox returns a mailbox with an empty INBOX and no scripted failures.
func NewMailbox() *Mailbox {
	return &Mailbox{
		folders:  []*folder{{name: InboxName, uidNext: 1}},
		failures: map[string]Failure{},
	}
}

func (mb *Mailbox) inbox() *folder { return mb.folders[0] }

// lookup finds a folder. INBOX matches in any case, as RFC 3501 requires;
// other names match exactly. The caller holds mu.
func (mb *Mailbox) lookup(name string) *folder {
	if strings.EqualFold(name, InboxName) {
		return mb.inbox()
	}
	for _, f := range mb.folders[1:] {
		if f.name == name {
			return f
		}
	}
	return nil
}

// AddFolder creates an empty folder. specialUse is an RFC 6154 attribute such
// as \Archive, or "" for a plain folder.
func (mb *Mailbox) AddFolder(name, specialUse string) error {
	if strings.TrimSpace(name) == "" {
		return fmt.Errorf("folder name is required")
	}
	mb.mu.Lock()
	defer mb.mu.Unlock()
	if mb.lookup(name) != nil {
		return fmt.Errorf("folder %q exists", name)
	}
	mb.folders = append(mb.folders, &folder{name: name, specialUse: specialUse, uidNext: 1})
	return nil
}

// Append stores a message in a folder, as IMAP APPEND does, and returns its
// new UID. An unknown folder is an error: IMAP does not create it on APPEND.
func (mb *Mailbox) Append(name string, m Message) (int, error) {
	mb.mu.Lock()
	defer mb.mu.Unlock()
	f := mb.lookup(name)
	if f == nil {
		return 0, fmt.Errorf("no folder %q", name)
	}
	m.ID = f.uidNext
	f.uidNext++
	f.msgs = append(f.msgs, &m)
	return m.ID, nil
}

// Folders returns every folder, INBOX first.
func (mb *Mailbox) Folders() []FolderInfo {
	mb.mu.Lock()
	defer mb.mu.Unlock()
	out := make([]FolderInfo, 0, len(mb.folders))
	for _, f := range mb.folders {
		out = append(out, FolderInfo{Name: f.name, SpecialUse: f.specialUse})
	}
	return out
}

// FolderMessages returns copies of the messages in a folder, in sequence
// order. An unknown folder returns nil.
func (mb *Mailbox) FolderMessages(name string) []Message {
	_, msgs, _ := mb.folderState(name)
	return msgs
}

// folderState returns the stored name of a folder and copies of its messages
// in sequence order. ok is false when the folder does not exist.
func (mb *Mailbox) folderState(name string) (canonical string, msgs []Message, ok bool) {
	mb.mu.Lock()
	defer mb.mu.Unlock()
	f := mb.lookup(name)
	if f == nil {
		return "", nil, false
	}
	msgs = make([]Message, len(f.msgs))
	for i, m := range f.msgs {
		msgs[i] = *m
	}
	return f.name, msgs, true
}

// MarkSeenIn sets the Seen flag on the message with this UID in a folder.
func (mb *Mailbox) MarkSeenIn(name string, uid int) {
	mb.mu.Lock()
	defer mb.mu.Unlock()
	if f := mb.lookup(name); f != nil {
		for _, m := range f.msgs {
			if m.ID == uid {
				m.Seen = true
			}
		}
	}
}

// Move moves the message with this UID from src to dest. The message gets the
// next UID of dest. It returns the sequence number the message had in src,
// which the IMAP server reports as EXPUNGE. found is false when src holds no
// such UID; err is set when a folder does not exist.
func (mb *Mailbox) Move(src string, uid int, dest string) (seq int, found bool, err error) {
	mb.mu.Lock()
	defer mb.mu.Unlock()
	from, to := mb.lookup(src), mb.lookup(dest)
	if from == nil {
		return 0, false, fmt.Errorf("no folder %q", src)
	}
	if to == nil {
		return 0, false, fmt.Errorf("no folder %q", dest)
	}
	for i, m := range from.msgs {
		if m.ID != uid {
			continue
		}
		from.msgs = append(from.msgs[:i], from.msgs[i+1:]...)
		m.ID = to.uidNext
		to.uidNext++
		to.msgs = append(to.msgs, m)
		return i + 1, true, nil
	}
	return 0, false, nil
}

// LoadFixture reads a TOML fixture and returns a mailbox seeded from it.
func LoadFixture(path string) (*Mailbox, error) {
	raw, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		return nil, fmt.Errorf("read fixture: %w", err)
	}
	var fx Fixture
	if err := toml.Unmarshal(raw, &fx); err != nil {
		return nil, fmt.Errorf("parse fixture %s: %w", path, err)
	}
	mb := NewMailbox()
	for i, m := range fx.Inbox {
		if strings.TrimSpace(m.From) == "" {
			return nil, fmt.Errorf("fixture %s: inbox entry %d has no from address", path, i+1)
		}
		mb.Inject(m.From, m.Subject, m.Body)
	}
	for i, f := range fx.Failures {
		if err := mb.AddFailure(f); err != nil {
			return nil, fmt.Errorf("fixture %s: failure entry %d: %w", path, i+1, err)
		}
	}
	return mb, nil
}

// AddFailure scripts a per-recipient SMTP failure. The recipient match is
// case-insensitive, because mail addresses are compared that way everywhere
// else in the engine.
func (mb *Mailbox) AddFailure(f Failure) error {
	addr := strings.ToLower(strings.TrimSpace(f.Recipient))
	if addr == "" {
		return fmt.Errorf("recipient is required")
	}
	if f.Code < 400 || f.Code > 599 {
		return fmt.Errorf("code %d is not an SMTP failure code (400 to 599)", f.Code)
	}
	if f.Step != StepRcpt && f.Step != StepData {
		return fmt.Errorf("step %q must be %q or %q", f.Step, StepRcpt, StepData)
	}
	f.Recipient = addr
	mb.mu.Lock()
	defer mb.mu.Unlock()
	mb.failures[addr] = f
	return nil
}

// FailureFor reports the scripted failure for a recipient, if there is one.
func (mb *Mailbox) FailureFor(recipient string) (Failure, bool) {
	mb.mu.Lock()
	defer mb.mu.Unlock()
	f, ok := mb.failures[strings.ToLower(strings.TrimSpace(recipient))]
	return f, ok
}

// Inject adds an unseen message to INBOX and returns its UID.
func (mb *Mailbox) Inject(from, subject, body string) int {
	return mb.InjectMIME(from, subject, "", body)
}

// InjectMIME is Inject for a message with a Content-Type, such as a multipart message. body is
// the MIME body that follows the headers.
func (mb *Mailbox) InjectMIME(from, subject, contentType, body string) int {
	mb.mu.Lock()
	defer mb.mu.Unlock()
	in := mb.inbox()
	id := in.uidNext
	in.uidNext++
	msg := &Message{ID: id, MessageID: fmt.Sprintf("<sim-%d@mailsim.local>", id), From: from, Subject: subject, Body: body, ContentType: contentType}
	in.msgs = append(in.msgs, msg)
	return msg.ID
}

// Search returns the UIDs of the INBOX messages, unseen ones only if asked.
func (mb *Mailbox) Search(unseenOnly bool) []int {
	mb.mu.Lock()
	defer mb.mu.Unlock()
	ids := make([]int, 0, len(mb.inbox().msgs))
	for _, m := range mb.inbox().msgs {
		if unseenOnly && m.Seen {
			continue
		}
		ids = append(ids, m.ID)
	}
	return ids
}

// Fetch returns a copy of the INBOX message with this UID.
func (mb *Mailbox) Fetch(uid int) (Message, bool) {
	mb.mu.Lock()
	defer mb.mu.Unlock()
	for _, m := range mb.inbox().msgs {
		if m.ID == uid {
			return *m, true
		}
	}
	return Message{}, false
}

// MarkSeen sets the Seen flag on an INBOX message, so a later SEARCH UNSEEN
// skips it.
func (mb *Mailbox) MarkSeen(uid int) { mb.MarkSeenIn(InboxName, uid) }

// Record stores a message the SMTP server accepted.
func (mb *Mailbox) Record(msg Message) {
	mb.mu.Lock()
	defer mb.mu.Unlock()
	msg.ID = len(mb.sent) + 1
	mb.sent = append(mb.sent, msg)
}

// Sent returns a copy of everything the SMTP server accepted, oldest first.
func (mb *Mailbox) Sent() []Message {
	mb.mu.Lock()
	defer mb.mu.Unlock()
	out := make([]Message, len(mb.sent))
	copy(out, mb.sent)
	return out
}

// Senders returns the distinct inbound sender addresses, in fixture order.
// The CLI prints these into allowed_senders, because mailruntime.ConfigFromCore
// sets DenyOnEmpty and an empty allowlist admits nobody.
func (mb *Mailbox) Senders() []string {
	mb.mu.Lock()
	defer mb.mu.Unlock()
	seen := map[string]bool{}
	out := []string{}
	for _, m := range mb.inbox().msgs {
		key := strings.ToLower(m.From)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, m.From)
	}
	return out
}

// Reset clears both directions and the seen flags. The folders and the
// scripted failures stay, because they describe the run and not its state.
func (mb *Mailbox) Reset() {
	mb.mu.Lock()
	defer mb.mu.Unlock()
	for _, f := range mb.folders {
		f.msgs = nil
		f.uidNext = 1
	}
	mb.sent = nil
}
