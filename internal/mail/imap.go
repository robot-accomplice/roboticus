package mail

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/base64"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/rs/zerolog/log"
)

const (
	IMAPSearchUnseen = "unseen"
	IMAPSearchAll    = "all"
)

func (s *Service) pollIMAP(ctx context.Context, opts PollOptions) (PollReport, error) {
	conn, err := s.imapOpen(ctx)
	if err != nil {
		return PollReport{}, err
	}
	defer func() { _ = conn.Close() }()
	return s.imapSession(ctx, conn, opts)
}

// imapOpen dials the configured server and authenticates. The caller closes
// the connection.
func (s *Service) imapOpen(ctx context.Context) (*imapConn, error) {
	if s.cfg.IMAPHost == "" {
		return nil, fmt.Errorf("imap is not configured")
	}
	conn, err := imapDial(ctx, s.cfg.IMAPHost, s.cfg.IMAPPort, s.cfg.IMAPSecurity)
	if err != nil {
		return nil, fmt.Errorf("imap connect: %w", err)
	}
	if s.usesOAuth() {
		token, err := s.oauthToken(ctx)
		if err != nil {
			_ = conn.Close()
			return nil, fmt.Errorf("imap: %w", err)
		}
		if err := imapAuthenticateXOAuth2(conn, BuildXOAuth2Token(s.cfg.Username, token)); err != nil {
			_ = conn.Close()
			s.invalidateOAuthToken()
			return nil, fmt.Errorf("imap xoauth2 auth: %w", err)
		}
	} else if err := imapCommand(conn, fmt.Sprintf("LOGIN %q %q", s.cfg.Username, s.cfg.Password)); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("imap login: %w", err)
	}
	return conn, nil
}

// imapSession runs one poll on an open, authenticated connection: SELECT,
// SEARCH, FETCH, push, STORE and LOGOUT. It holds no network code, so a test
// gives it a canned server and reaches the push site with no socket (KOP-368).
//
// Every command after SELECT uses UIDs. The metadata records the UID, and
// read_mail and move_mail act on it later, so it must still name the same
// message after other messages leave the folder. The FETCH uses BODY.PEEK: a
// plain BODY[...] fetch sets \Seen on the server (RFC 3501 6.4.5), which would
// ignore MarkSeen=false. With MarkSeen on, a STORE sets \Seen after the push,
// and also after an allowlist or subject skip, so a skipped message is not
// fetched again on every poll.
func (s *Service) imapSession(ctx context.Context, conn *imapConn, opts PollOptions) (PollReport, error) {
	if err := imapCommand(conn, "SELECT INBOX"); err != nil {
		return PollReport{}, fmt.Errorf("imap select: %w", err)
	}

	criteria, err := imapSearchCriteria(opts.IMAPSearch)
	if err != nil {
		return PollReport{}, err
	}
	uids, err := imapSearch(conn, "UID SEARCH "+criteria)
	if err != nil {
		return PollReport{}, err
	}
	report := PollReport{Searched: len(uids)}

	for _, uid := range uids {
		m, err := imapFetch(conn, uid)
		if err != nil {
			log.Warn().Err(err).Int("uid", uid).Msg("mail: failed to fetch imap message")
			continue
		}
		report.SampleSubjects = appendSampleSubject(report.SampleSubjects, m.Subject)
		if !s.isSenderAllowed(m.From) {
			report.SkippedSender++
			report.DroppedSenders = appendDroppedSender(report.DroppedSenders, m.From)
			log.Debug().Str("from", m.From).Msg("mail: sender not in allowlist")
			imapMarkSeen(conn, uid, opts)
			continue
		}
		if !subjectMatches(m.Subject, opts.SubjectContains) {
			report.SkippedSubject++
			imapMarkSeen(conn, uid, opts)
			continue
		}
		metadata := map[string]any{"subject": m.Subject, "uid": uid, "protocol": "imap"}
		// An absent key and an empty list say different things. A message with no
		// files records no attachments key, as the POP3 path does.
		if files := attachmentMetadata(m.Attachments); files != nil {
			metadata["attachments"] = files
		}
		m.Body = withInvitation(m.Body, m.Parts, m.Thread.MessageID, metadata)
		s.recordInbound(ctx, m.From, m.Subject, m.Thread, metadata)
		s.PushMessage(InboundMessage{
			ID:         fmt.Sprintf("email-imap-%d", uid),
			From:       m.From,
			Subject:    m.Subject,
			Body:       m.Body,
			RawMessage: m.Raw,
			Timestamp:  time.Now(),
			Metadata:   metadata,
		})
		report.Delivered++
		imapMarkSeen(conn, uid, opts)
	}

	_ = imapCommand(conn, "LOGOUT")
	return report, nil
}

