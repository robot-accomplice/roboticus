package mail

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/rs/zerolog/log"
)

// Search result limits. A search returns the newest matches first.
const (
	DefaultSearchLimit = 20
	MaxSearchLimit     = 50
)

// inboxFolder is the folder an empty folder name means.
const inboxFolder = "INBOX"

// MailSummary is one search result. UID names the message in its folder for
// read_mail, move_mail and archive_mail.
type MailSummary struct {
	UID     int
	From    string
	Subject string
	Date    string
}

// MailItem is one message read by UID.
type MailItem struct {
	UID       int
	Folder    string
	From      string
	Subject   string
	Date      string
	MessageID string
	Body      string
}

// MailFolder is one mailbox from LIST. SpecialUse is the RFC 6154 attribute,
// such as \Archive or \Sent, or "" for an ordinary folder.
type MailFolder struct {
	Name       string
	SpecialUse string
}

// SearchQuery selects messages in one folder. Every set field must match.
type SearchQuery struct {
	Folder     string
	From       string
	Subject    string
	Text       string
	SinceDays  int
	UnseenOnly bool
	Limit      int
}

// specialUseAttrs are the RFC 6154 attributes MailFolder reports.
var specialUseAttrs = []string{`\All`, `\Archive`, `\Drafts`, `\Flagged`, `\Junk`, `\Sent`, `\Trash`}

// SearchMail finds messages in a folder. It opens the folder with EXAMINE and
// fetches with BODY.PEEK, so a search never sets \Seen.
func (s *Service) SearchMail(ctx context.Context, q SearchQuery) ([]MailSummary, error) {
	criteria, err := searchCriteria(q, time.Now())
	if err != nil {
		return nil, err
	}
	limit := q.Limit
	if limit <= 0 {
		limit = DefaultSearchLimit
	}
	limit = min(limit, MaxSearchLimit)

	conn, folder, err := s.openFolder(ctx, q.Folder, true)
	if err != nil {
		return nil, err
	}
	defer func() { _ = conn.Close() }()

	uids, err := imapSearch(conn, "UID SEARCH "+criteria)
	if err != nil {
		return nil, err
	}
	// UIDs rise with arrival, so the newest are the tail.
	if len(uids) > limit {
		uids = uids[len(uids)-limit:]
	}
	slices.Reverse(uids)

	out := make([]MailSummary, 0, len(uids))
	for _, uid := range uids {
		if err := ctx.Err(); err != nil {
			return out, err
		}
		header, _, err := imapPeek(conn, uid, "FROM SUBJECT DATE")
		if err != nil {
			return out, fmt.Errorf("imap fetch uid %d in %s: %w", uid, folder, err)
		}
		if header == "" {
			continue // the message left the folder after the search
		}
		from, subject := parseHeaderFields(header)
		out = append(out, MailSummary{UID: uid, From: from, Subject: subject, Date: parseHeaderDate(header)})
	}
	_ = imapCommand(conn, "LOGOUT")
	return out, nil
}

// ReadMail reads one message by UID. Like SearchMail, it never sets \Seen.
func (s *Service) ReadMail(ctx context.Context, folder string, uid int) (MailItem, error) {
	conn, folder, err := s.openFolder(ctx, folder, true)
	if err != nil {
		return MailItem{}, err
	}
	defer func() { _ = conn.Close() }()

	header, rawBody, err := imapPeek(conn, uid, "FROM SUBJECT DATE MESSAGE-ID "+imapMIMEHeaderFields)
	if err != nil {
		return MailItem{}, fmt.Errorf("imap fetch uid %d in %s: %w", uid, folder, err)
	}
	if header == "" {
		return MailItem{}, fmt.Errorf("uid %d not found in %s", uid, folder)
	}
	item := MailItem{UID: uid, Folder: folder, Date: parseHeaderDate(header)}
	item.From, item.Subject = parseHeaderFields(header)
	item.MessageID = threadHeadersOf(header).MessageID
	item.Body, _, _ = readableFetchBody(header, rawBody)
	_ = imapCommand(conn, "LOGOUT")
	return item, nil
}

