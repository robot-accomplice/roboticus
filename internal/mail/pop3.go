package mail

import (
	"bufio"
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/rs/zerolog/log"
)

func (s *Service) pollPOP3(ctx context.Context) error {
	conn, err := pop3Dial(ctx, s.cfg.POP3Host, s.cfg.POP3Port, s.cfg.POP3Security)
	if err != nil {
		return fmt.Errorf("pop3 connect: %w", err)
	}
	defer func() { _ = conn.Close() }()

	if err := conn.command("USER " + s.cfg.Username); err != nil {
		return fmt.Errorf("pop3 user: %w", err)
	}
	if err := conn.command("PASS " + s.cfg.Password); err != nil {
		return fmt.Errorf("pop3 pass: %w", err)
	}
	return s.pop3Session(ctx, conn)
}

// pop3Session runs one poll on an open, authenticated connection: LIST, RETR,
// push and QUIT. It holds no network code, so a test gives it a canned server
// and reaches the push site with no socket (KOP-368).
func (s *Service) pop3Session(ctx context.Context, conn *pop3Conn) error {
	ids, err := conn.list()
	if err != nil {
		return fmt.Errorf("pop3 list: %w", err)
	}
	for _, id := range ids {
		seenID := fmt.Sprintf("%s:%d", s.cfg.POP3Host, id)
		s.mu.Lock()
		seen := s.seenPOP[seenID]
		if !seen {
			s.seenPOP[seenID] = true
		}
		s.mu.Unlock()
		if seen {
			continue
		}
		raw, err := conn.retr(id)
		if err != nil {
			log.Warn().Err(err).Int("id", id).Msg("mail: failed to fetch pop3 message")
			continue
		}
		from, subject, body, attachments, parts := readRawMessage(raw)
		if !s.isSenderAllowed(from) {
			log.Debug().Str("from", from).Msg("mail: sender not in allowlist")
			continue
		}
		metadata := map[string]any{"subject": subject, "uid": id, "protocol": "pop3"}
		// The key is absent when nothing was attached, so a reader can tell "no
		// files" from "this protocol does not report files".
		if list := attachmentMetadata(attachments); list != nil {
			metadata["attachments"] = list
		}
		thread := threadHeadersOf(raw)
		body = withInvitation(body, parts, thread.MessageID, metadata)
		s.recordInbound(ctx, from, subject, thread, metadata)
		s.PushMessage(InboundMessage{
			ID:         fmt.Sprintf("email-pop3-%d", id),
			From:       from,
			Subject:    subject,
			Body:       body,
			RawMessage: rawWire(raw),
			Timestamp:  time.Now(),
			Metadata:   metadata,
		})
	}
	_ = conn.command("QUIT")
	return nil
}

type pop3Conn struct {
	conn    interface{ Close() error }
	scanner *bufio.Scanner
	writer  *bufio.Writer
}

func pop3Dial(ctx context.Context, host string, port int, security string) (*pop3Conn, error) {
	transport, err := resolveMailTransport(host, port, security)
	if err != nil {
		return nil, err
	}
	// The POP3 client has no STARTTLS upgrade. Refuse rather than send the
	// password over the plain socket the STARTTLS transport connects on.
	if transport == transportStartTLS {
		return nil, fmt.Errorf("pop3: STARTTLS is not supported; use tls or plain")
	}
	conn, err := dialMailTransport(ctx, host, port, transport)
	if err != nil {
		return nil, err
	}
	c := &pop3Conn{conn: conn, scanner: bufio.NewScanner(conn), writer: bufio.NewWriter(conn)}
	if !c.scanner.Scan() {
		_ = conn.Close()
		return nil, fmt.Errorf("pop3: missing greeting")
	}
	if !strings.HasPrefix(c.scanner.Text(), "+OK") {
		_ = conn.Close()
		return nil, fmt.Errorf("pop3: %s", c.scanner.Text())
	}
	return c, nil
}

func (c *pop3Conn) Close() error {
	return c.conn.Close()
}

func (c *pop3Conn) command(command string) error {
	if _, err := c.writer.WriteString(command + "\r\n"); err != nil {
		return err
	}
	if err := c.writer.Flush(); err != nil {
		return err
	}
	if !c.scanner.Scan() {
		return fmt.Errorf("pop3: connection closed")
	}
	line := c.scanner.Text()
	if !strings.HasPrefix(line, "+OK") {
		return fmt.Errorf("pop3: %s", line)
	}
	return nil
}

func (c *pop3Conn) list() ([]int, error) {
	if _, err := c.writer.WriteString("LIST\r\n"); err != nil {
		return nil, err
	}
	if err := c.writer.Flush(); err != nil {
		return nil, err
	}
	if !c.scanner.Scan() {
		return nil, fmt.Errorf("pop3: connection closed")
	}
	if !strings.HasPrefix(c.scanner.Text(), "+OK") {
		return nil, fmt.Errorf("pop3: %s", c.scanner.Text())
	}
	var ids []int
	for c.scanner.Scan() {
		line := c.scanner.Text()
		if line == "." {
			return ids, nil
		}
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		id, err := strconv.Atoi(fields[0])
		if err == nil {
			ids = append(ids, id)
		}
	}
	return nil, fmt.Errorf("pop3: connection closed during list")
}

func (c *pop3Conn) retr(id int) (string, error) {
	if _, err := fmt.Fprintf(c.writer, "RETR %d\r\n", id); err != nil {
		return "", err
	}
	if err := c.writer.Flush(); err != nil {
		return "", err
	}
	if !c.scanner.Scan() {
		return "", fmt.Errorf("pop3: connection closed")
	}
	if !strings.HasPrefix(c.scanner.Text(), "+OK") {
		return "", fmt.Errorf("pop3: %s", c.scanner.Text())
	}
	var b strings.Builder
	for c.scanner.Scan() {
		line := c.scanner.Text()
		if line == "." {
			return b.String(), nil
		}
		// RFC 1939 byte-stuffing: the server doubles a leading dot. Undo it so the bytes match
		// what the sender signed.
		if strings.HasPrefix(line, "..") {
			line = line[1:]
		}
		b.WriteString(line)
		b.WriteByte('\n')
	}
	return "", fmt.Errorf("pop3: connection closed during retr")
}
