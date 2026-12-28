package calendar

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// recordedMultistatus is a calendar-query answer as a CalDAV server sends one.
//
// It is kept verbatim rather than built from the client's own types, so the
// test fails when the client stops reading what a server actually writes. It
// carries the three shapes that break a naive reader: a namespace prefix the
// client does not choose, a response that carries a 404 propstat before its
// 200 one, and a response for the collection itself that carries no calendar
// data at all. RFC 4918 fixes no order among propstat blocks, so the refused
// block is recorded first on purpose: a client that reads the first block it
// finds reads a property the server said it does not have.
const recordedMultistatus = `<?xml version="1.0" encoding="utf-8" ?>
<d:multistatus xmlns:d="DAV:" xmlns:cal="urn:ietf:params:xml:ns:caldav">
  <d:response>
    <d:href>/calendars/zack/default/</d:href>
    <d:propstat>
      <d:prop><d:getetag>"collection-etag"</d:getetag></d:prop>
      <d:status>HTTP/1.1 200 OK</d:status>
    </d:propstat>
  </d:response>
  <d:response>
    <d:href>/calendars/zack/default/standup.ics</d:href>
    <d:propstat>
      <d:prop>
        <d:getetag>"etag-standup-1"</d:getetag>
        <cal:calendar-data>BEGIN:VCALENDAR&#13;
VERSION:2.0&#13;
BEGIN:VEVENT&#13;
UID:standup@example.com&#13;
DTSTART:20261116T060000Z&#13;
DTEND:20261116T061500Z&#13;
SUMMARY:Daily standup&#13;
ORGANIZER:mailto:zack@example.com&#13;
STATUS:CONFIRMED&#13;
END:VEVENT&#13;
END:VCALENDAR&#13;
</cal:calendar-data>
      </d:prop>
      <d:status>HTTP/1.1 200 OK</d:status>
    </d:propstat>
  </d:response>
  <d:response>
    <d:href>/calendars/zack/default/review.ics</d:href>
    <d:propstat>
      <d:prop><d:getetag>"must-not-be-read"</d:getetag></d:prop>
      <d:status>HTTP/1.1 404 Not Found</d:status>
    </d:propstat>
    <d:propstat>
      <d:prop>
        <d:getetag>W/"etag-review-7"</d:getetag>
        <cal:calendar-data>BEGIN:VCALENDAR&#13;
VERSION:2.0&#13;
BEGIN:VEVENT&#13;
UID:review@example.com&#13;
DTSTART:20261116T090000Z&#13;
DTEND:20261116T100000Z&#13;
SUMMARY:Design review&#13;
END:VEVENT&#13;
END:VCALENDAR&#13;
</cal:calendar-data>
      </d:prop>
      <d:status>HTTP/1.1 200 OK</d:status>
    </d:propstat>
  </d:response>
</d:multistatus>`

const emptyMultistatus = `<?xml version="1.0" encoding="utf-8" ?>
<d:multistatus xmlns:d="DAV:" xmlns:cal="urn:ietf:params:xml:ns:caldav">
</d:multistatus>`

const singleEventResource = "BEGIN:VCALENDAR\r\n" +
	"VERSION:2.0\r\n" +
	"BEGIN:VEVENT\r\n" +
	"UID:review@example.com\r\n" +
	"DTSTART:20261116T090000Z\r\n" +
	"DTEND:20261116T100000Z\r\n" +
	"SUMMARY:Design review\r\n" +
	"END:VEVENT\r\n" +
	"END:VCALENDAR\r\n"

// capturedRequest is what the test server saw, so the test can assert what the
// client sent and not only what it did with the answer.
type capturedRequest struct {
	Method      string
	Path        string
	Depth       string
	ContentType string
	Authz       string
	Body        string
}

// newTestServer answers every request with the given status, headers and body,
// and records the last request it saw.
func newTestServer(t *testing.T, status int, header map[string]string, body string) (*httptest.Server, *capturedRequest) {
	t.Helper()
	var seen capturedRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		seen = capturedRequest{
			Method:      r.Method,
			Path:        r.URL.Path,
			Depth:       r.Header.Get("Depth"),
			ContentType: r.Header.Get("Content-Type"),
			Authz:       r.Header.Get("Authorization"),
			Body:        string(raw),
		}
		for k, v := range header {
			w.Header().Set(k, v)
		}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	return srv, &seen
}

