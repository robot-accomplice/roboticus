package calendar

import (
	"context"
	"encoding/base64"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"roboticus/internal/ical"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"
)

// responseMaxBytes caps the body the client reads from one CalDAV response.
//
// A plain io.LimitReader truncates in silence, and a truncated multistatus
// fails as an XML parse error that names the wrong cause. The client reads one
// byte past the cap instead, so an oversize body is reported as an oversize
// body. 8 MiB holds thousands of events, so a server that reaches the cap is a
// server that is wrong (KOP-354, decision 42).
const responseMaxBytes = 8 << 20

// icalUTCLayout is the iCalendar UTC date-time form a time-range filter uses.
const icalUTCLayout = "20060102T150405Z"

// Config is what the CalDAV client needs to reach one calendar collection.
//
// It is deliberately not the engine's calendar settings type. The client has no
// business knowing how the operator spells a setting, and the settings type
// lives on a different branch. The wiring between them is KOP-358.
type Config struct {
	// CalendarURL is the calendar collection the client reads.
	CalendarURL string

	// Username and Password authenticate with HTTP Basic.
	Username string
	Password string

	// BearerToken authenticates with HTTP Bearer. It cannot be combined with
	// Username and Password.
	BearerToken string

	// TokenSource authenticates with HTTP Bearer and supplies a fresh token for
	// each request. Use it for an OAuth2 access token, which expires: a fixed
	// BearerToken stops working about an hour after boot. It cannot be combined
	// with another credential.
	TokenSource TokenSource

	// HTTPClient is optional. The client uses http.DefaultClient when it is nil.
	HTTPClient *http.Client

	// Identity is the address the client acts as. A reply writes the PARTSTAT of
	// the attendee that carries it. It is optional, and only Reply needs it.
	Identity string

	// Floating is the location an iCalendar floating time is read in. It is
	// optional and defaults to UTC.
	Floating *time.Location
}

// TokenSource supplies the access token for a request.
//
// Token returns a token that is valid now. Invalidate drops the cached token,
// so the next Token call fetches a new one. The client calls Invalidate when
// the server refuses a token with 401.
type TokenSource interface {
	Token(ctx context.Context) (string, error)
	Invalidate()
}

// CalendarObject is one event as the server holds it.
//
// Href and ETag are transport identity and are not part of the event. The ETag
// is the only thing that stops a blind overwrite: an update that does not send
// If-Match destroys a change the principal made in their own client between the
// read and the write.
type CalendarObject struct {
	Href  string
	ETag  string
	Event Event
}

// Client reads events from one CalDAV calendar collection.
type Client struct {
	base      *url.URL
	doer      *http.Client
	authorize func(*http.Request)
	tokens    TokenSource
	floating  *time.Location
	identity  string
}

// NewClient validates the configuration and returns the client.
func NewClient(cfg Config) (*Client, error) {
	if strings.TrimSpace(cfg.CalendarURL) == "" {
		return nil, errors.New("caldav: the configuration must name a calendar url")
	}
	base, err := url.Parse(cfg.CalendarURL)
	if err != nil {
		return nil, fmt.Errorf("caldav: the calendar url is not a url: %w", err)
	}
	if !base.IsAbs() {
		return nil, fmt.Errorf("caldav: the calendar url %q must be absolute", cfg.CalendarURL)
	}

	hasBasic := cfg.Username != ""
	hasBearer := cfg.BearerToken != ""
	hasSource := cfg.TokenSource != nil
	if hasBasic && hasBearer {
		return nil, errors.New("caldav: the configuration carries both a password and a bearer token, so the credential to send is ambiguous")
	}
	if hasSource && (hasBasic || hasBearer) {
		return nil, errors.New("caldav: the configuration carries a token source and another credential, so the credential to send is ambiguous")
	}

	c := &Client{base: base, doer: cfg.HTTPClient, tokens: cfg.TokenSource, floating: cfg.Floating, identity: ical.TrimMailto(strings.TrimSpace(cfg.Identity))}
	if c.doer == nil {
		c.doer = http.DefaultClient
	}
	if c.floating == nil {
		c.floating = time.UTC
	}
	switch {
	case hasBearer:
		token := cfg.BearerToken
		c.authorize = func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+token) }
	case hasBasic:
		encoded := base64.StdEncoding.EncodeToString([]byte(cfg.Username + ":" + cfg.Password))
		c.authorize = func(r *http.Request) { r.Header.Set("Authorization", "Basic "+encoded) }
	}
	return c, nil
}