// imapMarkSeen sets \Seen on uid when the poll asks for it. It is the only
// place the poll changes a flag.
func imapMarkSeen(conn *imapConn, uid int, opts PollOptions) {
	if opts.MarkSeen {
		_ = imapCommand(conn, fmt.Sprintf("UID STORE %d +FLAGS (\\Seen)", uid))
	}
}

type imapConn struct {
	conn    interface{ Close() error }
	scanner interface {
		Scan() bool
		Text() string
	}
	writer interface {
		WriteString(string) (int, error)
		Flush() error
	}
	tag int
}

func imapDial(ctx context.Context, host string, port int, security string) (*imapConn, error) {
	transport, err := resolveMailTransport(host, port, security)
	if err != nil {
		return nil, err
	}
	conn, err := dialMailTransport(ctx, host, port, transport)
	if err != nil {
		return nil, err
	}
	scanner := bufio.NewScanner(conn)
	scanner.Buffer(make([]byte, 4096), MaxIMAPLineBytes)
	writer := bufio.NewWriter(conn)
	if scanner.Scan() {
		log.Trace().Str("greeting", scanner.Text()).Msg("imap")
	}
	c := &imapConn{conn: conn, scanner: scanner, writer: writer}

	// STARTTLS: upgrade the plain connection in-protocol. The server sends
	// nothing between the tagged STARTTLS OK and the client's TLS handshake, so
	// the buffered scanner does not over-read past the OK line.
	if transport == transportStartTLS {
		if err := imapCommand(c, "STARTTLS"); err != nil {
			_ = conn.Close()
			return nil, fmt.Errorf("imap: STARTTLS failed: %w", err)
		}
		tlsConn := tls.Client(conn, mailTLSConfig(host))
		if err := tlsConn.Handshake(); err != nil {
			_ = conn.Close()
			return nil, fmt.Errorf("imap: TLS handshake after STARTTLS failed: %w", err)
		}
		tlsScanner := bufio.NewScanner(tlsConn)
		tlsScanner.Buffer(make([]byte, 4096), MaxIMAPLineBytes)
		c.conn = tlsConn
		c.scanner = tlsScanner
		c.writer = bufio.NewWriter(tlsConn)
	}
	return c, nil
}

func (c *imapConn) Close() error {
	return c.conn.Close()
}

func imapCommand(c *imapConn, cmd string) error {
	c.tag++
	tag := fmt.Sprintf("A%03d", c.tag)
	line := fmt.Sprintf("%s %s\r\n", tag, cmd)
	if _, err := c.writer.WriteString(line); err != nil {
		return fmt.Errorf("imap: write failed: %w", err)
	}
	if err := c.writer.Flush(); err != nil {
		return fmt.Errorf("imap: flush failed: %w", err)
	}
	for c.scanner.Scan() {
		text := c.scanner.Text()
		if strings.HasPrefix(text, tag+" OK") {
			return nil
		}
		if strings.HasPrefix(text, tag+" NO") || strings.HasPrefix(text, tag+" BAD") {
			return fmt.Errorf("imap: %s", text)
		}
	}
	return fmt.Errorf("imap: connection closed")
}