func testClient(t *testing.T, srv *httptest.Server, adjust func(*Config)) *Client {
	t.Helper()
	cfg := Config{CalendarURL: srv.URL + "/calendars/zack/default/"}
	if adjust != nil {
		adjust(&cfg)
	}
	c, err := NewClient(cfg)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	return c
}

func testRange() (time.Time, time.Time) {
	start := time.Date(2026, 11, 16, 0, 0, 0, 0, time.UTC)
	return start, start.Add(24 * time.Hour)
}

// TestClient_ListEventsReturnsEveryEventWithItsHrefAndETag is the ticket's first
// acceptance criterion. The href and the ETag are not in the iCalendar text, so
// a client that only parses calendar-data cannot produce them, and without the
// ETag an update has nothing to put in If-Match.
func TestClient_ListEventsReturnsEveryEventWithItsHrefAndETag(t *testing.T) {
	srv, _ := newTestServer(t, http.StatusMultiStatus, nil, recordedMultistatus)
	client := testClient(t, srv, nil)
	start, end := testRange()

	objects, err := client.ListEvents(context.Background(), start, end)
	if err != nil {
		t.Fatalf("ListEvents: %v", err)
	}
	if len(objects) != 2 {
		t.Fatalf("got %d objects, want 2", len(objects))
	}

	want := []CalendarObject{
		{Href: "/calendars/zack/default/standup.ics", ETag: "etag-standup-1"},
		{Href: "/calendars/zack/default/review.ics", ETag: "etag-review-7"},
	}
	for i, w := range want {
		if objects[i].Href != w.Href {
			t.Errorf("object %d href is %q, want %q", i, objects[i].Href, w.Href)
		}
		if objects[i].ETag != w.ETag {
			t.Errorf("object %d etag is %q, want %q", i, objects[i].ETag, w.ETag)
		}
	}

	first := objects[0].Event
	if first.UID != "standup@example.com" {
		t.Errorf("first uid is %q, want %q", first.UID, "standup@example.com")
	}
	if first.Title != "Daily standup" {
		t.Errorf("first title is %q, want %q", first.Title, "Daily standup")
	}
	if wantStart := time.Date(2026, 11, 16, 6, 0, 0, 0, time.UTC); !first.Start.Equal(wantStart) {
		t.Errorf("first start is %s, want %s", first.Start, wantStart)
	}
	if first.Status != StatusConfirmed {
		t.Errorf("first status is %q, want %q", first.Status, StatusConfirmed)
	}
}

// TestClient_ListEventsSkipsAResponseWithNoCalendarData pins that the collection
// itself, which a Depth 1 report always returns, is not read as an event. A
// client that trusted the response count would report a phantom event with no
// uid and a zero start.
func TestClient_ListEventsSkipsAResponseWithNoCalendarData(t *testing.T) {
	srv, _ := newTestServer(t, http.StatusMultiStatus, nil, recordedMultistatus)
	client := testClient(t, srv, nil)
	start, end := testRange()

	objects, err := client.ListEvents(context.Background(), start, end)
	if err != nil {
		t.Fatalf("ListEvents: %v", err)
	}
	for _, o := range objects {
		if strings.HasSuffix(o.Href, "/default/") {
			t.Errorf("the collection %q was returned as an event", o.Href)
		}
		if o.Event.UID == "" {
			t.Errorf("an object with no uid came back from %q", o.Href)
		}
	}
}