// MoveMail moves one message by UID with UID MOVE (RFC 6851). A server that
// reports no EXPUNGE did not move the message, which is an error.
func (s *Service) MoveMail(ctx context.Context, folder string, uid int, dest string) error {
	dest = FolderName(dest)
	quotedDest, err := imapQuote(dest)
	if err != nil {
		return fmt.Errorf("destination folder: %w", err)
	}
	conn, folder, err := s.openFolder(ctx, folder, false)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()

	lines, err := imapCommandUntagged(conn, fmt.Sprintf("UID MOVE %d %s", uid, quotedDest))
	if err != nil {
		return fmt.Errorf("imap move uid %d from %s to %s (the server must support MOVE, RFC 6851): %w", uid, folder, dest, err)
	}
	if !slices.ContainsFunc(lines, isExpunge) {
		return fmt.Errorf("uid %d not found in %s: the server moved nothing", uid, folder)
	}
	log.Info().Str("folder", folder).Int("uid", uid).Str("dest", dest).Msg("mail: moved message")
	_ = imapCommand(conn, "LOGOUT")
	return nil
}

// ArchiveMail moves one message to the folder LIST marks \Archive and returns
// that folder. With no such folder it fails: a guessed name could fill a
// folder the operator does not watch.
func (s *Service) ArchiveMail(ctx context.Context, folder string, uid int) (string, error) {
	folders, err := s.ListFolders(ctx)
	if err != nil {
		return "", err
	}
	i := slices.IndexFunc(folders, func(f MailFolder) bool { return f.SpecialUse == `\Archive` })
	if i < 0 {
		return "", fmt.Errorf(`no folder is marked \Archive (RFC 6154); use move_mail with a folder name`)
	}
	dest := folders[i].Name
	if err := s.MoveMail(ctx, folder, uid, dest); err != nil {
		return "", err
	}
	return dest, nil
}

// DraftResult says where SaveDraft put a draft. UID is 0 when the server does
// not report APPENDUID (RFC 4315).
type DraftResult struct {
	Folder string
	UID    int
}

// SaveDraft stores a new message, flagged \Draft, in the folder LIST marks
// \Drafts. Nothing is sent: the operator reviews and sends it from the mail
// client. The draft threads like a sent reply would, but it is not recorded in
// the thread store or claimed in the outbox, because nothing went out. With no
// \Drafts folder it fails, as ArchiveMail does: a guessed name could hide the
// draft from the operator.
func (s *Service) SaveDraft(ctx context.Context, to, subject, body string) (DraftResult, error) {
	if err := checkHeaderValues(to, nil, subject); err != nil {
		return DraftResult{}, err
	}
	folders, err := s.ListFolders(ctx)
	if err != nil {
		return DraftResult{}, err
	}
	i := slices.IndexFunc(folders, func(f MailFolder) bool { return f.SpecialUse == `\Drafts` })
	if i < 0 {
		return DraftResult{}, fmt.Errorf(`no folder is marked \Drafts (RFC 6154); the draft was not saved`)
	}
	folder := folders[i].Name
	quoted, err := imapQuote(folder)
	if err != nil {
		return DraftResult{}, fmt.Errorf("drafts folder: %w", err)
	}

	headers, _ := s.composeHeaders(ctx, to, nil, subject)
	// IMAP stores the message as given, and RFC 5322 lines end in CRLF.
	crlfBody := strings.ReplaceAll(strings.ReplaceAll(body, "\r\n", "\n"), "\n", "\r\n")

	conn, err := s.imapOpen(ctx)
	if err != nil {
		return DraftResult{}, err
	}
	defer func() { _ = conn.Close() }()
	uid, err := imapAppend(conn, quoted, `(\Draft \Seen)`, headers+crlfBody)
	if err != nil {
		return DraftResult{}, fmt.Errorf("imap append draft to %s: %w", folder, err)
	}
	log.Info().Str("folder", folder).Int("uid", uid).Str("to", to).Msg("mail: saved draft")
	_ = imapCommand(conn, "LOGOUT")
	return DraftResult{Folder: folder, UID: uid}, nil
}