// imapAuthenticateXOAuth2 runs AUTHENTICATE XOAUTH2 with the initial response
// (RFC 4959). On a rejected token the server sends a "+" challenge with a JSON reason
// and waits for an empty line before the tagged NO. imapCommand does not answer a
// challenge, so it would wait forever there.
func imapAuthenticateXOAuth2(c *imapConn, initial string) error {
	c.tag++
	tag := fmt.Sprintf("A%03d", c.tag)
	if _, err := c.writer.WriteString(fmt.Sprintf("%s AUTHENTICATE XOAUTH2 %s\r\n", tag, initial)); err != nil {
		return fmt.Errorf("imap: write failed: %w", err)
	}
	if err := c.writer.Flush(); err != nil {
		return fmt.Errorf("imap: flush failed: %w", err)
	}
	var challenge string
	for c.scanner.Scan() {
		text := c.scanner.Text()
		switch {
		case strings.HasPrefix(text, "+"):
			challenge = strings.TrimSpace(strings.TrimPrefix(text, "+"))
			if _, err := c.writer.WriteString("\r\n"); err != nil {
				return fmt.Errorf("imap: write failed: %w", err)
			}
			if err := c.writer.Flush(); err != nil {
				return fmt.Errorf("imap: flush failed: %w", err)
			}
		case strings.HasPrefix(text, tag+" OK"):
			return nil
		case strings.HasPrefix(text, tag+" NO"), strings.HasPrefix(text, tag+" BAD"):
			if reason := decodeXOAuth2Challenge(challenge); reason != "" {
				return fmt.Errorf("imap: %s (%s)", text, reason)
			}
			return fmt.Errorf("imap: %s", text)
		}
	}
	return fmt.Errorf("imap: connection closed")
}

// decodeXOAuth2Challenge returns the server's JSON reason, for the error and the logs.
func decodeXOAuth2Challenge(b64 string) string {
	if b64 == "" {
		return ""
	}
	raw, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return ""
	}
	return string(raw)
}

func imapSearchCriteria(search string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(search)) {
	case "", IMAPSearchUnseen:
		return "UNSEEN", nil
	case IMAPSearchAll:
		return "ALL", nil
	default:
		return "", fmt.Errorf("unsupported imap search %q (want unseen or all)", search)
	}
}

// imapSearch runs a SEARCH or UID SEARCH command and returns the numbers the
// server lists.
func imapSearch(c *imapConn, cmd string) ([]int, error) {
	lines, err := imapCommandUntagged(c, cmd)
	if err != nil {
		return nil, fmt.Errorf("imap search: %w", err)
	}
	var ids []int
	for _, text := range lines {
		if !strings.HasPrefix(text, "* SEARCH") {
			continue
		}
		for _, p := range strings.Fields(text)[2:] {
			if id, err := strconv.Atoi(p); err == nil {
				ids = append(ids, id)
			}
		}
	}
	return ids, nil
}

// imapCommandUntagged runs one command and returns its untagged lines. A
// tagged NO or BAD is an error that quotes the server.
func imapCommandUntagged(c *imapConn, cmd string) ([]string, error) {
	c.tag++
	tag := fmt.Sprintf("A%03d", c.tag)
	if _, err := c.writer.WriteString(fmt.Sprintf("%s %s\r\n", tag, cmd)); err != nil {
		return nil, fmt.Errorf("imap: write failed: %w", err)
	}
	if err := c.writer.Flush(); err != nil {
		return nil, fmt.Errorf("imap: flush failed: %w", err)
	}
	var lines []string
	for c.scanner.Scan() {
		text := c.scanner.Text()
		switch {
		case strings.HasPrefix(text, tag+" OK"):
			return lines, nil
		case strings.HasPrefix(text, tag+" NO"), strings.HasPrefix(text, tag+" BAD"):
			return nil, fmt.Errorf("imap: %s", text)
		case strings.HasPrefix(text, "* "):
			lines = append(lines, text)
		}
	}
	return nil, fmt.Errorf("imap: connection closed")
}

func subjectMatches(subject string, contains string) bool {
	needle := strings.TrimSpace(contains)
	if needle == "" {
		return true
	}
	return strings.Contains(strings.ToLower(subject), strings.ToLower(needle))
}

// appendDroppedSender records a distinct, bounded sample of allowlist-rejected from-addresses
// so the poll-cycle summary can surface WHICH senders were dropped (esp. a real operator/contact
// email) at INFO instead of only DEBUG.
func appendDroppedSender(senders []string, from string) []string {
	if len(senders) >= 10 {
		return senders
	}
	from = strings.TrimSpace(from)
	if from == "" {
		return senders
	}
	for _, existing := range senders {
		if existing == from {
			return senders
		}
	}
	return append(senders, from)
}

func appendSampleSubject(samples []string, subject string) []string {
	if len(samples) >= 5 {
		return samples
	}
	subject = strings.TrimSpace(subject)
	if subject == "" {
		subject = "(empty subject)"
	}
	for _, existing := range samples {
		if existing == subject {
			return samples
		}
	}
	return append(samples, subject)
}
