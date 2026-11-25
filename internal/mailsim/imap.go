package mailsim

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
)

// IMAPServer is a fake IMAP server. It answers the commands internal/mail
// issues: LOGIN or AUTHENTICATE, LIST, SELECT, EXAMINE, SEARCH, FETCH, STORE
// +FLAGS (\Seen), MOVE, NOOP and LOGOUT. SEARCH, FETCH, STORE and MOVE also
// take the UID prefix. A UID names a message for the life of its folder; a
// sequence number is its position and shifts when a message leaves.
//
// It speaks plain text only. The engine config must set
// channels.email.imap_security = "plain". Port 993 would make the "auto" mode
// open a TLS connection the simulator cannot answer, so bind an ephemeral port.
type IMAPServer struct {
	mb       *Mailbox
	listener net.Listener
	wg       sync.WaitGroup
}

// ListenIMAP starts a fake IMAP server on 127.0.0.1. Port 0 selects a free
// port, which Port then reports.
func ListenIMAP(mb *Mailbox, port int) (*IMAPServer, error) {
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return nil, fmt.Errorf("listen imap: %w", err)
	}
	s := &IMAPServer{mb: mb, listener: ln}
	s.wg.Add(1)
	go s.serve()
	return s, nil
}

// Addr is the bound address, host:port.
func (s *IMAPServer) Addr() string { return s.listener.Addr().String() }

// Port is the bound TCP port.
func (s *IMAPServer) Port() int { return s.listener.Addr().(*net.TCPAddr).Port }

// Close stops the listener and waits for the open connections to finish.
func (s *IMAPServer) Close() error {
	err := s.listener.Close()
	s.wg.Wait()
	return err
}

func (s *IMAPServer) serve() {
	defer s.wg.Done()
	for {
		conn, err := s.listener.Accept()
		if err != nil {
			return // the listener is closed
		}
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			defer func() { _ = conn.Close() }()
			s.handle(conn)
		}()
	}
}

// imapConn is the state of one client connection.
type imapConn struct {
	mb       *Mailbox
	r        *bufio.Reader // APPEND reads its literal and AUTHENTICATE its reply from here
	write    func(string, ...any) bool
	selected string // "" until SELECT or EXAMINE succeeds
	readOnly bool   // set by EXAMINE
}

func (s *IMAPServer) handle(conn net.Conn) {
	r := bufio.NewReader(conn)
	w := bufio.NewWriter(conn)
	c := &imapConn{mb: s.mb, r: r}
	c.write = func(format string, args ...any) bool {
		if _, err := fmt.Fprintf(w, format+"\r\n", args...); err != nil {
			return false
		}
		return w.Flush() == nil
	}

	// One untagged greeting. imapDial consumes exactly one line before it
	// writes the first command, so a second greeting line would be read as the
	// answer to that command.
	if !c.write("* OK mailsim IMAP ready") {
		return
	}

	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		tag, rest := splitIMAPCommand(line)
		if tag == "" {
			continue
		}
		if !c.command(tag, rest) {
			return
		}
	}
}

// command answers one tagged command. It returns false when the connection
// must close.
func (c *imapConn) command(tag, rest string) bool {
	verb, args := splitIMAPCommand(rest)
	verb = strings.ToUpper(verb)
	byUID := verb == "UID"
	if byUID {
		verb, args = splitIMAPCommand(args)
		verb = strings.ToUpper(verb)
	}
	switch verb {
	case "LOGIN":
		// Any password is accepted. The simulator exists so a test needs no real
		// account, and checking a made-up password proves nothing. A bearer-only
		// mailbox refuses it, so an XOAUTH2 test cannot pass on the password path.
		if c.mb.bearerRequired() {
			return c.write("%s NO this mailbox accepts only XOAUTH2", tag)
		}
		return c.write("%s OK authenticated", tag)
	case "AUTHENTICATE":
		return c.authenticate(tag, args)
	case "LIST":
		return c.list(tag)
	case "SELECT", "EXAMINE":
		return c.selectFolder(tag, args, verb == "EXAMINE")
	case "NOOP":
		return c.write("%s OK ok", tag)
	case "APPEND":
		return c.appendMessage(tag, args)
	case "LOGOUT":
		_ = c.write("* BYE closing\r\n%s OK logout completed", tag)
		return false
	case "SEARCH", "FETCH", "STORE", "MOVE":
		if c.selected == "" {
			return c.write("%s BAD no mailbox selected", tag)
		}
		_, msgs, ok := c.mb.folderState(c.selected)
		if !ok {
			return c.write("%s NO [NONEXISTENT] the selected mailbox is gone", tag)
		}
		switch verb {
		case "SEARCH":
			return c.search(tag, args, msgs, byUID)
		case "FETCH":
			return c.fetch(tag, args, msgs, byUID)
		case "STORE":
			return c.store(tag, args, msgs, byUID)
		default:
			return c.move(tag, args, msgs, byUID)
		}
	default:
		return c.write("%s BAD unrecognised command", tag)
	}
}

