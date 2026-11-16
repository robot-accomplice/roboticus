package mail

import (
	"context"
	netmail "net/mail"
	"strings"
	"sync"

	"github.com/rs/zerolog/log"
)

// Direction says which way a recorded message went.
type Direction string

const (
	DirectionInbound  Direction = "inbound"
	DirectionOutbound Direction = "outbound"
)

// MaxReferences caps the References header of a reply. The root and the newest
// ids are kept: a client groups a thread by its root and finds a parent by the
// newest ids, so the ids in the middle are the ones it can do without.
const MaxReferences = 20

// MaxMessageIDBytes caps one Message-ID, angle brackets included. RFC 5322 sets
// no smaller limit, but a longer id is not one a real server mints.
const MaxMessageIDBytes = 250

// MessageRecord is one message in the thread model, keyed by its Message-ID
// (KOP-293 gap 4). Correspondent is the normalized address of the other party.
type MessageRecord struct {
	MessageID     string
	ThreadID      string
	Direction     Direction
	Correspondent string
	InReplyTo     string
	References    []string
	Subject       string
}

// ThreadStore keeps the thread model. A reply threads from LatestWith, so the
// store must outlive the process for a reply after a restart to thread. The
// durable store is internal/db.MailMessages; the in-memory store is the default
// for a service with no database.
type ThreadStore interface {
	// RecordMessage keeps the first record for a Message-ID and ignores repeats.
	RecordMessage(ctx context.Context, rec MessageRecord) error
	// LatestWith returns the newest message to or from the correspondent.
	LatestWith(ctx context.Context, correspondent string) (MessageRecord, bool, error)
}

// SetThreadStore wires the thread model. Nil is ignored, so the service always
// has a store to thread from.
func (s *Service) SetThreadStore(store ThreadStore) {
	if store == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.threadStore = store
}

func (s *Service) threads() ThreadStore {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.threadStore
}

type memoryThreadStore struct {
	mu     sync.Mutex
	seen   map[string]bool
	latest map[string]MessageRecord
}

// NewMemoryThreadStore returns a store that lives as long as the process.
func NewMemoryThreadStore() ThreadStore {
	return &memoryThreadStore{seen: map[string]bool{}, latest: map[string]MessageRecord{}}
}

func (m *memoryThreadStore) RecordMessage(_ context.Context, rec MessageRecord) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.seen[rec.MessageID] {
		return nil
	}
	m.seen[rec.MessageID] = true
	m.latest[rec.Correspondent] = rec
	return nil
}

func (m *memoryThreadStore) LatestWith(_ context.Context, correspondent string) (MessageRecord, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	rec, ok := m.latest[correspondent]
	return rec, ok, nil
}

// threadHeaders are the three header fields that place a message in a thread.
type threadHeaders struct {
	MessageID  string
	InReplyTo  string
	References []string
}

// threadHeadersOf reads the thread fields from a header block. The block goes
// through the net/mail reader, because References is often folded over several
// lines and a line-by-line read keeps only the first.
func threadHeadersOf(header string) threadHeaders {
	block := strings.TrimRight(header, "\r\n") + "\r\n\r\n"
	msg, err := netmail.ReadMessage(strings.NewReader(block))
	if err != nil {
		return threadHeaders{}
	}
	return threadHeaders{
		MessageID:  firstMessageID(msg.Header.Get("Message-ID")),
		InReplyTo:  firstMessageID(msg.Header.Get("In-Reply-To")),
		References: messageIDs(msg.Header.Get("References")),
	}
}

// threadID is the root of the chain: the first reference, else the parent,
// else the message itself, which then starts a new thread.
func (h threadHeaders) threadID() string {
	switch {
	case len(h.References) > 0:
		return h.References[0]
	case h.InReplyTo != "":
		return h.InReplyTo
	default:
		return h.MessageID
	}
}

// messageIDs returns each valid <...> token in a header value. Text outside the
// angle brackets (comments, stray words) is not an id and is dropped, and so is
// a token that validMessageID rejects.
func messageIDs(value string) []string {
	var ids []string
	for {
		start := strings.IndexByte(value, '<')
		if start < 0 {
			return ids
		}
		end := strings.IndexByte(value[start:], '>')
		if end < 0 {
			return ids
		}
		if id := value[start : start+end+1]; validMessageID(id) {
			ids = append(ids, id)
		}
		value = value[start+end+1:]
	}
}

