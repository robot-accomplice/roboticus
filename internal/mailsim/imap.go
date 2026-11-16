package mailsim

import (
	"bufio"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
)

// IMAPServer is a fake IMAP server. It answers only the command sequence
// internal/mail.Service.pollIMAP issues: LOGIN or AUTHENTICATE, SELECT INBOX,
// SEARCH, FETCH, STORE +FLAGS (\Seen), LOGOUT.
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

func (s *IMAPServer) handle(conn net.Conn) {
	r := bufio.NewReader(conn)
	w := bufio.NewWriter(conn)
	write := func(format string, args ...any) bool {
		if _, err := fmt.Fprintf(w, format+"\r\n", args...); err != nil {
			return false
		}
		return w.Flush() == nil
	}

	// One untagged greeting. imapDial consumes exactly one line before it
	// writes the first command, so a second greeting line would be read as the
	// answer to that command.
	if !write("* OK mailsim IMAP ready") {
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
		verb, args := splitIMAPCommand(rest)

		switch strings.ToUpper(verb) {
		case "LOGIN", "AUTHENTICATE":
			// Any credential is accepted. The simulator exists so a test needs
			// no real account, and checking a made-up password proves nothing.
			if !write("%s OK authenticated", tag) {
				return
			}
		case "SELECT":
			if !write("* %d EXISTS\r\n* OK [UIDVALIDITY 1] ok\r\n%s OK [READ-WRITE] selected", len(s.mb.Search(false)), tag) {
				return
			}
		case "SEARCH":
			ids := s.mb.Search(strings.EqualFold(strings.TrimSpace(args), "UNSEEN"))
			if !write("* SEARCH%s\r\n%s OK search completed", joinIDs(ids), tag) {
				return
			}
		case "FETCH":
			if !s.writeFetch(write, tag, args) {
				return
			}
		case "STORE":
			if id, ok := firstIMAPID(args); ok && strings.Contains(strings.ToUpper(args), "\\SEEN") {
				s.mb.MarkSeen(id)
			}
			if !write("%s OK stored", tag) {
				return
			}
		case "NOOP":
			if !write("%s OK ok", tag) {
				return
			}
		case "LOGOUT":
			_ = write("* BYE closing\r\n%s OK logout completed", tag)
			return
		default:
			if !write("%s BAD unrecognised command", tag) {
				return
			}
		}
	}
}

// writeFetch answers one FETCH. The shape matters more than the content:
// readFetchResponse opens the header block on a line that CONTAINS
// "HEADER.FIELDS", opens the body block on a line that CONTAINS "BODY[TEXT]",
// and closes the current block on a line that is exactly ")". The two markers
// must therefore sit on separate lines, and neither may carry message content.
func (s *IMAPServer) writeFetch(write func(string, ...any) bool, tag, args string) bool {
	id, ok := firstIMAPID(args)
	if !ok {
		return write("%s BAD fetch needs a message number", tag)
	}
	msg, found := s.mb.Fetch(id)
	if !found {
		// A message number the mailbox does not hold is not an error: the
		// client drops the uid and carries on.
		return write("%s OK fetch completed", tag)
	}
	if strings.Contains(args, "BODY[]") {
		return writeWholeFetch(write, tag, id, msg)
	}

	var b strings.Builder
	fmt.Fprintf(&b, "* %d FETCH (BODY[HEADER.FIELDS (FROM SUBJECT)]\r\n", id)
	fmt.Fprintf(&b, "From: %s\r\n", msg.From)
	fmt.Fprintf(&b, "Subject: %s\r\n", msg.Subject)
	if msg.MessageID != "" {
		fmt.Fprintf(&b, "Message-ID: %s\r\n", msg.MessageID)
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
	return write("%s", b.String())
}

// writeWholeFetch answers the poll fetch, FETCH n (BODY[]). The client reads
// the whole message for sender authentication and counts the bytes of the {n}
// literal, as a real server sends it. So no body line needs padding here.
func writeWholeFetch(write func(string, ...any) bool, tag string, id int, msg Message) bool {
	var m strings.Builder
	fmt.Fprintf(&m, "From: %s\r\n", msg.From)
	fmt.Fprintf(&m, "Subject: %s\r\n", msg.Subject)
	if msg.MessageID != "" {
		fmt.Fprintf(&m, "Message-ID: %s\r\n", msg.MessageID)
	}
	m.WriteString("\r\n")
	for _, bodyLine := range strings.Split(msg.Body, "\n") {
		m.WriteString(strings.TrimRight(bodyLine, "\r") + "\r\n")
	}
	return write("* %d FETCH (BODY[] {%d}\r\n%s)\r\n%s OK fetch completed", id, m.Len(), m.String(), tag)
}

// splitIMAPCommand returns the first space-separated word and the rest.
func splitIMAPCommand(line string) (first, rest string) {
	first, rest, _ = strings.Cut(strings.TrimRight(line, "\r\n"), " ")
	return strings.TrimSpace(first), strings.TrimSpace(rest)
}

// firstIMAPID reads the message number that opens a FETCH or STORE argument.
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
