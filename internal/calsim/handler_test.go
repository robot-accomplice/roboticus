package calsim

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"roboticus/internal/calendar"
)

const collection = "/calendars/zack/default/"

// simulator starts the simulator over a fixture and returns the engine's own
// client pointed at it.
//
// Every test below drives the real calendar.Client. A test that built HTTP
// requests by hand would prove that the handler answers the requests the test
// author imagined, which is the failure the whole ticket exists to avoid.
func simulator(t *testing.T, body string) (*Store, *calendar.Client) {
	t.Helper()

	store, err := LoadFixture(fixtureFile(t, body), collection)
	if err != nil {
		t.Fatalf("loading the fixture: %v", err)
	}
	srv, err := ListenHTTP(store, 0)
	if err != nil {
		t.Fatalf("starting the simulator: %v", err)
	}
	t.Cleanup(func() { _ = srv.Close() })

	client, err := calendar.NewClient(calendar.Config{
		CalendarURL: srv.CalendarURL(),
		Identity:    "zack@example.com",
	})
	if err != nil {
		t.Fatalf("building the client: %v", err)
	}
	return store, client
}

func wholeOfMarch() (time.Time, time.Time) {
	return time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC), time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC)
}

func testEvent(uid string, start time.Time) calendar.Event {
	return calendar.Event{
		UID:       uid,
		Start:     start,
		End:       start.Add(30 * time.Minute),
		Title:     "Weekly review",
		Organizer: "zack@example.com",
		Attendees: []calendar.Attendee{{Email: "zack@example.com"}},
	}
}

// TestClientReadsBackTheFixture pins the first "done when": the engine's own
// client reads the seeded events through the simulator.
func TestClientReadsBackTheFixture(t *testing.T) {
	_, client := simulator(t, twoEventFixture)

	start, end := wholeOfMarch()
	objects, err := client.ListEvents(context.Background(), start, end)
	if err != nil {
		t.Fatalf("listing the events: %v", err)
	}
	if len(objects) != 2 {
		t.Fatalf("the client read %d events, want 2", len(objects))
	}

	// The order is the fixture order, which the store keeps on purpose.
	if got := objects[0].Event.UID; got != "standup" {
		t.Errorf("the first uid is %q, want %q", got, "standup")
	}
	if got := objects[0].Event.Title; got != "Daily standup" {
		t.Errorf("the first title is %q, want %q", got, "Daily standup")
	}
	if objects[0].ETag == "" {
		t.Error("the first event carries no etag, so no conditional write can be made against it")
	}
	// The href the client keeps must be the one it can GET again. A handler
	// that answered a bare name would pass every assertion above and fail the
	// next read.
	if got := objects[1].Href; !strings.HasSuffix(got, collection+"review.ics") {
		t.Errorf("the second href is %q, want one inside %q", got, collection)
	}
}

// TestTimeRangeFilterRemovesAnEventOutsideTheRange pins the fourth "done when".
//
// The filter is applied by the handler and not by the store, because the range
// is a property of the one request and not of the collection. The fixture holds
// one event in March and one in April, so a handler that ignored the range
// would answer both.
func TestTimeRangeFilterRemovesAnEventOutsideTheRange(t *testing.T) {
	_, client := simulator(t, twoEventFixture+`
[[event]]
uid = "offsite"
summary = "Offsite"
start = 2026-04-20T09:00:00Z
end = 2026-04-20T17:00:00Z
`)

	start, end := wholeOfMarch()
	objects, err := client.ListEvents(context.Background(), start, end)
	if err != nil {
		t.Fatalf("listing the events: %v", err)
	}
	for _, obj := range objects {
		if obj.Event.UID == "offsite" {
			t.Fatalf("the april event was answered for a march range")
		}
	}
	// The acceptance half. A filter that removed everything would pass the loop
	// above and answer nothing at all.
	if len(objects) != 2 {
		t.Fatalf("the client read %d events for the march range, want 2", len(objects))
	}
}