// validMessageID accepts "<" id-left "@" id-right ">" made only of printable
// ASCII with no space, at most MaxMessageIDBytes long. The ids come from mail a
// stranger can write and go back out in reply headers, so an id with CR, LF or
// another control byte must never pass: it could add a header to the reply.
func validMessageID(id string) bool {
	if len(id) > MaxMessageIDBytes || !strings.HasPrefix(id, "<") || !strings.HasSuffix(id, ">") {
		return false
	}
	inner := id[1 : len(id)-1]
	left, right, ok := strings.Cut(inner, "@")
	if !ok || left == "" || right == "" || strings.Contains(right, "@") {
		return false
	}
	for i := 0; i < len(inner); i++ {
		if c := inner[i]; c <= ' ' || c > '~' || c == '<' || c == '>' {
			return false
		}
	}
	return true
}

func firstMessageID(value string) string {
	if ids := messageIDs(value); len(ids) > 0 {
		return ids[0]
	}
	return ""
}

// replyThreading returns the In-Reply-To and References for a reply to prev.
// The ids go into the reply headers, so each is checked again here: a stored
// record may predate validMessageID. A parent with a bad id is not threaded.
func replyThreading(prev MessageRecord) (inReplyTo string, references []string) {
	if !validMessageID(prev.MessageID) {
		return "", nil
	}
	var chain []string
	for _, id := range prev.References {
		if validMessageID(id) {
			chain = append(chain, id)
		}
	}
	chain = append(chain, prev.MessageID)
	if len(chain) > MaxReferences {
		chain = append([]string{chain[0]}, chain[len(chain)-(MaxReferences-1):]...)
	}
	return prev.MessageID, chain
}

// referencesField renders the References header. Each id after the first goes
// on its own folded line, so MaxReferences ids of MaxMessageIDBytes each stay
// under the 998-byte line limit of RFC 5322.
func referencesField(refs []string) string {
	return "References: " + strings.Join(refs, "\r\n ") + "\r\n"
}

// recordInbound keeps an accepted inbound message in the thread model and adds
// its Message-ID to the metadata. A message with no Message-ID cannot be
// answered by id, so it is not recorded. A store failure is logged and the
// message is still delivered: a lost thread link costs less than a lost message.
//
// The caller has checked the From header against the allowlist, but that
// header is not authenticated. A sender who spoofs an allowed address can set
// the In-Reply-To and References of the next reply to that address. The reply
// still goes only to the real correspondent, so the effect is a wrong thread,
// not a leak. The same spoofed message already reaches the agent as input;
// inbound sender authentication (DKIM/DMARC) is KOP-324.
func (s *Service) recordInbound(ctx context.Context, from, subject string, h threadHeaders, metadata map[string]any) {
	if h.MessageID == "" {
		log.Debug().Str("from", from).Msg("mail: inbound message has no Message-ID; not recorded for threading")
		return
	}
	metadata["message_id"] = h.MessageID
	rec := MessageRecord{
		MessageID:     h.MessageID,
		ThreadID:      h.threadID(),
		Direction:     DirectionInbound,
		Correspondent: normalizedEmailAddress(from),
		InReplyTo:     h.InReplyTo,
		References:    h.References,
		Subject:       subject,
	}
	if err := s.threads().RecordMessage(ctx, rec); err != nil {
		log.Warn().Err(err).Str("message_id", rec.MessageID).Str("correspondent", rec.Correspondent).
			Msg("mail: failed to record inbound message for threading; delivering it anyway")
	}
}

// outboundRecord places a new message in the thread of the latest message with
// its recipient. A lookup failure is logged and the message starts a new
// thread: an unthreaded reply costs less than an unsent one.
func (s *Service) outboundRecord(ctx context.Context, messageID, to, subject string) MessageRecord {
	rec := MessageRecord{
		MessageID:     messageID,
		ThreadID:      messageID,
		Direction:     DirectionOutbound,
		Correspondent: normalizedEmailAddress(to),
		Subject:       subject,
	}
	prev, ok, err := s.threads().LatestWith(ctx, rec.Correspondent)
	if err != nil {
		log.Warn().Err(err).Str("correspondent", rec.Correspondent).
			Msg("mail: thread lookup failed; sending the message as a new thread")
		return rec
	}
	if !ok {
		return rec
	}
	rec.InReplyTo, rec.References = replyThreading(prev)
	if prev.ThreadID != "" {
		rec.ThreadID = prev.ThreadID
	}
	return rec
}

// recordOutbound keeps a message the server accepted. It runs only after the
// accept, so a message that never left cannot become the parent of the next.
func (s *Service) recordOutbound(ctx context.Context, rec MessageRecord) {
	if err := s.threads().RecordMessage(ctx, rec); err != nil {
		log.Warn().Err(err).Str("message_id", rec.MessageID).Str("correspondent", rec.Correspondent).
			Msg("mail: failed to record sent message; the next reply will not thread from it")
	}
}