// TestClient_ListEventsReadsTheAnsweredPropstat pins that the properties come
// from the 200 block. One response carries one propstat per status, so a client
// that takes the first or the last block can read a property the server said it
// does not have. The recorded 404 block holds a decoy ETag.
func TestClient_ListEventsReadsTheAnsweredPropstat(t *testing.T) {
	srv, _ := newTestServer(t, http.StatusMultiStatus, nil, recordedMultistatus)
	client := testClient(t, srv, nil)
	start, end := testRange()

	objects, err := client.ListEvents(context.Background(), start, end)
	if err != nil {
		t.Fatalf("ListEvents: %v", err)
	}
	var found bool
	for _, o := range objects {
		if o.ETag == "must-not-be-read" {
			t.Fatalf("the etag of %q came from the 404 propstat", o.Href)
		}
		if o.ETag == "" {
			t.Errorf("the object at %q carries no etag", o.Href)
		}
		if strings.HasSuffix(o.Href, "/review.ics") {
			found = true
		}
	}
	if !found {
		t.Error("the response with two propstats returned no event at all")
	}
}

// TestClient_ListEventsSendsACalendarQueryForTheRange pins the request. The
// server applies the filter, so a wrong or missing time-range is answered
// normally and only shows up as the wrong events much later.
func TestClient_ListEventsSendsACalendarQueryForTheRange(t *testing.T) {
	srv, seen := newTestServer(t, http.StatusMultiStatus, nil, emptyMultistatus)
	client := testClient(t, srv, nil)
	start, end := testRange()

	if _, err := client.ListEvents(context.Background(), start, end); err != nil {
		t.Fatalf("ListEvents: %v", err)
	}

	if seen.Method != "REPORT" {
		t.Errorf("method is %q, want REPORT", seen.Method)
	}
	if seen.Depth != "1" {
		t.Errorf("Depth is %q, want 1", seen.Depth)
	}
	if !strings.HasPrefix(seen.ContentType, "application/xml") {
		t.Errorf("Content-Type is %q, want application/xml", seen.ContentType)
	}
	for _, want := range []string{
		"calendar-query",
		`name="VEVENT"`,
		`start="20261116T000000Z"`,
		`end="20261117T000000Z"`,
		"getetag",
		"calendar-data",
	} {
		if !strings.Contains(seen.Body, want) {
			t.Errorf("the request body does not carry %q:\n%s", want, seen.Body)
		}
	}
}

// TestClient_ListEventsConvertsTheRangeToUTC pins that a range given in another
// zone is sent as the same instant. A filter sent with the wall clock reading
// of a local time asks the server for the wrong hours.
func TestClient_ListEventsConvertsTheRangeToUTC(t *testing.T) {
	srv, seen := newTestServer(t, http.StatusMultiStatus, nil, emptyMultistatus)
	client := testClient(t, srv, nil)

	gulf := time.FixedZone("GST", 4*60*60)
	start := time.Date(2026, 11, 16, 9, 0, 0, 0, gulf)

	if _, err := client.ListEvents(context.Background(), start, start.Add(time.Hour)); err != nil {
		t.Fatalf("ListEvents: %v", err)
	}
	if !strings.Contains(seen.Body, `start="20261116T050000Z"`) {
		t.Errorf("the range was not converted to UTC:\n%s", seen.Body)
	}
}

// TestClient_ListEventsEmptyRangeIsNotAnError is the ticket's second acceptance
// criterion. A quiet day is the normal case, and a client that reported it as
// an error would make every caller treat an empty calendar as a failure.
func TestClient_ListEventsEmptyRangeIsNotAnError(t *testing.T) {
	srv, _ := newTestServer(t, http.StatusMultiStatus, nil, emptyMultistatus)
	client := testClient(t, srv, nil)
	start, end := testRange()

	objects, err := client.ListEvents(context.Background(), start, end)
	if err != nil {
		t.Fatalf("an empty range returned an error: %v", err)
	}
	if objects == nil {
		t.Error("an empty range returned a nil slice, want an empty one")
	}
	if len(objects) != 0 {
		t.Errorf("got %d objects, want 0", len(objects))
	}
}

// TestClient_ListEventsRejectsAnEmptyRange pins that the client refuses a range
// it cannot ask a question with. A zero width or reversed range is a caller
// defect, and a server answers it with an empty list that reads as a quiet day.
func TestClient_ListEventsRejectsAnEmptyRange(t *testing.T) {
	srv, seen := newTestServer(t, http.StatusMultiStatus, nil, emptyMultistatus)
	client := testClient(t, srv, nil)
	start, _ := testRange()

	if _, err := client.ListEvents(context.Background(), start, start); err == nil {
		t.Fatal("a zero width range was accepted")
	}
	if seen.Method != "" {
		t.Error("the client sent a request for a zero width range")
	}
}