// TestRangeIsHalfOpen pins the boundary the client documents: an event that
// ends exactly at the range start is outside the range, and an event that
// starts exactly at the range end is outside it too.
func TestRangeIsHalfOpen(t *testing.T) {
	_, client := simulator(t, `
[[event]]
uid = "ends-at-start"
summary = "Ends at the range start"
start = 2026-03-02T08:00:00Z
end = 2026-03-02T09:00:00Z

[[event]]
uid = "starts-at-end"
summary = "Starts at the range end"
start = 2026-03-02T10:00:00Z
end = 2026-03-02T11:00:00Z

[[event]]
uid = "inside"
summary = "Inside the range"
start = 2026-03-02T09:30:00Z
end = 2026-03-02T09:45:00Z
`)

	objects, err := client.ListEvents(context.Background(),
		time.Date(2026, 3, 2, 9, 0, 0, 0, time.UTC),
		time.Date(2026, 3, 2, 10, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("listing the events: %v", err)
	}
	if len(objects) != 1 {
		t.Fatalf("the client read %d events, want only the one inside the range", len(objects))
	}
	if got := objects[0].Event.UID; got != "inside" {
		t.Errorf("the event read back is %q, want %q", got, "inside")
	}
}

// TestCreateThenGetReadsBackTheEvent is the acceptance test the conflict tests
// below need beside them. A handler that refused every write would pass all of
// them and store nothing.
func TestCreateThenGetReadsBackTheEvent(t *testing.T) {
	_, client := simulator(t, twoEventFixture)
	ctx := context.Background()

	written, err := client.CreateEvent(ctx, testEvent("review-7@example.com", time.Date(2026, 3, 10, 9, 0, 0, 0, time.UTC)))
	if err != nil {
		t.Fatalf("creating the event: %v", err)
	}
	if written.ETag == "" {
		t.Fatal("the create answered no etag, so no conditional write can follow it")
	}

	read, err := client.GetEvent(ctx, written.Href)
	if err != nil {
		t.Fatalf("reading the event back: %v", err)
	}
	if read.Event.UID != "review-7@example.com" {
		t.Errorf("the uid read back is %q, want %q", read.Event.UID, "review-7@example.com")
	}
	if read.ETag != written.ETag {
		t.Errorf("the get answered the etag %q and the create answered %q", read.ETag, written.ETag)
	}
}

// TestCreateOnAnExistingHrefIsAConflict pins the third "done when". The client
// sends If-None-Match: * on a create, and the simulator must answer 412 so the
// client reports ErrConflict rather than destroying what is there.
func TestCreateOnAnExistingHrefIsAConflict(t *testing.T) {
	_, client := simulator(t, twoEventFixture)

	ev := testEvent("standup", time.Date(2026, 3, 2, 9, 0, 0, 0, time.UTC))
	if _, err := client.CreateEvent(context.Background(), ev); !errors.Is(err, calendar.ErrConflict) {
		t.Fatalf("creating over the seeded standup answered %v, want ErrConflict", err)
	}
}

// TestUpdateUnderAStaleETagIsAConflict pins the second "done when".
func TestUpdateUnderAStaleETagIsAConflict(t *testing.T) {
	_, client := simulator(t, twoEventFixture)
	ctx := context.Background()

	ev := testEvent("review-7@example.com", time.Date(2026, 3, 10, 9, 0, 0, 0, time.UTC))
	first, err := client.CreateEvent(ctx, ev)
	if err != nil {
		t.Fatalf("creating the event: %v", err)
	}

	ev.Title = "Weekly review, moved"
	second, err := client.UpdateEvent(ctx, first.Href, first.ETag, ev)
	if err != nil {
		t.Fatalf("the first update under the current etag failed: %v", err)
	}
	if second.ETag == first.ETag {
		t.Fatal("the update answered the same etag, so a stale write could not be told from a current one")
	}

	// The second update carries the etag the first update replaced.
	ev.Title = "Weekly review, moved again"
	if _, err := client.UpdateEvent(ctx, first.Href, first.ETag, ev); !errors.Is(err, calendar.ErrConflict) {
		t.Fatalf("the update under the stale etag answered %v, want ErrConflict", err)
	}
}

// TestCancelUnderAStaleETagIsAConflictAndAMissingHrefIsNot pins that the two
// store errors reach the client as two different answers.
//
// A delete that fails its precondition is 412, and the client reports
// ErrConflict. A delete of a href that was never there is 404, which is not a
// conflict: nothing changed under the engine, and a caller that retried a
// conflict would retry forever.
func TestCancelUnderAStaleETagIsAConflictAndAMissingHrefIsNot(t *testing.T) {
	_, client := simulator(t, twoEventFixture)
	ctx := context.Background()

	start, end := wholeOfMarch()
	objects, err := client.ListEvents(ctx, start, end)
	if err != nil {
		t.Fatalf("listing the events: %v", err)
	}
	held := objects[0]

	if err := client.CancelEvent(ctx, held.Href, "not-the-etag"); !errors.Is(err, calendar.ErrConflict) {
		t.Fatalf("the delete under a stale etag answered %v, want ErrConflict", err)
	}
	if err := client.CancelEvent(ctx, held.Href, held.ETag); err != nil {
		t.Fatalf("the delete under the current etag failed: %v", err)
	}
	err = client.CancelEvent(ctx, held.Href, held.ETag)
	if err == nil {
		t.Fatal("the delete of a removed resource succeeded")
	}
	if errors.Is(err, calendar.ErrConflict) {
		t.Errorf("the delete of a removed resource answered ErrConflict, want a plain error: %v", err)
	}
}

// TestReplyWritesThePartStatBack drives the one client call that reads and then
// writes the same resource under If-Match.
func TestReplyWritesThePartStatBack(t *testing.T) {
	_, client := simulator(t, twoEventFixture)
	ctx := context.Background()

	start, end := wholeOfMarch()
	objects, err := client.ListEvents(ctx, start, end)
	if err != nil {
		t.Fatalf("listing the events: %v", err)
	}
	held := objects[0] // the standup, which names zack as an attendee

	replied, err := client.Reply(ctx, held.Href, held.ETag, calendar.PartStatAccepted)
	if err != nil {
		t.Fatalf("replying to the event: %v", err)
	}

	read, err := client.GetEvent(ctx, held.Href)
	if err != nil {
		t.Fatalf("reading the reply back: %v", err)
	}
	if read.ETag != replied.ETag {
		t.Errorf("the get answered the etag %q and the reply answered %q", read.ETag, replied.ETag)
	}
	var found bool
	for _, at := range read.Event.Attendees {
		if at.Email == "zack@example.com" {
			found = true
			if at.PartStat != calendar.PartStatAccepted {
				t.Errorf("the partstat read back is %q, want %q", at.PartStat, calendar.PartStatAccepted)
			}
		}
	}
	if !found {
		t.Error("the resource read back names no attendee zack@example.com")
	}
}

// TestReportAnswersOnePropstatForEachStatus pins the multistatus shape the
// client's okProp depends on.
//
// A response carries one propstat block for each status. A property the server
// holds sits in the 200 block, and a property it does not hold sits in a 404
// block beside it. The client takes the 200 block, so a simulator that answered
// one merged block would let a client bug through that a real server catches.
//
// The request is built here and not by the client, because the client asks only
// for properties the simulator holds and so cannot produce the 404 block.
func TestReportAnswersOnePropstatForEachStatus(t *testing.T) {
	srv := rawServer(t, twoEventFixture)

	query := `<?xml version="1.0" encoding="utf-8" ?>
<C:calendar-query xmlns:D="DAV:" xmlns:C="urn:ietf:params:xml:ns:caldav">
  <D:prop>
    <D:getetag/>
    <D:displayname/>
  </D:prop>
  <C:filter>
    <C:comp-filter name="VCALENDAR">
      <C:comp-filter name="VEVENT">
        <C:time-range start="20260301T000000Z" end="20260401T000000Z"/>
      </C:comp-filter>
    </C:comp-filter>
  </C:filter>
</C:calendar-query>`

	req, err := http.NewRequestWithContext(context.Background(), "REPORT", srv.CalendarURL(), strings.NewReader(query))
	if err != nil {
		t.Fatalf("building the report: %v", err)
	}
	req.Header.Set("Content-Type", "application/xml; charset=utf-8")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("sending the report: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	body := readAll(t, resp)
	if !strings.Contains(body, "HTTP/1.1 200 OK") {
		t.Error("the multistatus carries no 200 propstat for the etag the simulator holds")
	}
	if !strings.Contains(body, "HTTP/1.1 404 Not Found") {
		t.Error("the multistatus carries no 404 propstat for the property the simulator does not hold")
	}
	if !strings.Contains(body, "<D:displayname/>") {
		t.Error("the 404 propstat does not name the property that was not found")
	}
}

// readAll reads a response body in full.
func readAll(t *testing.T, resp *http.Response) string {
	t.Helper()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("reading the response body: %v", err)
	}
	return string(body)
}

// rawServer starts the simulator without a client, for the assertions that are
// about the bytes on the wire rather than about what the client makes of them.
func rawServer(t *testing.T, body string) *Server {
	t.Helper()
	store, err := LoadFixture(fixtureFile(t, body), collection)
	if err != nil {
		t.Fatalf("loading the fixture: %v", err)
	}
	srv, err := ListenHTTP(store, 0)
	if err != nil {
		t.Fatalf("starting the simulator: %v", err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	return srv
}

// TestTheWireETagIsQuoted pins the form of the etag the simulator sends.
//
// The client strips the quotes on the way in and adds them back on a
// precondition header, so a simulator that answered a bare etag would round
// trip with this client and still be wrong. An entity tag is quoted by
// definition, and a simulator that is loose where the real server is strict
// hides the defect it exists to catch.
func TestTheWireETagIsQuoted(t *testing.T) {
	srv := rawServer(t, twoEventFixture)

	resp, err := http.Get(srv.CalendarURL() + "review.ics")
	if err != nil {
		t.Fatalf("reading the resource: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	etag := resp.Header.Get("ETag")
	if !strings.HasPrefix(etag, `"`) || !strings.HasSuffix(etag, `"`) || len(etag) < 3 {
		t.Errorf("the ETag header is %q, want a quoted entity tag", etag)
	}
	if body := readAll(t, resp); !strings.Contains(body, "UID:design-review") {
		t.Error("the resource read back does not carry the fixture event")
	}
}

// TestANonLoopbackHostHeaderIsRefused pins the rebinding guard.
//
// The listener binds 127.0.0.1, so no other machine opens a socket to it. A web
// page the operator visits does: the page resolves its own name to 127.0.0.1,
// and the browser then sends the request with that name in the Host header. The
// simulator checks no credential, so the page would otherwise read and write
// the collection. The name in the header is the only thing that separates the
// page from the engine.
//
// The test sends a real request on the real listener and overrides Host, which
// is what the browser does. A handler-level stub would not prove the listener
// serves the request at all.
func TestANonLoopbackHostHeaderIsRefused(t *testing.T) {
	srv := rawServer(t, twoEventFixture)

	req, err := http.NewRequest(http.MethodGet, srv.CalendarURL()+"review.ics", nil)
	if err != nil {
		t.Fatalf("building the request: %v", err)
	}
	req.Host = "calendar.example.com"

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("sending the request: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("a foreign Host header answers %d, want 403", resp.StatusCode)
	}
	if body := readAll(t, resp); strings.Contains(body, "UID:design-review") {
		t.Error("the refused request still returned the resource")
	}
}

// TestTheEngineReachesTheSimulatorThroughTheGuard is the acceptance half.
//
// A guard that refused every request would pass the test above. The engine's
// own client must still read the collection with the Host the listener gives.
func TestTheEngineReachesTheSimulatorThroughTheGuard(t *testing.T) {
	srv := rawServer(t, twoEventFixture)

	resp, err := http.Get(srv.CalendarURL() + "review.ics")
	if err != nil {
		t.Fatalf("reading the resource: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the loopback Host header answers %d, want 200", resp.StatusCode)
	}
	if body := readAll(t, resp); !strings.Contains(body, "UID:design-review") {
		t.Error("the resource read back does not carry the fixture event")
	}
}
