package calendar

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// PARTSTAT values a reply may carry. RFC 5545 defines more, but an engine reply
// is an answer to an invitation and answers with one of these three.
const (
	PartStatAccepted  = "ACCEPTED"
	PartStatDeclined  = "DECLINED"
	PartStatTentative = "TENTATIVE"
)

// ErrConflict reports that the calendar changed since the engine read it.
//
// The server answers 412 when a conditional write does not match. A retry at
// that point writes over the change the principal made in their own client, so
// the conflict reaches the caller as its own error. The caller must read the
// event again and propose again. It must never retry the same write.
var ErrConflict = errors.New("caldav: the calendar changed since the engine read it")

// icalContentType is the media type of a calendar object resource.
const icalContentType = "text/calendar; charset=utf-8"

// CreateEvent writes a new calendar object resource and returns its href.
//
// The href is derived from the event UID, which is the event's identity and is
// the caller's to choose. The client does not mint one: a UID the caller does
// not hold cannot be written to the reference store, and the write would be
// invisible to every later read.
//
// The request carries If-None-Match: *, so a href that already holds a resource
// fails with ErrConflict instead of destroying what is there.
func (c *Client) CreateEvent(ctx context.Context, ev Event) (CalendarObject, error) {
	if strings.TrimSpace(ev.UID) == "" {
		return CalendarObject{}, errors.New("caldav put: the event carries no uid, so the client cannot name the resource to write")
	}

	target, err := c.childURL(ev.UID + ".ics")
	if err != nil {
		return CalendarObject{}, err
	}

	req, err := c.newWrite(ctx, http.MethodPut, target, SerializeCalendar(ev))
	if err != nil {
		return CalendarObject{}, err
	}
	req.Header.Set("If-None-Match", "*")

	_, header, err := c.send(req, "put")
	if err != nil {
		return CalendarObject{}, err
	}
	return CalendarObject{Href: target, ETag: unquoteETag(header.Get("ETag")), Event: ev}, nil
}

// UpdateEvent replaces the resource at href with the event.
//
// The request carries If-Match, so a resource that changed since the read fails
// with ErrConflict. An empty etag is refused rather than sent as an
// unconditional write: a write with no precondition is the overwrite the
// precondition exists to prevent.
//
// The whole resource is replaced by this package's serialization of one event.
// A resource the principal authored may hold properties this package does not
// model, and they are lost. Use this only for a resource the engine created.
// The approval gate that decides when a write may run at all is KOP-358.
func (c *Client) UpdateEvent(ctx context.Context, href, etag string, ev Event) (CalendarObject, error) {
	target, err := c.conditionalTarget(href, etag, "put")
	if err != nil {
		return CalendarObject{}, err
	}

	req, err := c.newWrite(ctx, http.MethodPut, target, SerializeCalendar(ev))
	if err != nil {
		return CalendarObject{}, err
	}
	req.Header.Set("If-Match", quoteETag(etag))

	_, header, err := c.send(req, "put")
	if err != nil {
		return CalendarObject{}, err
	}
	return CalendarObject{Href: href, ETag: unquoteETag(header.Get("ETag")), Event: ev}, nil
}

// CancelEvent deletes the resource at href under If-Match.
//
// A cancellation is a delete and not a status change, because a calendar object
// the engine created belongs to the engine. An event the principal must still
// see as cancelled is updated with StatusCancelled instead.
func (c *Client) CancelEvent(ctx context.Context, href, etag string) error {
	target, err := c.conditionalTarget(href, etag, "delete")
	if err != nil {
		return err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, target, nil)
	if err != nil {
		return fmt.Errorf("caldav delete: building the request: %w", err)
	}
	req.Header.Set("If-Match", quoteETag(etag))
	c.sign(req)

	_, _, err = c.send(req, "delete")
	return err
}

// Reply writes the PARTSTAT of the configured identity on the resource at href.
//
// The resource is read, the ATTENDEE lines of the identity are rewritten, and
// the result is written back under If-Match. Only those lines change. The
// document is not parsed into events and serialized again, because this package
// models a subset of iCalendar: a round trip through it would drop every
// property it does not know, and an invitation the engine replies to was
// written by somebody else.
//
// Every VEVENT in the resource is answered. A recurring series carries its
// overrides in one resource, and an answer that applied to the first component
// only would leave the rest of the series unanswered.
func (c *Client) Reply(ctx context.Context, href, etag, partstat string) (CalendarObject, error) {
	if c.identity == "" {
		return CalendarObject{}, errors.New("caldav put: the client carries no identity, so it cannot say which attendee replies")
	}
	answer, err := replyPartStat(partstat)
	if err != nil {
		return CalendarObject{}, err
	}
	target, err := c.conditionalTarget(href, etag, "put")
	if err != nil {
		return CalendarObject{}, err
	}

	read, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return CalendarObject{}, fmt.Errorf("caldav get: building the request: %w", err)
	}
	read.Header.Set("Accept", "text/calendar")
	c.sign(read)

	raw, _, err := c.send(read, "get")
	if err != nil {
		return CalendarObject{}, err
	}

	body, err := setPartStat(string(raw), c.identity, answer)
	if err != nil {
		return CalendarObject{}, fmt.Errorf("caldav put: %q: %w", href, err)
	}

	req, err := c.newWrite(ctx, http.MethodPut, target, body)
	if err != nil {
		return CalendarObject{}, err
	}
	req.Header.Set("If-Match", quoteETag(etag))

	_, header, err := c.send(req, "put")
	if err != nil {
		return CalendarObject{}, err
	}

	events, err := ParseCalendar(body, c.floating)
	if err != nil || len(events) == 0 {
		// The write succeeded, so the caller is told so. The event is the
		// convenience, not the outcome.
		return CalendarObject{Href: href, ETag: unquoteETag(header.Get("ETag"))}, nil
	}
	return CalendarObject{Href: href, ETag: unquoteETag(header.Get("ETag")), Event: events[0]}, nil
}