// TestClient_HTTPErrorNamesTheStep is the ticket's third acceptance criterion.
// The mail client names the step in every error, because "401" alone does not
// say which call the credential failed on.
func TestClient_HTTPErrorNamesTheStep(t *testing.T) {
	cases := []struct {
		name   string
		status int
		call   func(*Client) error
		step   string
	}{
		{
			name:   "report",
			status: http.StatusInternalServerError,
			step:   "caldav report",
			call: func(c *Client) error {
				start, end := testRange()
				_, err := c.ListEvents(context.Background(), start, end)
				return err
			},
		},
		{
			name:   "get",
			status: http.StatusUnauthorized,
			step:   "caldav get",
			call: func(c *Client) error {
				_, err := c.GetEvent(context.Background(), "review.ics")
				return err
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, _ := newTestServer(t, tc.status, nil, "the server is unhappy")
			client := testClient(t, srv, nil)

			err := tc.call(client)
			if err == nil {
				t.Fatalf("status %d returned no error", tc.status)
			}
			if !strings.HasPrefix(err.Error(), tc.step+":") {
				t.Errorf("the error does not name the step %q: %v", tc.step, err)
			}
			if !strings.Contains(err.Error(), http.StatusText(tc.status)) {
				t.Errorf("the error does not carry the status: %v", err)
			}
		})
	}
}

// TestClient_GetEventReturnsTheEventAndItsETag pins the read-before-write path.
// The ETag of a single resource arrives in the response header and not in a
// multistatus, so it is read from a different place than ListEvents reads it.
func TestClient_GetEventReturnsTheEventAndItsETag(t *testing.T) {
	srv, seen := newTestServer(t, http.StatusOK,
		map[string]string{"ETag": `"etag-review-7"`, "Content-Type": "text/calendar"},
		singleEventResource)
	client := testClient(t, srv, nil)

	got, err := client.GetEvent(context.Background(), "/calendars/zack/default/review.ics")
	if err != nil {
		t.Fatalf("GetEvent: %v", err)
	}
	if seen.Method != http.MethodGet {
		t.Errorf("method is %q, want GET", seen.Method)
	}
	if got.ETag != "etag-review-7" {
		t.Errorf("etag is %q, want %q", got.ETag, "etag-review-7")
	}
	if got.Event.UID != "review@example.com" {
		t.Errorf("uid is %q, want %q", got.Event.UID, "review@example.com")
	}
	if got.Href != "/calendars/zack/default/review.ics" {
		t.Errorf("href is %q, want the href that was asked for", got.Href)
	}
}

// TestClient_GetEventResolvesAHrefAgainstTheCalendarURL pins that a href from a
// multistatus can be handed straight back to GetEvent. A server returns a path,
// not a url, so a client that used it unchanged would request a relative url.
func TestClient_GetEventResolvesAHrefAgainstTheCalendarURL(t *testing.T) {
	cases := map[string]string{
		"root relative": "/calendars/zack/default/review.ics",
		"relative":      "review.ics",
	}
	for name, href := range cases {
		t.Run(name, func(t *testing.T) {
			srv, seen := newTestServer(t, http.StatusOK,
				map[string]string{"ETag": `"e"`}, singleEventResource)
			client := testClient(t, srv, nil)

			if _, err := client.GetEvent(context.Background(), href); err != nil {
				t.Fatalf("GetEvent: %v", err)
			}
			if seen.Path != "/calendars/zack/default/review.ics" {
				t.Errorf("the client requested %q, want %q", seen.Path, "/calendars/zack/default/review.ics")
			}
		})
	}
}