// ListEvents returns every event the collection holds that touches the range.
//
// The range is half open: an event that ends exactly at start is outside it.
// The server applies the filter, so a server that expands a recurring series
// returns one object per occurrence.
func (c *Client) ListEvents(ctx context.Context, start, end time.Time) ([]CalendarObject, error) {
	if !end.After(start) {
		return nil, fmt.Errorf("caldav report: the range end %s is not after its start %s",
			end.UTC().Format(time.RFC3339), start.UTC().Format(time.RFC3339))
	}

	body := calendarQuery(start, end)
	req, err := http.NewRequestWithContext(ctx, "REPORT", c.base.String(), strings.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("caldav report: building the request: %w", err)
	}
	req.Header.Set("Content-Type", "application/xml; charset=utf-8")
	req.Header.Set("Depth", "1")

	raw, _, err := c.send(req, "report")
	if err != nil {
		return nil, err
	}

	var ms multistatus
	if err := xml.Unmarshal(raw, &ms); err != nil {
		return nil, fmt.Errorf("caldav report: parsing the multistatus: %w", err)
	}

	objects := make([]CalendarObject, 0, len(ms.Responses))
	for _, resp := range ms.Responses {
		prop, ok := resp.okProp()
		if !ok || strings.TrimSpace(prop.CalendarData) == "" {
			continue
		}
		events, err := ParseCalendar(prop.CalendarData, c.floating)
		if err != nil {
			return nil, fmt.Errorf("caldav report: parsing the calendar data of %q: %w", resp.Href, err)
		}
		for _, ev := range events {
			objects = append(objects, CalendarObject{
				Href:  resp.Href,
				ETag:  unquoteETag(prop.ETag),
				Event: ev,
			})
		}
	}
	return objects, nil
}

// GetEvent reads one calendar object resource and returns it with its ETag.
//
// The href may be absolute or relative to the calendar url, which is the form a
// multistatus returns. A resource that holds more than one event, which is how
// a recurring series carries its overrides, returns the first. The update path
// needs the whole resource and owns that case (KOP-358).
func (c *Client) GetEvent(ctx context.Context, href string) (CalendarObject, error) {
	target, err := c.resolve(href)
	if err != nil {
		return CalendarObject{}, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return CalendarObject{}, fmt.Errorf("caldav get: building the request: %w", err)
	}
	req.Header.Set("Accept", "text/calendar")

	raw, header, err := c.send(req, "get")
	if err != nil {
		return CalendarObject{}, err
	}

	events, err := ParseCalendar(string(raw), c.floating)
	if err != nil {
		return CalendarObject{}, fmt.Errorf("caldav get: parsing the calendar data of %q: %w", href, err)
	}
	if len(events) == 0 {
		return CalendarObject{}, fmt.Errorf("caldav get: the resource %q holds no event", href)
	}
	return CalendarObject{
		Href:  href,
		ETag:  unquoteETag(header.Get("ETag")),
		Event: events[0],
	}, nil
}

// send performs the request and returns the body and the response headers, with
// the step named in every error so a failure says which call made it.
func (c *Client) send(req *http.Request, step string) ([]byte, http.Header, error) {
	resp, err := c.do(req)
	if err != nil {
		return nil, nil, fmt.Errorf("caldav %s: %w", step, err)
	}
	defer func() { _ = resp.Body.Close() }()

	// A failed precondition is the one status the caller must tell apart. It
	// says the calendar changed under the engine, and a retry would write over
	// that change.
	if resp.StatusCode == http.StatusPreconditionFailed {
		return nil, nil, fmt.Errorf("caldav %s: %w", step, ErrConflict)
	}

	// The status is checked before the body is read. A failing server is the
	// one most likely to answer with something enormous, and the useful error
	// is the status it answered, not the size of its error page.
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, nil, fmt.Errorf("caldav %s: the server answered %s", step, resp.Status)
	}
	raw, err := readCapped(resp.Body)
	if err != nil {
		return nil, nil, fmt.Errorf("caldav %s: %w", step, err)
	}
	return raw, resp.Header, nil
}

