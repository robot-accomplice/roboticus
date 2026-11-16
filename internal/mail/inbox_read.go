package mail

import (
	"context"
	"fmt"
	"net/mail"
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
// withinWindow reports whether a message with the given raw Date header falls within the
// cutoff (messages dated at/after cutoff are kept). A zero cutoff (no window requested)
// keeps everything. An UNPARSEABLE date is kept — it already passed the server-side SEARCH
// SINCE, so dropping it would silently lose a legitimate message with an odd Date header;
// over-inclusion of a rare unparseable date is safer than under-inclusion.
func withinWindow(rawDate string, cutoff time.Time) bool {
	if cutoff.IsZero() {
		return true
	}
	t, err := mail.ParseDate(rawDate)
	if err != nil {
		return true
	}
	return !t.Before(cutoff)
}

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

	conn, err := imapDial(ctx, s.cfg.IMAPHost, s.cfg.IMAPPort, s.cfg.IMAPSecurity)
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

	// Client-side HARD window bound. The server-side SEARCH SINCE is date-granular and not
	// all IMAP servers (Proton Bridge observed) honor it strictly, so a "last N days" request
	// could return messages well outside the window — and the caller's "from the last N days"
	// label would then be false. Drop any message whose parseable Date is older than the
	// cutoff so the window the caller reports is the window it actually gets. Unparseable
	// dates are KEPT (they already passed the server SINCE; better to over-include than to
	// silently drop a legit message with an odd Date header).
	var cutoff time.Time
	if sinceDays > 0 {
		cutoff = time.Now().AddDate(0, 0, -sinceDays)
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
		if !withinWindow(date, cutoff) {
			continue // older than the requested window; the server SINCE let it through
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
	cmd := fmt.Sprintf("%s FETCH %d (BODY.PEEK[HEADER.FIELDS (FROM SUBJECT DATE %s)] BODY.PEEK[TEXT])\r\n", tag, id, imapMIMEHeaderFields)
	if _, err := c.writer.WriteString(cmd); err != nil {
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
	// The attachment list is dropped here. RecentMessage is a reading view of the
	// mailbox and carries no metadata field, so there is nowhere to put it. The
	// inbound poll path records the files; this path returns the better body.
	body, _ = readableFetchBody(header, rawBody)
	return from, subject, parseHeaderDate(header), body, nil
}
