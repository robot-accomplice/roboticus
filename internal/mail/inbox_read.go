package mail

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/rs/zerolog/log"
)

// RecentMessage is a read-only view of a mailbox message for summarization. It
// is fetched with BODY.PEEK, so reading the inbox for a summary never marks the
// user's mail as \Seen.
type RecentMessage struct {
	From    string
	Subject string
	Date    string
	Body    string
}

// imapDateSince renders the RFC 3501 SEARCH date (dd-Mon-yyyy) for "messages
// since `days` ago". days <= 0 yields an empty string (no date scope).
func imapDateSince(now time.Time, days int) string {
	if days <= 0 {
		return ""
	}
	return now.AddDate(0, 0, -days).Format("02-Jan-2006")
}

// parseHeaderDate extracts the Date: header value from a HEADER.FIELDS block.
func parseHeaderDate(header string) string {
	for _, line := range strings.Split(header, "\n") {
		if strings.HasPrefix(strings.ToLower(line), "date:") {
			return strings.TrimSpace(line[5:])
		}
	}
	return ""
}

// ListRecent reads up to `limit` of the most recent INBOX messages from the
// last `sinceDays` days for summarization. It is READ-ONLY: it fetches with
// BODY.PEEK so messages are never marked \Seen, and unlike PollOnce it does not
// consume messages as inbound nor apply the sender allowlist — it is a direct
// read of the configured mailbox. Bodies are bounded per message by
// truncateBody (MaxBodyBytes).
func (s *Service) ListRecent(ctx context.Context, sinceDays, limit int) ([]RecentMessage, error) {
	if s.cfg.IMAPHost == "" {
		return nil, fmt.Errorf("imap is not configured")
	}
	if limit <= 0 {
		limit = 25
	}

	conn, err := imapDial(s.cfg.IMAPHost, s.cfg.IMAPPort, s.cfg.IMAPSecurity)
	if err != nil {
		return nil, fmt.Errorf("imap connect: %w", err)
	}
	defer func() { _ = conn.Close() }()

	if s.cfg.OAuth2Token != "" {
		xoauth2 := BuildXOAuth2Token(s.cfg.Username, s.cfg.OAuth2Token)
		if err := imapCommand(conn, fmt.Sprintf("AUTHENTICATE XOAUTH2 %s", xoauth2)); err != nil {
			return nil, fmt.Errorf("imap xoauth2 auth: %w", err)
		}
	} else if err := imapCommand(conn, fmt.Sprintf("LOGIN %q %q", s.cfg.Username, s.cfg.Password)); err != nil {
		return nil, fmt.Errorf("imap login: %w", err)
	}
	if err := imapCommand(conn, "SELECT INBOX"); err != nil {
		return nil, fmt.Errorf("imap select: %w", err)
	}

	criteria := "ALL"
	if since := imapDateSince(time.Now(), sinceDays); since != "" {
		criteria = "SINCE " + since
	}
	ids, err := imapSearch(conn, criteria)
	if err != nil {
		return nil, fmt.Errorf("imap search: %w", err)
	}
	// SEARCH returns ascending sequence numbers; the most recent are the tail.
	if len(ids) > limit {
		ids = ids[len(ids)-limit:]
	}

	out := make([]RecentMessage, 0, len(ids))
	for _, id := range ids {
		if err := ctx.Err(); err != nil {
			return out, err
		}
		from, subject, date, body, err := imapFetchPeek(conn, id)
		if err != nil {
			log.Warn().Err(err).Int("id", id).Msg("mail: failed to peek-fetch message for inbox read")
			continue
		}
		out = append(out, RecentMessage{From: from, Subject: subject, Date: date, Body: body})
	}
	_ = imapCommand(conn, "LOGOUT")
	return out, nil
}

// imapFetchPeek fetches a message READ-ONLY (BODY.PEEK — does not set \Seen),
// returning From/Subject/Date headers and the bounded body.
func imapFetchPeek(c *imapConn, id int) (from, subject, date, body string, err error) {
	c.tag++
	tag := fmt.Sprintf("A%03d", c.tag)
	if _, err := c.writer.WriteString(fmt.Sprintf("%s FETCH %d (BODY.PEEK[HEADER.FIELDS (FROM SUBJECT DATE)] BODY.PEEK[TEXT])\r\n", tag, id)); err != nil {
		return "", "", "", "", fmt.Errorf("imap: write failed: %w", err)
	}
	if err := c.writer.Flush(); err != nil {
		return "", "", "", "", fmt.Errorf("imap: flush failed: %w", err)
	}
	header, rawBody, err := readFetchResponse(c, tag)
	if err != nil {
		return "", "", "", "", err
	}
	from, subject = parseHeaderFields(header)
	return from, subject, parseHeaderDate(header), truncateBody(strings.TrimSpace(rawBody)), nil
}