// TestClient_GetEventRefusesAHrefOnAnotherOrigin pins that the credential never
// leaves the configured calendar host.
//
// A href is data the server returns, not configuration. An absolute href names
// its own scheme and host, so a hostile or compromised calendar server can
// answer a REPORT with a href that points at a host it controls. A client that
// resolved it would sign that request with the principal's password and send
// the password to the attacker.
func TestClient_GetEventRefusesAHrefOnAnotherOrigin(t *testing.T) {
	reached := false
	foreign := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reached = true
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(foreign.Close)

	srv, _ := newTestServer(t, http.StatusOK, nil, singleEventResource)
	client := testClient(t, srv, func(c *Config) { c.Username = "zack"; c.Password = "secret" })

	// The href mirrors the configured collection path, so only the origin is
	// wrong. An attacker chooses the path, and chooses one that looks right.
	_, err := client.GetEvent(context.Background(), foreign.URL+"/calendars/zack/default/review.ics")
	if err == nil {
		t.Fatal("a href on another origin returned no error")
	}
	if reached {
		t.Fatal("the client sent a signed request to the other origin")
	}
}

// TestClient_GetEventRefusesAnEncodedTraversal pins the finding this guard was
// written for.
//
// ResolveReference removes dot segments from the ESCAPED path, so "..%2F..%2F"
// is one ordinary segment and survives. The decoded path then still begins with
// the collection, and a guard that reads the decoded path sees a href inside
// the calendar. What goes on the wire is the escaped path, and a server that
// decodes "%2F" before it routes the request reads another collection of the
// same account under the principal's credential.
func TestClient_GetEventRefusesAnEncodedTraversal(t *testing.T) {
	srv, seen := newTestServer(t, http.StatusOK, nil, singleEventResource)
	client := testClient(t, srv, nil)

	if _, err := client.GetEvent(context.Background(), "..%2F..%2Fother/secret.ics"); err == nil {
		t.Fatal("an encoded traversal returned no error")
	}
	if seen.Path != "" {
		t.Errorf("the client requested %q, want no request at all", seen.Path)
	}
}

// TestClient_GetEventRefusesAnEncodedSeparator isolates the encoded separator
// guard from the traversal guard beside it.
//
// This href decodes to a clean path inside the collection, so every other guard
// in resolve accepts it. Only the escaped form is wrong: the client cannot know
// whether the server reads "%2F" as a separator or as a character in a name, so
// the two readings name two different resources and the href is refused.
//
// Both spellings of the escape are tested. RFC 3986 prefers upper case hex, so
// an attacker writes "%2F", while a library that escapes a path writes "%2f":
// a guard that compares one spelling only is open to the other.
func TestClient_GetEventRefusesAnEncodedSeparator(t *testing.T) {
	for _, href := range []string{
		"sub%2fchild.ics", "sub%2Fchild.ics",
		"sub%5cchild.ics", "sub%5Cchild.ics",
		"sub%2e%2echild.ics", "sub%2E%2Echild.ics",
		"sub%252fchild.ics", "sub%252Fchild.ics",
	} {
		t.Run(href, func(t *testing.T) {
			srv, seen := newTestServer(t, http.StatusOK, nil, singleEventResource)
			client := testClient(t, srv, nil)

			if _, err := client.GetEvent(context.Background(), href); err == nil {
				t.Fatal("a href carrying an encoded separator returned no error")
			}
			if seen.Path != "" {
				t.Errorf("the client requested %q, want no request at all", seen.Path)
			}
		})
	}
}

// TestClient_GetEventRefusesAPathThatIsNotClean isolates the clean path guard.
//
// The href carries no percent encoding at all and sits under the collection, so
// it passes every other guard. An empty segment is read by one server as
// nothing and by another as a segment, which is the same differential the
// encoded separator opens.
func TestClient_GetEventRefusesAPathThatIsNotClean(t *testing.T) {
	srv, seen := newTestServer(t, http.StatusOK, nil, singleEventResource)
	client := testClient(t, srv, nil)

	if _, err := client.GetEvent(context.Background(), "/calendars/zack/default//review.ics"); err == nil {
		t.Fatal("a path that is not clean returned no error")
	}
	if seen.Path != "" {
		t.Errorf("the client requested %q, want no request at all", seen.Path)
	}
}