// appendMessage answers APPEND mailbox [(flags)] {n} (RFC 3501 6.3.11). It
// sends the "+" continuation, reads the n-byte literal and the CRLF after it,
// and answers with APPENDUID (RFC 4315) so the client learns the new UID.
func (c *imapConn) appendMessage(tag, args string) bool {
	toks := imapTokens(args)
	if len(toks) < 2 {
		return c.write("%s BAD APPEND needs a mailbox and a literal", tag)
	}
	size, err := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(toks[len(toks)-1], "{"), "}"))
	if err != nil || size < 0 {
		return c.write("%s BAD APPEND needs a {n} literal", tag)
	}
	draft, seen := false, false
	for _, f := range toks[1 : len(toks)-1] {
		switch strings.ToLower(strings.Trim(f, "()")) {
		case `\draft`:
			draft = true
		case `\seen`:
			seen = true
		}
	}
	if !c.write("+ ready for literal") {
		return false
	}
	literal := make([]byte, size)
	if _, err := io.ReadFull(c.r, literal); err != nil {
		return false
	}
	if _, err := c.r.ReadString('\n'); err != nil { // the CRLF that ends the command
		return false
	}
	raw := strings.ReplaceAll(string(literal), "\r\n", "\n")
	headers, body := splitHeaders(raw)
	uid, err := c.mb.Append(toks[0], Message{
		MessageID: headers["message-id"],
		From:      headers["from"],
		To:        headers["to"],
		Subject:   headers["subject"],
		Body:      body,
		Raw:       raw,
		Seen:      seen,
		Draft:     draft,
	})
	if err != nil {
		return c.write("%s NO [TRYCREATE] %s", tag, err)
	}
	return c.write("%s OK [APPENDUID 1 %d] append completed", tag, uid)
}

func (c *imapConn) list(tag string) bool {
	var b strings.Builder
	for _, f := range c.mb.Folders() {
		attrs := `\HasNoChildren`
		if f.SpecialUse != "" {
			attrs += " " + f.SpecialUse
		}
		fmt.Fprintf(&b, "* LIST (%s) \"/\" %s\r\n", attrs, quoteIMAP(f.Name))
	}
	fmt.Fprintf(&b, "%s OK list completed", tag)
	return c.write("%s", b.String())
}

func (c *imapConn) selectFolder(tag, args string, readOnly bool) bool {
	toks := imapTokens(args)
	if len(toks) == 0 {
		return c.write("%s BAD mailbox name required", tag)
	}
	name, msgs, ok := c.mb.folderState(toks[0])
	if !ok {
		c.selected = ""
		return c.write("%s NO [NONEXISTENT] no such mailbox", tag)
	}
	c.selected, c.readOnly = name, readOnly
	mode := "READ-WRITE"
	if readOnly {
		mode = "READ-ONLY"
	}
	return c.write("* %d EXISTS\r\n* OK [UIDVALIDITY 1] ok\r\n%s OK [%s] selected", len(msgs), tag, mode)
}

