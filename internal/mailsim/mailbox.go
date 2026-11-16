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
	// ID is the IMAP sequence number. The mailbox never removes a message, so
	// the number stays stable for the life of the simulator.
	ID int
	// MessageID is the Message-ID header the IMAP server sends. Inject sets it,
	// so the engine's thread model has an id to reply to.
	MessageID string
	From      string
	To        string
	Subject   string
	Body      string
	// Raw is the complete payload the SMTP client wrote, headers included. It
	// is empty for an injected inbound message.
	Raw  string
	Seen bool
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

// Mailbox is the shared state of a simulator run. Both servers read and write
// it, so it owns the sequence numbers and the seen flags. It is safe for
// concurrent use.
type Mailbox struct {
	mu       sync.Mutex
	inbox    []*Message
	sent     []Message
	failures map[string]Failure
}

// NewMailbox returns an empty mailbox with no scripted failures.
func NewMailbox() *Mailbox {
	return &Mailbox{failures: map[string]Failure{}}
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

// Inject adds an unseen inbound message and returns its sequence number.
func (mb *Mailbox) Inject(from, subject, body string) int {
	mb.mu.Lock()
	defer mb.mu.Unlock()
	id := len(mb.inbox) + 1
	msg := &Message{ID: id, MessageID: fmt.Sprintf("<sim-%d@mailsim.local>", id), From: from, Subject: subject, Body: body}
	mb.inbox = append(mb.inbox, msg)
	return msg.ID
}

// Search returns the sequence numbers the IMAP SEARCH command must report.
func (mb *Mailbox) Search(unseenOnly bool) []int {
	mb.mu.Lock()
	defer mb.mu.Unlock()
	ids := make([]int, 0, len(mb.inbox))
	for _, m := range mb.inbox {
		if unseenOnly && m.Seen {
			continue
		}
		ids = append(ids, m.ID)
	}
	return ids
}

// Fetch returns a copy of one inbound message.
func (mb *Mailbox) Fetch(id int) (Message, bool) {
	mb.mu.Lock()
	defer mb.mu.Unlock()
	if id < 1 || id > len(mb.inbox) {
		return Message{}, false
	}
	return *mb.inbox[id-1], true
}

// MarkSeen sets the Seen flag, so a later SEARCH UNSEEN skips the message.
func (mb *Mailbox) MarkSeen(id int) {
	mb.mu.Lock()
	defer mb.mu.Unlock()
	if id >= 1 && id <= len(mb.inbox) {
		mb.inbox[id-1].Seen = true
	}
}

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
	for _, m := range mb.inbox {
		key := strings.ToLower(m.From)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, m.From)
	}
	return out
}

// Reset clears both directions and the seen flags. The scripted failures stay,
// because they describe the run and not its state.
func (mb *Mailbox) Reset() {
	mb.mu.Lock()
	defer mb.mu.Unlock()
	mb.inbox = nil
	mb.sent = nil
}