// imapAppend sends APPEND with a synchronizing literal (RFC 3501 6.3.11): the
// command line ends in {n}, the server answers "+", then the client writes the
// n bytes and CRLF. It returns the UID from APPENDUID, or 0 without it.
func imapAppend(c *imapConn, quotedFolder, flags, message string) (int, error) {
	c.tag++
	tag := fmt.Sprintf("A%03d", c.tag)
	if err := imapWrite(c, fmt.Sprintf("%s APPEND %s %s {%d}\r\n", tag, quotedFolder, flags, len(message))); err != nil {
		return 0, err
	}
	for {
		text, err := c.readLine()
		if err != nil {
			return 0, fmt.Errorf("imap: connection closed before the literal was accepted")
		}
		if strings.HasPrefix(text, "+") {
			break
		}
		if strings.HasPrefix(text, tag+" ") {
			return 0, fmt.Errorf("imap: %s", text)
		}
	}
	if err := imapWrite(c, message+"\r\n"); err != nil {
		return 0, err
	}
	for {
		text, err := c.readLine()
		if err != nil {
			break
		}
		if strings.HasPrefix(text, tag+" OK") {
			return appendUID(text), nil
		}
		if strings.HasPrefix(text, tag+" NO") || strings.HasPrefix(text, tag+" BAD") {
			return 0, fmt.Errorf("imap: %s", text)
		}
	}
	return 0, fmt.Errorf("imap: connection closed")
}

// appendUID reads the UID from `[APPENDUID uidvalidity uid]`, or 0.
func appendUID(line string) int {
	_, after, ok := strings.Cut(line, "[APPENDUID ")
	if !ok {
		return 0
	}
	f := strings.Fields(strings.TrimSuffix(strings.SplitN(after, "]", 2)[0], "]"))
	if len(f) != 2 {
		return 0
	}
	uid, err := strconv.Atoi(f[1])
	if err != nil {
		return 0
	}
	return uid
}

// imapWrite writes and flushes raw protocol bytes.
func imapWrite(c *imapConn, s string) error {
	if _, err := c.writer.WriteString(s); err != nil {
		return fmt.Errorf("imap: write failed: %w", err)
	}
	if err := c.writer.Flush(); err != nil {
		return fmt.Errorf("imap: flush failed: %w", err)
	}
	return nil
}

// ListFolders returns every folder the server lists.
func (s *Service) ListFolders(ctx context.Context) ([]MailFolder, error) {
	conn, err := s.imapOpen(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = conn.Close() }()

	lines, err := imapCommandUntagged(conn, `LIST "" "*"`)
	if err != nil {
		return nil, fmt.Errorf("imap list: %w", err)
	}
	var out []MailFolder
	for _, line := range lines {
		if f, ok := parseListLine(line); ok {
			out = append(out, f)
		}
	}
	_ = imapCommand(conn, "LOGOUT")
	return out, nil
}

// FolderName turns a folder as list_mail_folders prints it, `Name (\Mark)`, back into the name the
// server knows. The agent copies the printed line, so every form the listing prints must open
// (turn 6058e2da: `imap open folder Drafts (\Drafts): NO no such mailbox`). Only an RFC 6154 mark
// is stripped; any other parenthesized text may be part of a real folder name.
func FolderName(arg string) string {
	for _, mark := range specialUseAttrs {
		if name, ok := strings.CutSuffix(arg, " ("+mark+")"); ok && name != "" {
			return name
		}
	}
	return arg
}

// openFolder connects and opens a folder: EXAMINE when readOnly, else SELECT.
// It returns the folder name it opened.
func (s *Service) openFolder(ctx context.Context, folder string, readOnly bool) (*imapConn, string, error) {
	folder = FolderName(folder)
	if folder == "" {
		folder = inboxFolder
	}
	quoted, err := imapQuote(folder)
	if err != nil {
		return nil, "", fmt.Errorf("folder: %w", err)
	}
	conn, err := s.imapOpen(ctx)
	if err != nil {
		return nil, "", err
	}
	verb := "SELECT"
	if readOnly {
		verb = "EXAMINE"
	}
	if err := imapCommand(conn, verb+" "+quoted); err != nil {
		_ = conn.Close()
		return nil, "", fmt.Errorf("imap open folder %s: %w", folder, err)
	}
	return conn, folder, nil
}

// imapPeek fetches the named header fields and the text of one message by UID
// with BODY.PEEK. An empty header means the folder holds no such UID.
func imapPeek(c *imapConn, uid int, fields string) (header, body string, err error) {
	c.tag++
	tag := fmt.Sprintf("A%03d", c.tag)
	cmd := fmt.Sprintf("%s UID FETCH %d (BODY.PEEK[HEADER.FIELDS (%s)] BODY.PEEK[TEXT])\r\n", tag, uid, fields)
	if _, err := c.writer.WriteString(cmd); err != nil {
		return "", "", fmt.Errorf("imap: write failed: %w", err)
	}
	if err := c.writer.Flush(); err != nil {
		return "", "", fmt.Errorf("imap: flush failed: %w", err)
	}
	return readFetchResponse(c, tag)
}