// TestClient_GetEventRefusesADotSegmentUnderPathParameters pins the second
// parser differential.
//
// Some servers read ";" in a segment as the start of path parameters and remove
// them before they route the request. On those servers "..;x" is the segment
// "..", which is a dot segment. Here it is an ordinary name, so the path is
// clean, it carries no percent encoding, and it sits inside the collection.
// Every other guard accepts it.
func TestClient_GetEventRefusesADotSegmentUnderPathParameters(t *testing.T) {
	for _, href := range []string{
		"..;x/other.ics", "..;/other.ics", ".;x/review.ics", ";x/review.ics",
		"..%3bx/other.ics", "..%3Bx/other.ics",
	} {
		t.Run(href, func(t *testing.T) {
			srv, seen := newTestServer(t, http.StatusOK, nil, singleEventResource)
			client := testClient(t, srv, nil)

			if _, err := client.GetEvent(context.Background(), href); err == nil {
				t.Fatal("a dot segment hidden under path parameters returned no error")
			}
			if seen.Path != "" {
				t.Errorf("the client requested %q, want no request at all", seen.Path)
			}
		})
	}
}

// TestClient_GetEventAcceptsAPathParameterThatHidesNothing pins that the guard
// refuses only the ambiguous case.
//
// A segment that carries parameters but is not a dot segment under them names
// the same resource on both readings, so it is accepted.
// The encoded spelling is accepted for the same reason: the guard names the
// ambiguous segment, not the delimiter.
func TestClient_GetEventAcceptsAPathParameterThatHidesNothing(t *testing.T) {
	for _, href := range []string{"review.ics;version=2", "review.ics%3bversion=2"} {
		t.Run(href, func(t *testing.T) {
			srv, seen := newTestServer(t, http.StatusOK, nil, singleEventResource)
			client := testClient(t, srv, nil)

			if _, err := client.GetEvent(context.Background(), href); err != nil {
				t.Fatalf("a href carrying a harmless path parameter was refused: %v", err)
			}
			if seen.Path == "" {
				t.Fatal("the client made no request")
			}
		})
	}
}

// TestClient_GetEventAcceptsAnEncodedAtSign pins that the guard refuses only
// what is ambiguous.
//
// A provider that names a collection after an email address percent encodes the
// at sign, and Go does not escape "@" in a path, so the escaped and the decoded
// forms differ. Refusing every href whose escaped form differs from the decoded
// one would refuse that provider, so the guard names the three escapes that
// change where a path points instead.
func TestClient_GetEventAcceptsAnEncodedAtSign(t *testing.T) {
	srv, seen := newTestServer(t, http.StatusOK, nil, singleEventResource)
	client := testClient(t, srv, func(c *Config) {
		c.CalendarURL = srv.URL + "/calendars/zack%40example.com/default/"
	})

	if _, err := client.GetEvent(context.Background(), "review.ics"); err != nil {
		t.Fatalf("a href under a percent encoded collection was refused: %v", err)
	}
	if seen.Path == "" {
		t.Fatal("the client made no request")
	}
}

// TestClient_GetEventRefusesAHrefOutsideTheCollection pins the second half of
// the same guard. A href on the right host but outside the calendar collection
// is still a server-chosen target, so it reads another collection of the same
// account under the principal's credential.
func TestClient_GetEventRefusesAHrefOutsideTheCollection(t *testing.T) {
	srv, seen := newTestServer(t, http.StatusOK, nil, singleEventResource)
	client := testClient(t, srv, nil)

	if _, err := client.GetEvent(context.Background(), "/calendars/other/private/secret.ics"); err == nil {
		t.Fatal("a href outside the calendar collection returned no error")
	}
	if seen.Path != "" {
		t.Errorf("the client requested %q, want no request at all", seen.Path)
	}
}

// TestClient_GetEventRejectsAResourceWithNoEvent pins that an empty VCALENDAR
// is an error. Returning a zero event would hand the caller a meeting at the
// year 1 with no uid, which an update path would then write back.
func TestClient_GetEventRejectsAResourceWithNoEvent(t *testing.T) {
	srv, _ := newTestServer(t, http.StatusOK, nil,
		"BEGIN:VCALENDAR\r\nVERSION:2.0\r\nEND:VCALENDAR\r\n")
	client := testClient(t, srv, nil)

	if _, err := client.GetEvent(context.Background(), "empty.ics"); err == nil {
		t.Fatal("a resource with no event returned no error")
	}
}