// search supports ALL, SEEN, UNSEEN, FROM, SUBJECT, TEXT and SINCE. FROM,
// SUBJECT and TEXT match a substring in any case. The simulator keeps no
// dates, so SINCE matches every message. Any other key is BAD, so a client
// that sends one finds out in a test and not on a real server.
func (c *imapConn) search(tag, args string, msgs []Message, byUID bool) bool {
	toks := imapTokens(args)
	keep := make([]bool, len(msgs))
	for i := range keep {
		keep[i] = true
	}
	for i := 0; i < len(toks); i++ {
		key := strings.ToUpper(toks[i])
		var match func(Message) bool
		switch key {
		case "ALL":
			continue
		case "SEEN":
			match = func(m Message) bool { return m.Seen }
		case "UNSEEN":
			match = func(m Message) bool { return !m.Seen }
		case "FROM", "SUBJECT", "TEXT", "SINCE":
			if i+1 >= len(toks) {
				return c.write("%s BAD %s needs a value", tag, key)
			}
			i++
			needle := strings.ToLower(toks[i])
			switch key {
			case "FROM":
				match = func(m Message) bool { return strings.Contains(strings.ToLower(m.From), needle) }
			case "SUBJECT":
				match = func(m Message) bool { return strings.Contains(strings.ToLower(m.Subject), needle) }
			case "TEXT":
				match = func(m Message) bool {
					return strings.Contains(strings.ToLower(m.Subject+"\n"+m.Body), needle)
				}
			default:
				continue
			}
		default:
			return c.write("%s BAD unsupported search key %s", tag, key)
		}
		for j, m := range msgs {
			keep[j] = keep[j] && match(m)
		}
	}
	var ids []int
	for j, m := range msgs {
		if keep[j] {
			ids = append(ids, idOf(j, m, byUID))
		}
	}
	return c.write("* SEARCH%s\r\n%s OK search completed", joinIDs(ids), tag)
}

// fetch answers one FETCH. The shape matters more than the content:
// readFetchResponse opens the header block on a line that CONTAINS
// "HEADER.FIELDS", opens the body block on a line that CONTAINS "BODY[TEXT]",
// and closes the current block on a line that is exactly ")". The two markers
// must therefore sit on separate lines, and neither may carry message content.
//
// As on a real server, a FETCH of BODY[...] without .PEEK in a read-write
// mailbox sets \Seen (RFC 3501 6.4.5).
func (c *imapConn) fetch(tag, args string, msgs []Message, byUID bool) bool {
	id, ok := firstIMAPID(args)
	if !ok {
		return c.write("%s BAD fetch needs a message number", tag)
	}
	seq, found := findMessage(msgs, id, byUID)
	if !found {
		// A message the folder does not hold is not an error: the server
		// returns no data, and the client reads an empty header as not found.
		return c.write("%s OK fetch completed", tag)
	}
	msg := msgs[seq-1]
	if !c.readOnly && !strings.Contains(strings.ToUpper(args), "BODY.PEEK") {
		c.mb.MarkSeenIn(c.selected, msg.ID)
	}
	if strings.Contains(args, "BODY[]") || strings.Contains(args, "BODY.PEEK[]") {
		return writeWholeFetch(c.write, tag, seq, msg)
	}

	var b strings.Builder
	fmt.Fprintf(&b, "* %d FETCH (UID %d BODY[HEADER.FIELDS (FROM SUBJECT)]\r\n", seq, msg.ID)
	fmt.Fprintf(&b, "From: %s\r\n", msg.From)
	fmt.Fprintf(&b, "Subject: %s\r\n", msg.Subject)
	if msg.MessageID != "" {
		fmt.Fprintf(&b, "Message-ID: %s\r\n", msg.MessageID)
	}
	if msg.ContentType != "" {
		fmt.Fprintf(&b, "Content-Type: %s\r\n", msg.ContentType)
	}
	b.WriteString(")\r\n")
	b.WriteString("BODY[TEXT]\r\n")
	for _, bodyLine := range strings.Split(msg.Body, "\n") {
		// A body line that is exactly ")" would close the block early. Pad it,
		// which is what a real server avoids by sending a counted literal.
		if strings.TrimRight(bodyLine, "\r") == ")" {
			bodyLine = ") "
		}
		b.WriteString(strings.TrimRight(bodyLine, "\r") + "\r\n")
	}
	b.WriteString(")\r\n")
	fmt.Fprintf(&b, "%s OK fetch completed", tag)
	return c.write("%s", b.String())
}

func (c *imapConn) store(tag, args string, msgs []Message, byUID bool) bool {
	if c.readOnly {
		return c.write("%s NO [READ-ONLY] mailbox is read-only", tag)
	}
	if id, ok := firstIMAPID(args); ok && strings.Contains(strings.ToUpper(args), "\\SEEN") {
		if seq, found := findMessage(msgs, id, byUID); found {
			c.mb.MarkSeenIn(c.selected, msgs[seq-1].ID)
		}
	}
	return c.write("%s OK stored", tag)
}