// searchCriteria builds UID SEARCH keys. With no field set it is ALL.
func searchCriteria(q SearchQuery, now time.Time) (string, error) {
	var keys []string
	for _, kv := range []struct{ key, value string }{{"FROM", q.From}, {"SUBJECT", q.Subject}, {"TEXT", q.Text}} {
		if kv.value == "" {
			continue
		}
		quoted, err := imapQuote(kv.value)
		if err != nil {
			return "", fmt.Errorf("search %s: %w", strings.ToLower(kv.key), err)
		}
		keys = append(keys, kv.key+" "+quoted)
	}
	if since := imapDateSince(now, q.SinceDays); since != "" {
		keys = append(keys, "SINCE "+since)
	}
	if q.UnseenOnly {
		keys = append(keys, "UNSEEN")
	}
	if len(keys) == 0 {
		return "ALL", nil
	}
	return strings.Join(keys, " "), nil
}

// imapQuote writes s as an IMAP quoted string (RFC 3501 4.3). A quoted string
// cannot hold CR, LF or other control bytes, and a value from the agent must
// never end the command line early, so those are refused. Non-ASCII needs a
// literal and a CHARSET, which this client does not send, so it is refused
// too. Folder names from LIST are modified UTF-7, which is ASCII.
func imapQuote(s string) (string, error) {
	if s == "" {
		return "", fmt.Errorf("empty value")
	}
	var b strings.Builder
	b.WriteByte('"')
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c < ' ' || c > '~' {
			return "", fmt.Errorf("value %q holds a control or non-ASCII byte", s)
		}
		if c == '"' || c == '\\' {
			b.WriteByte('\\')
		}
		b.WriteByte(c)
	}
	b.WriteByte('"')
	return b.String(), nil
}

// parseListLine reads `* LIST (attrs) delim name`. A name sent as a literal
// ({n}) is skipped with a warning: the line reader cannot follow it.
func parseListLine(line string) (MailFolder, bool) {
	rest, ok := strings.CutPrefix(line, "* LIST ")
	if !ok || !strings.HasPrefix(rest, "(") {
		return MailFolder{}, false
	}
	end := strings.IndexByte(rest, ')')
	if end < 0 {
		return MailFolder{}, false
	}
	var f MailFolder
	for _, attr := range strings.Fields(rest[1:end]) {
		if i := slices.IndexFunc(specialUseAttrs, func(a string) bool { return strings.EqualFold(a, attr) }); i >= 0 {
			f.SpecialUse = specialUseAttrs[i]
			break
		}
	}
	// The delimiter is a quoted character or NIL.
	rest = strings.TrimLeft(rest[end+1:], " ")
	if _, after, ok := readIMAPString(rest); ok {
		rest = strings.TrimLeft(after, " ")
	} else {
		return MailFolder{}, false
	}
	if strings.HasPrefix(rest, "{") {
		log.Warn().Str("line", line).Msg("mail: LIST sent a folder name as a literal; folder skipped")
		return MailFolder{}, false
	}
	name, _, ok := readIMAPString(rest)
	if !ok || name == "" {
		return MailFolder{}, false
	}
	f.Name = name
	return f, true
}

// readIMAPString reads one quoted string or atom from the start of s.
func readIMAPString(s string) (value, rest string, ok bool) {
	if !strings.HasPrefix(s, `"`) {
		end := strings.IndexByte(s, ' ')
		if end < 0 {
			end = len(s)
		}
		return s[:end], s[end:], end > 0
	}
	var b strings.Builder
	for i := 1; i < len(s); i++ {
		switch s[i] {
		case '\\':
			if i+1 < len(s) {
				i++
				b.WriteByte(s[i])
			}
		case '"':
			return b.String(), s[i+1:], true
		default:
			b.WriteByte(s[i])
		}
	}
	return "", "", false
}

func isExpunge(line string) bool {
	f := strings.Fields(line)
	if len(f) < 3 {
		return false
	}
	if _, err := strconv.Atoi(f[1]); err == nil && strings.EqualFold(f[2], "EXPUNGE") {
		return true
	}
	// A QRESYNC server reports a removed UID with VANISHED (RFC 7162).
	return strings.EqualFold(f[1], "VANISHED")
}