// newWrite builds a request that carries a calendar object resource.
func (c *Client) newWrite(ctx context.Context, method, target, body string) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, method, target, strings.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("caldav %s: building the request: %w", strings.ToLower(method), err)
	}
	req.Header.Set("Content-Type", icalContentType)
	c.sign(req)
	return req, nil
}

// conditionalTarget resolves the href and refuses a write that carries no etag.
func (c *Client) conditionalTarget(href, etag, step string) (string, error) {
	if strings.TrimSpace(etag) == "" {
		return "", fmt.Errorf("caldav %s: %q carries no etag, and a write with no precondition overwrites a change the engine has not seen", step, href)
	}
	target, err := c.resolve(href)
	if err != nil {
		return "", fmt.Errorf("caldav %s: %w", step, err)
	}
	return target, nil
}

// childURL names a new resource inside the calendar collection.
//
// The base is made to end in a slash first. A url that does not end in one names
// a resource and not a collection, and resolving a name against it would replace
// the last segment: the new event would be written beside the calendar.
func (c *Client) childURL(name string) (string, error) {
	base := *c.base
	if !strings.HasSuffix(base.Path, "/") {
		base.Path += "/"
	}
	ref, err := url.Parse(url.PathEscape(name))
	if err != nil {
		return "", fmt.Errorf("caldav put: the uid %q does not make a url path: %w", name, err)
	}

	// PathEscape does not make the name safe. It makes the name one path segment
	// for Go, and it does that by percent encoding the separator rather than
	// refusing it: a uid of "../x" becomes "..%2Fx", which Go reads as one
	// segment while the server decodes it back into two. PathEscape also leaves
	// "." alone, so a uid of ".." stays a dot segment and ResolveReference walks
	// out of the collection. The same checks a server supplied href meets are
	// applied here, because the hazard is the same and only the route differs.
	target := base.ResolveReference(ref)
	if err := c.checkCollectionPath(target, name); err != nil {
		return "", fmt.Errorf("caldav put: %w", err)
	}
	return target.String(), nil
}

// replyPartStat accepts the three answers a reply may carry, in any case.
func replyPartStat(partstat string) (string, error) {
	switch strings.ToUpper(strings.TrimSpace(partstat)) {
	case PartStatAccepted:
		return PartStatAccepted, nil
	case PartStatDeclined:
		return PartStatDeclined, nil
	case PartStatTentative:
		return PartStatTentative, nil
	}
	return "", fmt.Errorf("caldav put: %q is not an answer: a reply is %s, %s or %s",
		partstat, PartStatAccepted, PartStatDeclined, PartStatTentative)
}

// quoteETag writes an etag in the form a precondition header carries. The client
// stores an etag unquoted, and an unquoted value in If-Match is not an entity
// tag: a server is entitled to read it as a syntax error or as no match.
func quoteETag(etag string) string {
	v := strings.TrimSpace(etag)
	if strings.HasPrefix(v, `"`) || strings.HasPrefix(v, `W/"`) {
		return v
	}
	return `"` + v + `"`
}

// setPartStat rewrites the PARTSTAT parameter of every ATTENDEE line that names
// the identity, and returns the document with every other line unchanged.
//
// The document is unfolded and folded again, so the fold points may move. A fold
// point carries no meaning: RFC 5545 defines it as whitespace a reader removes.
// The content lines themselves are passed through as they were read.
//
// An identity that appears on no line is an error. A reply that wrote nothing
// and reported success would leave the organizer waiting for an answer the
// engine believes it sent.
func setPartStat(document, identity, partstat string) (string, error) {
	var b strings.Builder
	changed := false

	for _, line := range unfold(document) {
		cl, ok := splitContentLine(line)
		if ok && cl.name == "ATTENDEE" && strings.EqualFold(trimMailto(cl.value), identity) {
			line = withPartStat(line, partstat)
			changed = true
		}
		b.WriteString(foldLine(line))
		b.WriteString(crlf)
	}

	if !changed {
		return "", fmt.Errorf("the resource names no attendee %q", identity)
	}
	return b.String(), nil
}

// withPartStat replaces the PARTSTAT parameter of one content line, or adds it
// when the line carries none. The name, the other parameters and the value are
// left as they were written, quoting included.
func withPartStat(line, partstat string) string {
	colon := unquotedColon(line)
	if colon < 0 {
		return line
	}

	parts := splitUnquoted(line[:colon], ';')
	rebuilt := make([]string, 0, len(parts)+1)
	replaced := false
	for _, part := range parts {
		key, _, ok := strings.Cut(part, "=")
		if ok && strings.EqualFold(strings.TrimSpace(key), "PARTSTAT") {
			if replaced {
				continue
			}
			part = "PARTSTAT=" + partstat
			replaced = true
		}
		rebuilt = append(rebuilt, part)
	}
	if !replaced {
		rebuilt = append(rebuilt, "PARTSTAT="+partstat)
	}
	return strings.Join(rebuilt, ";") + line[colon:]
}