// do signs and performs the request.
//
// With a token source, a 401 can mean only that the access token expired
// between the fetch and the request, or that the provider revoked it early.
// The client drops the token and repeats the request one time with a new one.
// A second 401 goes back to the caller: the grant itself is bad, and a loop
// would call the token endpoint without end.
func (c *Client) do(req *http.Request) (*http.Response, error) {
	if err := c.sign(req); err != nil {
		return nil, err
	}
	resp, err := c.doer.Do(req)
	if err != nil || c.tokens == nil || resp.StatusCode != http.StatusUnauthorized {
		return resp, err
	}
	_ = resp.Body.Close()
	c.tokens.Invalidate()

	retry := req.Clone(req.Context())
	if req.GetBody != nil {
		body, err := req.GetBody()
		if err != nil {
			return nil, fmt.Errorf("rebuilding the request body for the retry: %w", err)
		}
		retry.Body = body
	}
	if err := c.sign(retry); err != nil {
		return nil, err
	}
	return c.doer.Do(retry)
}

func (c *Client) sign(req *http.Request) error {
	if c.tokens != nil {
		token, err := c.tokens.Token(req.Context())
		if err != nil {
			return fmt.Errorf("fetching the access token: %w", err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		return nil
	}
	if c.authorize != nil {
		c.authorize(req)
	}
	return nil
}

// resolve turns a href the server returned into the url to request.
//
// The href is data from the server, not configuration. An absolute href names
// its own scheme and host, so a hostile or compromised server can answer a
// REPORT with a href on another origin, and the client would then sign that
// request with the principal's credentials and send them there. The resolved
// url must therefore stay on the configured origin and inside the configured
// collection. A href that leaves either is refused.
func (c *Client) resolve(href string) (string, error) {
	if strings.TrimSpace(href) == "" {
		return "", errors.New("caldav get: the href is empty")
	}
	ref, err := url.Parse(href)
	if err != nil {
		return "", fmt.Errorf("caldav get: the href %q is not a url: %w", href, err)
	}

	// ResolveReference removes every dot segment, so the path compared here is
	// the path that will be requested.
	target := c.base.ResolveReference(ref)
	if !strings.EqualFold(target.Scheme, c.base.Scheme) || !strings.EqualFold(target.Host, c.base.Host) {
		return "", fmt.Errorf("caldav get: the href %q names %s://%s, which is not the configured calendar host %s://%s",
			href, target.Scheme, target.Host, c.base.Scheme, c.base.Host)
	}

	if err := c.checkCollectionPath(target, href); err != nil {
		return "", fmt.Errorf("caldav get: %w", err)
	}
	return target.String(), nil
}

// checkCollectionPath reports why a resolved url is not a safe target inside the
// calendar collection, and nil when it is.
//
// Two routes reach this check. A href the server returned arrives through
// resolve. A href the client derived from an event UID arrives through childURL.
// They carry the same hazard: a name that names one resource to Go and another
// to the server, because the server decodes the path before it routes the
// request. A guard placed on one route alone leaves the other open, so both
// routes call this.
func (c *Client) checkCollectionPath(target *url.URL, name string) error {
	// The path that is compared must be the path that is sent. A percent
	// encoded separator survives ResolveReference, because "..%2f.." is one
	// segment and not a dot segment, so the dot removal does not see it. The
	// decoded path then looks like it is inside the collection while the
	// escaped path, which is what goes on the wire, leaves it as soon as the
	// server decodes it.
	if escaped := target.EscapedPath(); hasEncodedSeparator(escaped) {
		return fmt.Errorf("the href %q carries a percent encoded path separator in %q, which would resolve differently on the server than it does here",
			name, escaped)
	}
	// The decoded path is tested here, not the escaped one. Both spellings of
	// the delimiter reach it: a literal ";" is carried through, and "%3b"
	// decodes to ";". The escaped path carries only one of the two, so a guard
	// on it would miss the encoded spelling.
	if hasDotSegmentUnderParameters(target.Path) {
		return fmt.Errorf("the href %q hides a dot segment under path parameters in %q, which would resolve differently on the server than it does here",
			name, target.Path)
	}
	if cleaned := strings.TrimSuffix(target.Path, "/"); cleaned != "" && path.Clean(cleaned) != cleaned {
		return fmt.Errorf("the href %q resolves to %q, which is not a clean path", name, target.Path)
	}

	collection := c.base.Path
	if !strings.HasSuffix(collection, "/") {
		collection += "/"
	}
	if target.Path != strings.TrimSuffix(collection, "/") && !strings.HasPrefix(target.Path, collection) {
		return fmt.Errorf("the href %q resolves to %q, which is outside the calendar collection %q",
			name, target.Path, collection)
	}
	return nil
}

// encodedSeparators are the escapes that mean "/", "\" or "." to a server that
// decodes a path before it routes the request. They are refused in a href
// rather than decoded here, because what they mean is the server's choice and
// the client cannot know it.
// "%25" is the escape for "%" itself. A server that decodes a path twice reads
// "%252f" as "%2f" and then as "/", so a single decode here sees an ordinary
// name and the substring test for "%2f" does not match.
var encodedSeparators = []string{"%2e", "%2f", "%5c", "%25"}

func hasEncodedSeparator(escaped string) bool {
	lower := strings.ToLower(escaped)
	for _, esc := range encodedSeparators {
		if strings.Contains(lower, esc) {
			return true
		}
	}
	return false
}

// hasDotSegmentUnderParameters reports a segment that is a dot segment once its
// path parameters are removed.
//
// Some servers read ";" in a segment as the start of path parameters and remove
// them before they route the request. On those servers "..;x" is the segment
// "..", which is a dot segment. Here it is an ordinary name, so path.Clean
// keeps it and the prefix test passes. Only the ambiguous segment is refused: a
// segment that is not a dot segment under its parameters names the same
// resource on both readings.
func hasDotSegmentUnderParameters(decoded string) bool {
	for _, segment := range strings.Split(decoded, "/") {
		name, _, found := strings.Cut(segment, ";")
		if !found {
			continue
		}
		if name == "" || name == "." || name == ".." {
			return true
		}
	}
	return false
}

// readCapped reads at most responseMaxBytes and reports an oversize body as an
// oversize body rather than letting it arrive as a parse failure.
func readCapped(r io.Reader) ([]byte, error) {
	raw, err := io.ReadAll(io.LimitReader(r, responseMaxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("reading the response: %w", err)
	}
	if len(raw) > responseMaxBytes {
		return nil, fmt.Errorf("the response is larger than the %d byte limit", responseMaxBytes)
	}
	return raw, nil
}

// calendarQuery builds the REPORT body: every event that touches the range,
// with its ETag and its calendar data.
func calendarQuery(start, end time.Time) string {
	return `<?xml version="1.0" encoding="utf-8" ?>
<C:calendar-query xmlns:D="DAV:" xmlns:C="urn:ietf:params:xml:ns:caldav">
  <D:prop>
    <D:getetag/>
    <C:calendar-data/>
  </D:prop>
  <C:filter>
    <C:comp-filter name="VCALENDAR">
      <C:comp-filter name="VEVENT">
        <C:time-range start="` + start.UTC().Format(icalUTCLayout) +
		`" end="` + end.UTC().Format(icalUTCLayout) + `"/>
      </C:comp-filter>
    </C:comp-filter>
  </C:filter>
</C:calendar-query>`
}

// unquoteETag strips the quotes an ETag is transmitted in, and the weak marker.
// The value is compared and sent back, so one spelling must be stored.
func unquoteETag(etag string) string {
	v := strings.TrimSpace(etag)
	v = strings.TrimPrefix(v, "W/")
	return strings.Trim(v, `"`)
}

type multistatus struct {
	XMLName   xml.Name      `xml:"DAV: multistatus"`
	Responses []davResponse `xml:"DAV: response"`
}

type davResponse struct {
	Href      string        `xml:"DAV: href"`
	Propstats []davPropstat `xml:"DAV: propstat"`
}

type davPropstat struct {
	Status string  `xml:"DAV: status"`
	Prop   davProp `xml:"DAV: prop"`
}

type davProp struct {
	ETag         string `xml:"DAV: getetag"`
	CalendarData string `xml:"urn:ietf:params:xml:ns:caldav calendar-data"`
}

// okProp returns the properties the server actually answered.
//
// One response carries one propstat for each status, so a 200 block and a 404
// block sit side by side. Taking the first block would read a property the
// server said it does not have.
func (r davResponse) okProp() (davProp, bool) {
	for _, ps := range r.Propstats {
		if strings.Contains(ps.Status, " 200 ") || strings.HasSuffix(ps.Status, " 200") {
			return ps.Prop, true
		}
	}
	return davProp{}, false
}