// move answers MOVE and UID MOVE (RFC 6851). A message the folder does not
// hold gives OK with no EXPUNGE, which is what a real server sends.
func (c *imapConn) move(tag, args string, msgs []Message, byUID bool) bool {
	if c.readOnly {
		return c.write("%s NO [READ-ONLY] mailbox is read-only", tag)
	}
	toks := imapTokens(args)
	if len(toks) != 2 {
		return c.write("%s BAD move needs a message and a mailbox", tag)
	}
	id, err := strconv.Atoi(toks[0])
	if err != nil {
		return c.write("%s BAD bad message number", tag)
	}
	if _, _, ok := c.mb.folderState(toks[1]); !ok {
		return c.write("%s NO [TRYCREATE] no such mailbox", tag)
	}
	seq, found := findMessage(msgs, id, byUID)
	if !found {
		return c.write("%s OK move completed", tag)
	}
	if _, moved, err := c.mb.Move(c.selected, msgs[seq-1].ID, toks[1]); err != nil || !moved {
		return c.write("%s NO move failed", tag)
	}
	return c.write("* %d EXPUNGE\r\n%s OK move completed", seq, tag)
}

// findMessage returns the sequence number of the message a UID or sequence
// number names.
func findMessage(msgs []Message, id int, byUID bool) (seq int, found bool) {
	if !byUID {
		return id, id >= 1 && id <= len(msgs)
	}
	for i, m := range msgs {
		if m.ID == id {
			return i + 1, true
		}
	}
	return 0, false
}

func idOf(index int, m Message, byUID bool) int {
	if byUID {
		return m.ID
	}
	return index + 1
}

// imapTokens splits command arguments on spaces. A quoted string is one token
// with its \" and \\ escapes removed.
func imapTokens(args string) []string {
	var toks []string
	for i := 0; i < len(args); {
		switch args[i] {
		case ' ':
			i++
		case '"':
			var b strings.Builder
			for i++; i < len(args) && args[i] != '"'; i++ {
				if args[i] == '\\' && i+1 < len(args) {
					i++
				}
				b.WriteByte(args[i])
			}
			toks = append(toks, b.String())
			i++ // the closing quote
		default:
			j := strings.IndexByte(args[i:], ' ')
			if j < 0 {
				j = len(args) - i
			}
			toks = append(toks, args[i:i+j])
			i += j
		}
	}
	return toks
}

// quoteIMAP writes a mailbox name as an IMAP quoted string.
func quoteIMAP(name string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(name) + `"`
}

// writeWholeFetch answers the poll fetch, FETCH n (BODY[]). The client reads
// the whole message for sender authentication and counts the bytes of the {n}
// literal, as a real server sends it. So no body line needs padding here.
func writeWholeFetch(write func(string, ...any) bool, tag string, seq int, msg Message) bool {
	var m strings.Builder
	fmt.Fprintf(&m, "From: %s\r\n", msg.From)
	fmt.Fprintf(&m, "Subject: %s\r\n", msg.Subject)
	if msg.MessageID != "" {
		fmt.Fprintf(&m, "Message-ID: %s\r\n", msg.MessageID)
	}
	if msg.ContentType != "" {
		fmt.Fprintf(&m, "Content-Type: %s\r\n", msg.ContentType)
	}
	m.WriteString("\r\n")
	for _, bodyLine := range strings.Split(msg.Body, "\n") {
		m.WriteString(strings.TrimRight(bodyLine, "\r") + "\r\n")
	}
	return write("* %d FETCH (UID %d BODY[] {%d}\r\n%s)\r\n%s OK fetch completed", seq, msg.ID, m.Len(), m.String(), tag)
}

// splitIMAPCommand returns the first space-separated word and the rest.
func splitIMAPCommand(line string) (first, rest string) {
	first, rest, _ = strings.Cut(strings.TrimRight(line, "\r\n"), " ")
	return strings.TrimSpace(first), strings.TrimSpace(rest)
}

// firstIMAPID reads the message number or UID that opens a FETCH or STORE
// argument.
func firstIMAPID(args string) (int, bool) {
	fields := strings.Fields(args)
	if len(fields) == 0 {
		return 0, false
	}
	id, err := strconv.Atoi(fields[0])
	if err != nil {
		return 0, false
	}
	return id, true
}

// joinIDs formats the SEARCH result. An empty mailbox answers "* SEARCH" with
// no numbers, which is what the client reads as nothing to fetch.
func joinIDs(ids []int) string {
	var b strings.Builder
	for _, id := range ids {
		fmt.Fprintf(&b, " %d", id)
	}
	return b.String()
}
