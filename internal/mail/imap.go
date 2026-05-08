package mail

import (
	"bufio"
	"context"
	"crypto/tls"
	"fmt"
	"strings"
	"time"

	"github.com/rs/zerolog/log"
)

func (s *Service) pollIMAP(context.Context) error {
	addr := fmt.Sprintf("%s:%d", s.cfg.IMAPHost, s.cfg.IMAPPort)
	conn, err := imapDial(addr)
	if err != nil {
		return fmt.Errorf("imap connect: %w", err)
	}
	defer func() { _ = conn.Close() }()

	if s.cfg.OAuth2Token != "" {
		xoauth2 := BuildXOAuth2Token(s.cfg.Username, s.cfg.OAuth2Token)
		if err := imapCommand(conn, fmt.Sprintf("AUTHENTICATE XOAUTH2 %s", xoauth2)); err != nil {
			return fmt.Errorf("imap xoauth2 auth: %w", err)
		}
	} else if err := imapCommand(conn, fmt.Sprintf("LOGIN %q %q", s.cfg.Username, s.cfg.Password)); err != nil {
		return fmt.Errorf("imap login: %w", err)
	}

	if err := imapCommand(conn, "SELECT INBOX"); err != nil {
		return fmt.Errorf("imap select: %w", err)
	}

	uids, err := imapSearchUnseen(conn)
	if err != nil {
		return fmt.Errorf("imap search: %w", err)
	}

	for _, uid := range uids {
		from, subject, body, err := imapFetch(conn, uid)
		if err != nil {
			log.Warn().Err(err).Int("uid", uid).Msg("mail: failed to fetch imap message")
			continue
		}
		if !s.isSenderAllowed(from) {
			log.Debug().Str("from", from).Msg("mail: sender not in allowlist")
			continue
		}
		s.PushMessage(InboundMessage{
			ID:        fmt.Sprintf("email-imap-%d", uid),
			From:      from,
			Subject:   subject,
			Body:      body,
			Timestamp: time.Now(),
			Metadata:  map[string]any{"subject": subject, "uid": uid, "protocol": "imap"},
		})
		_ = imapCommand(conn, fmt.Sprintf("STORE %d +FLAGS (\\Seen)", uid))
	}

	_ = imapCommand(conn, "LOGOUT")
	return nil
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

func imapDial(addr string) (*imapConn, error) {
	tlsConn, err := tls.Dial("tcp", addr, &tls.Config{})
	if err != nil {
		return nil, err
	}
	scanner := bufio.NewScanner(tlsConn)
	writer := bufio.NewWriter(tlsConn)
	if scanner.Scan() {
		log.Trace().Str("greeting", scanner.Text()).Msg("imap")
	}
	return &imapConn{conn: tlsConn, scanner: scanner, writer: writer}, nil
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

func imapSearchUnseen(c *imapConn) ([]int, error) {
	c.tag++
	tag := fmt.Sprintf("A%03d", c.tag)
	if _, err := c.writer.WriteString(fmt.Sprintf("%s SEARCH UNSEEN\r\n", tag)); err != nil {
		return nil, fmt.Errorf("imap: write failed: %w", err)
	}
	if err := c.writer.Flush(); err != nil {
		return nil, fmt.Errorf("imap: flush failed: %w", err)
	}

	var uids []int
	for c.scanner.Scan() {
		text := c.scanner.Text()
		if strings.HasPrefix(text, "* SEARCH") {
			for _, p := range strings.Fields(text)[2:] {
				var uid int
				if _, err := fmt.Sscanf(p, "%d", &uid); err == nil {
					uids = append(uids, uid)
				}
			}
		}
		if strings.HasPrefix(text, tag+" OK") {
			return uids, nil
		}
		if strings.HasPrefix(text, tag+" NO") || strings.HasPrefix(text, tag+" BAD") {
			return nil, fmt.Errorf("imap search: %s", text)
		}
	}
	return nil, fmt.Errorf("imap: connection closed during search")
}

func imapFetch(c *imapConn, uid int) (from, subject, body string, err error) {
	c.tag++
	tag := fmt.Sprintf("A%03d", c.tag)
	if _, err := c.writer.WriteString(fmt.Sprintf("%s FETCH %d (BODY[HEADER.FIELDS (FROM SUBJECT)] BODY[TEXT])\r\n", tag, uid)); err != nil {
		return "", "", "", fmt.Errorf("imap: write failed: %w", err)
	}
	if err := c.writer.Flush(); err != nil {
		return "", "", "", fmt.Errorf("imap: flush failed: %w", err)
	}

	var inHeader, inBody bool
	var headerBuf, bodyBuf strings.Builder
	for c.scanner.Scan() {
		text := c.scanner.Text()
		if strings.HasPrefix(text, tag+" OK") {
			break
		}
		if strings.HasPrefix(text, tag+" NO") || strings.HasPrefix(text, tag+" BAD") {
			return "", "", "", fmt.Errorf("imap fetch: %s", text)
		}
		if strings.Contains(text, "HEADER.FIELDS") {
			inHeader, inBody = true, false
			continue
		}
		if strings.Contains(text, "BODY[TEXT]") {
			inHeader, inBody = false, true
			continue
		}
		if text == ")" {
			inHeader, inBody = false, false
			continue
		}
		if inHeader {
			headerBuf.WriteString(text + "\n")
		}
		if inBody {
			bodyBuf.WriteString(text + "\n")
		}
	}

	from, subject = parseHeaderFields(headerBuf.String())
	return from, subject, truncateBody(strings.TrimSpace(bodyBuf.String())), nil
}