// TestClient_SendsTheConfiguredCredential pins both auth forms. A missing
// Authorization header is answered with a 401 the engine would report as a
// server fault rather than as its own omission.
func TestClient_SendsTheConfiguredCredential(t *testing.T) {
	cases := []struct {
		name   string
		adjust func(*Config)
		want   string
	}{
		{
			name:   "basic",
			adjust: func(c *Config) { c.Username = "zack"; c.Password = "secret" },
			// base64("zack:secret")
			want: "Basic emFjazpzZWNyZXQ=",
		},
		{
			name:   "bearer",
			adjust: func(c *Config) { c.BearerToken = "a-token" },
			want:   "Bearer a-token",
		},
		{
			name:   "none",
			adjust: nil,
			want:   "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, seen := newTestServer(t, http.StatusMultiStatus, nil, emptyMultistatus)
			client := testClient(t, srv, tc.adjust)
			start, end := testRange()

			if _, err := client.ListEvents(context.Background(), start, end); err != nil {
				t.Fatalf("ListEvents: %v", err)
			}
			if seen.Authz != tc.want {
				t.Errorf("Authorization is %q, want %q", seen.Authz, tc.want)
			}
		})
	}
}

// TestNewClient_RejectsAnAmbiguousCredential pins that two credentials are a
// configuration error and not a silent choice between them. Picking one would
// make the engine authenticate as something the operator did not ask for.
func TestNewClient_RejectsAnAmbiguousCredential(t *testing.T) {
	_, err := NewClient(Config{
		CalendarURL: "https://dav.example.com/calendars/zack/default/",
		Username:    "zack",
		Password:    "secret",
		BearerToken: "a-token",
	})
	if err == nil {
		t.Fatal("a configuration with two credentials was accepted")
	}
}

// TestNewClient_RejectsAnUnusableCalendarURL pins the two urls that cannot be
// requested. A relative url builds a request that fails much later with an
// error about the request and not about the setting.
func TestNewClient_RejectsAnUnusableCalendarURL(t *testing.T) {
	for name, raw := range map[string]string{
		"empty":    "   ",
		"relative": "/calendars/zack/default/",
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := NewClient(Config{CalendarURL: raw}); err == nil {
				t.Fatalf("the calendar url %q was accepted", raw)
			}
		})
	}
}

// TestClient_RejectsAnOversizeResponse pins the size cap. io.LimitReader
// truncates in silence, so without the extra byte an oversize body arrives as
// an XML parse error that names the wrong cause (decision 42).
func TestClient_RejectsAnOversizeResponse(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusMultiStatus)
		chunk := strings.Repeat("x", 1<<16)
		for written := 0; written <= responseMaxBytes; written += len(chunk) {
			if _, err := io.WriteString(w, chunk); err != nil {
				return
			}
		}
	}))
	t.Cleanup(srv.Close)

	client := testClient(t, srv, nil)
	start, end := testRange()

	_, err := client.ListEvents(context.Background(), start, end)
	if err == nil {
		t.Fatal("an oversize response returned no error")
	}
	if !strings.Contains(err.Error(), "larger than") {
		t.Errorf("the error does not name the size limit: %v", err)
	}
}

// TestClient_ReportsABodyThatIsNotAMultistatus pins that a server answering 200
// with something else is an error. A home page returned by a misconfigured
// proxy parses as no responses, which would otherwise read as a quiet day.
func TestClient_ReportsABodyThatIsNotAMultistatus(t *testing.T) {
	srv, _ := newTestServer(t, http.StatusOK, nil, "<html><body>sign in</body></html>")
	client := testClient(t, srv, nil)
	start, end := testRange()

	_, err := client.ListEvents(context.Background(), start, end)
	if err == nil {
		t.Fatal("a body that is not a multistatus returned no error")
	}
	if !strings.HasPrefix(err.Error(), "caldav report:") {
		t.Errorf("the error does not name the step: %v", err)
	}
}
