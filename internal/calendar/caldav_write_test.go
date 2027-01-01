package calendar

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// recordedInvitation is an invitation as another system sends one.
//
// It is kept verbatim, and it carries the properties this package does not
// model: an RRULE, an X- property, a VALARM and a second VEVENT that overrides
// one occurrence. A reply that parsed the document and serialized it again
// would drop all of them, so the fixture is what proves the reply does not.
const recordedInvitation = "BEGIN:VCALENDAR\r\n" +
	"VERSION:2.0\r\n" +
	"PRODID:-//Example Corp//Scheduler//EN\r\n" +
	"METHOD:REQUEST\r\n" +
	"BEGIN:VEVENT\r\n" +
	"UID:review-7@example.com\r\n" +
	"DTSTART:20261116T090000Z\r\n" +
	"DTEND:20261116T093000Z\r\n" +
	"RRULE:FREQ=WEEKLY;BYDAY=MO\r\n" +
	"SUMMARY:Weekly review\r\n" +
	"X-EXAMPLE-ROOM:Meeting room 3\r\n" +
	"ORGANIZER:mailto:chair@example.com\r\n" +
	"ATTENDEE;CN=\"Chair, The\";ROLE=CHAIR;PARTSTAT=ACCEPTED:mailto:chair@example.com\r\n" +
	"ATTENDEE;CN=Zack Gleeson;ROLE=REQ-PARTICIPANT;PARTSTAT=NEEDS-ACTION:mailto:\r\n" +
	" zack@example.com\r\n" +
	"BEGIN:VALARM\r\n" +
	"ACTION:DISPLAY\r\n" +
	"TRIGGER:-PT10M\r\n" +
	"END:VALARM\r\n" +
	"END:VEVENT\r\n" +
	"BEGIN:VEVENT\r\n" +
	"UID:review-7@example.com\r\n" +
	"RECURRENCE-ID:20261123T090000Z\r\n" +
	"DTSTART:20261123T100000Z\r\n" +
	"DTEND:20261123T103000Z\r\n" +
	"SUMMARY:Weekly review, moved\r\n" +
	// The principal organizes the moved occurrence. An ORGANIZER line carries
	// the same address as the ATTENDEE line and must not be answered: only an
	// ATTENDEE holds a PARTSTAT.
	"ORGANIZER:mailto:zack@example.com\r\n" +
	"ATTENDEE;CN=Zack Gleeson;ROLE=REQ-PARTICIPANT:mailto:zack@example.com\r\n" +
	"END:VEVENT\r\n" +
	"END:VCALENDAR\r\n"

const testIdentity = "zack@example.com"

// scriptedRequest is one request as the server received it, headers included.
type scriptedRequest struct {
	Method      string
	Path        string
	IfMatch     string
	IfNoneMatch string
	ContentType string
	Body        string
}

// scriptedResponse is one answer the server gives, in order.
type scriptedResponse struct {
	status int
	etag   string
	body   string
}

// newScriptedServer answers each request with the next response, and records
// every request it received. A test that asserts a conflict makes no second
// request reads the length of the record.
func newScriptedServer(t *testing.T, responses ...scriptedResponse) (*httptest.Server, *[]scriptedRequest) {
	t.Helper()
	var seen []scriptedRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		seen = append(seen, scriptedRequest{
			Method:      r.Method,
			Path:        r.URL.Path,
			IfMatch:     r.Header.Get("If-Match"),
			IfNoneMatch: r.Header.Get("If-None-Match"),
			ContentType: r.Header.Get("Content-Type"),
			Body:        string(raw),
		})
		n := len(seen) - 1
		if n >= len(responses) {
			t.Errorf("the client made request %d, and the test scripted %d", n+1, len(responses))
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		resp := responses[n]
		if resp.etag != "" {
			w.Header().Set("ETag", resp.etag)
		}
		w.WriteHeader(resp.status)
		_, _ = io.WriteString(w, resp.body)
	}))
	t.Cleanup(srv.Close)
	return srv, &seen
}

func writeClient(t *testing.T, srv *httptest.Server) *Client {
	t.Helper()
	return testClient(t, srv, func(cfg *Config) { cfg.Identity = testIdentity })
}

// unfoldedBody joins the folded lines of an iCalendar body (RFC 5545 §3.1), so a test can match a
// property that the serializer split across lines.
func unfoldedBody(body string) string {
	return strings.ReplaceAll(strings.NewReplacer("\r\n ", "", "\r\n\t", "").Replace(body), "\r\n", "\n")
}

func testEvent() Event {
	start := time.Date(2026, 11, 16, 9, 0, 0, 0, time.UTC)
	return Event{
		UID:    "review-7@example.com",
		Start:  start,
		End:    start.Add(30 * time.Minute),
		Title:  "Weekly review",
		Status: StatusConfirmed,
	}
}

func TestClient_CreateEventSendsIfNoneMatchToANewHref(t *testing.T) {
	srv, seen := newScriptedServer(t, scriptedResponse{status: http.StatusCreated, etag: `"etag-1"`})

	obj, err := writeClient(t, srv).CreateEvent(context.Background(), testEvent())
	if err != nil {
		t.Fatalf("CreateEvent: %v", err)
	}

	if len(*seen) != 1 {
		t.Fatalf("the client made %d requests, and a create is one", len(*seen))
	}
	req := (*seen)[0]
	if req.Method != http.MethodPut {
		t.Errorf("the create used %s and not PUT", req.Method)
	}
	// The star precondition is what makes a create a create. Without it the
	// request replaces whatever already holds the href.
	if req.IfNoneMatch != "*" {
		t.Errorf("If-None-Match is %q and not %q", req.IfNoneMatch, "*")
	}
	if req.IfMatch != "" {
		t.Errorf("a create carries If-Match %q, so it can replace an event", req.IfMatch)
	}
	if !strings.HasPrefix(req.ContentType, "text/calendar") {
		t.Errorf("the body was sent as %q", req.ContentType)
	}
	if want := "/calendars/zack/default/review-7@example.com.ics"; req.Path != want {
		t.Errorf("the create wrote to %q and not %q", req.Path, want)
	}
	if !strings.Contains(req.Body, "UID:review-7@example.com") {
		t.Errorf("the body carries no uid:\n%s", req.Body)
	}
	if obj.ETag != "etag-1" {
		t.Errorf("the returned etag is %q and not %q", obj.ETag, "etag-1")
	}
	if !strings.HasSuffix(obj.Href, "/review-7@example.com.ics") {
		t.Errorf("the returned href is %q", obj.Href)
	}
}

func TestClient_CreateEventWritesInsideACollectionWithNoTrailingSlash(t *testing.T) {
	srv, seen := newScriptedServer(t, scriptedResponse{status: http.StatusCreated})

	c, err := NewClient(Config{CalendarURL: srv.URL + "/calendars/zack/default"})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	if _, err := c.CreateEvent(context.Background(), testEvent()); err != nil {
		t.Fatalf("CreateEvent: %v", err)
	}

	// Resolving a name against a url with no trailing slash replaces the last
	// segment, which would write the event beside the calendar.
	if want := "/calendars/zack/default/review-7@example.com.ics"; (*seen)[0].Path != want {
		t.Errorf("the create wrote to %q and not %q", (*seen)[0].Path, want)
	}
}

func TestClient_CreateEventRejectsAnEventWithNoUID(t *testing.T) {
	srv, seen := newScriptedServer(t)

	ev := testEvent()
	ev.UID = ""
	if _, err := writeClient(t, srv).CreateEvent(context.Background(), ev); err == nil {
		t.Fatal("an event with no uid was written, and nothing can find it again")
	}
	if len(*seen) != 0 {
		t.Errorf("the client made %d requests for an event it cannot name", len(*seen))
	}
}

// TestClient_CreateEventRefusesAUIDThatEscapesTheCollection pins that a uid is
// data and not a name the client trusts.
//
// The uid reaches the client from an event the engine composed, and an event can
// carry a uid that came from a remote invitation. url.PathEscape does not make
// such a uid safe: it percent encodes the separator rather than refusing it, so
// "../../other" becomes "..%2F..%2Fother", which Go reads as one path segment
// and the server decodes back into a traversal.
func TestClient_CreateEventRefusesAUIDThatEscapesTheCollection(t *testing.T) {
	srv, seen := newScriptedServer(t)

	ev := testEvent()
	ev.UID = "../../other"
	if _, err := writeClient(t, srv).CreateEvent(context.Background(), ev); err == nil {
		t.Fatal("a uid that carries a path separator was written")
	}
	if len(*seen) != 0 {
		t.Errorf("the client made %d requests for a uid it must refuse", len(*seen))
	}
}

// TestChildURLRefusesEverySpellingOfATraversal tests childURL directly, because
// CreateEvent always appends ".ics" and so cannot send a bare dot segment. The
// guard still belongs on childURL: it is the function that turns a name into a
// url, and the next caller may not append a suffix.
//
// Two spellings are tested, and one guard does not catch both. PathEscape
// escapes "/" and "%", so an encoded separator is found by the substring test.
// PathEscape does not escape ".", so a dot segment survives into
// ResolveReference, which removes it and lands in the parent collection. Only
// the collection prefix test sees that one.
func TestChildURLRefusesEverySpellingOfATraversal(t *testing.T) {
	srv, _ := newScriptedServer(t)
	c := writeClient(t, srv)

	for _, name := range []string{"../../other.ics", "..", "../sibling", "..%2fother.ics"} {
		if got, err := c.childURL(name); err == nil {
			t.Errorf("the name %q resolved to %q, and it leaves the collection", name, got)
		}
	}

	// An ordinary name still resolves. A guard that refused every name would
	// pass every test above and write nothing at all.
	got, err := c.childURL("review-7@example.com.ics")
	if err != nil {
		t.Fatalf("an ordinary name was refused: %v", err)
	}
	if want := srv.URL + "/calendars/zack/default/review-7@example.com.ics"; got != want {
		t.Errorf("the name resolved to %q and not %q", got, want)
	}
}

func TestClient_UpdateEventSendsTheQuotedIfMatch(t *testing.T) {
	srv, seen := newScriptedServer(t, scriptedResponse{status: http.StatusNoContent, etag: `"etag-2"`})

	obj, err := writeClient(t, srv).UpdateEvent(context.Background(),
		"/calendars/zack/default/review.ics", "etag-1", testEvent())
	if err != nil {
		t.Fatalf("UpdateEvent: %v", err)
	}

	req := (*seen)[0]
	if req.Method != http.MethodPut {
		t.Errorf("the update used %s and not PUT", req.Method)
	}
	// The client stores an etag unquoted. An unquoted value in If-Match is not
	// an entity tag, and a server may read it as no match at all.
	if req.IfMatch != `"etag-1"` {
		t.Errorf("If-Match is %q and not %q", req.IfMatch, `"etag-1"`)
	}
	if req.IfNoneMatch != "" {
		t.Errorf("the update carries If-None-Match %q", req.IfNoneMatch)
	}
	if obj.ETag != "etag-2" {
		t.Errorf("the returned etag is %q and not the one the server answered", obj.ETag)
	}
}

func TestClient_UpdateEventKeepsAnEtagThatIsAlreadyQuoted(t *testing.T) {
	srv, seen := newScriptedServer(t, scriptedResponse{status: http.StatusNoContent})

	if _, err := writeClient(t, srv).UpdateEvent(context.Background(),
		"/calendars/zack/default/review.ics", `W/"etag-1"`, testEvent()); err != nil {
		t.Fatalf("UpdateEvent: %v", err)
	}
	if got := (*seen)[0].IfMatch; got != `W/"etag-1"` {
		t.Errorf("If-Match is %q, so the tag was quoted twice", got)
	}
}

func TestClient_CancelEventDeletesUnderIfMatch(t *testing.T) {
	srv, seen := newScriptedServer(t, scriptedResponse{status: http.StatusNoContent})

	if err := writeClient(t, srv).CancelEvent(context.Background(),
		"/calendars/zack/default/review.ics", "etag-1"); err != nil {
		t.Fatalf("CancelEvent: %v", err)
	}

	req := (*seen)[0]
	if req.Method != http.MethodDelete {
		t.Errorf("the cancel used %s and not DELETE", req.Method)
	}
	if req.IfMatch != `"etag-1"` {
		t.Errorf("If-Match is %q and not %q", req.IfMatch, `"etag-1"`)
	}
}

// TestClient_AConditionalWriteRefusesAnEmptyEtag pins the guard that keeps a
// caller with no etag from writing anyway. A write with no precondition is the
// overwrite the precondition exists to prevent, so it is refused here and not
// sent unconditionally.
func TestClient_AConditionalWriteRefusesAnEmptyEtag(t *testing.T) {
	cases := []struct {
		name string
		call func(c *Client) error
	}{
		{"update", func(c *Client) error {
			_, err := c.UpdateEvent(context.Background(), "/calendars/zack/default/review.ics", "", testEvent())
			return err
		}},
		{"cancel", func(c *Client) error {
			return c.CancelEvent(context.Background(), "/calendars/zack/default/review.ics", "")
		}},
		{"reply", func(c *Client) error {
			_, err := c.Reply(context.Background(), "/calendars/zack/default/review.ics", "  ", PartStatAccepted)
			return err
		}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, seen := newScriptedServer(t)
			if err := tc.call(writeClient(t, srv)); err == nil {
				t.Fatal("the write went out with no precondition")
			}
			if len(*seen) != 0 {
				t.Errorf("the client made %d requests with no precondition", len(*seen))
			}
		})
	}
}

// TestClient_AFailedPreconditionIsAConflictAndIsNotRetried is the acceptance
// criterion of KOP-355. A 412 says the calendar changed under the engine. The
// caller must read it again and propose again, so the error is its own value
// and the client makes no second request.
func TestClient_AFailedPreconditionIsAConflictAndIsNotRetried(t *testing.T) {
	cases := []struct {
		name     string
		requests int
		call     func(c *Client) error
	}{
		{"create", 1, func(c *Client) error {
			_, err := c.CreateEvent(context.Background(), testEvent())
			return err
		}},
		{"update", 1, func(c *Client) error {
			_, err := c.UpdateEvent(context.Background(), "/calendars/zack/default/review.ics", "etag-1", testEvent())
			return err
		}},
		{"cancel", 1, func(c *Client) error {
			return c.CancelEvent(context.Background(), "/calendars/zack/default/review.ics", "etag-1")
		}},
		// A reply reads before it writes, so its conflict is the second request.
		{"reply", 2, func(c *Client) error {
			_, err := c.Reply(context.Background(), "/calendars/zack/default/review.ics", "etag-1", PartStatAccepted)
			return err
		}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, seen := newScriptedServer(t,
				scriptedResponse{status: http.StatusOK, body: recordedInvitation},
				scriptedResponse{status: http.StatusPreconditionFailed},
				scriptedResponse{status: http.StatusPreconditionFailed},
			)
			if tc.requests == 1 {
				srv, seen = newScriptedServer(t,
					scriptedResponse{status: http.StatusPreconditionFailed},
					scriptedResponse{status: http.StatusPreconditionFailed},
				)
			}

			err := tc.call(writeClient(t, srv))
			if !errors.Is(err, ErrConflict) {
				t.Fatalf("the error is %v, and a caller cannot tell a conflict from a failure", err)
			}
			if len(*seen) != tc.requests {
				t.Errorf("the client made %d requests, and the conflict allows %d", len(*seen), tc.requests)
			}
		})
	}
}

func TestClient_ReplyWritesThePartStatAndKeepsEverythingElse(t *testing.T) {
	srv, seen := newScriptedServer(t,
		scriptedResponse{status: http.StatusOK, body: recordedInvitation},
		scriptedResponse{status: http.StatusNoContent, etag: `"etag-2"`},
	)

	obj, err := writeClient(t, srv).Reply(context.Background(),
		"/calendars/zack/default/review.ics", "etag-1", PartStatAccepted)
	if err != nil {
		t.Fatalf("Reply: %v", err)
	}

	if len(*seen) != 2 {
		t.Fatalf("the client made %d requests, and a reply reads then writes", len(*seen))
	}
	if (*seen)[0].Method != http.MethodGet {
		t.Errorf("the reply read with %s", (*seen)[0].Method)
	}
	put := (*seen)[1]
	if put.Method != http.MethodPut {
		t.Errorf("the reply wrote with %s", put.Method)
	}
	if put.IfMatch != `"etag-1"` {
		t.Errorf("If-Match is %q, and the reply must carry the etag it read against", put.IfMatch)
	}

	body := unfoldedBody(put.Body)

	// Both components are answered. A series carries its overrides in one
	// resource, and an answer on the first component leaves the rest unanswered.
	if n := strings.Count(body, "PARTSTAT=ACCEPTED:mailto:zack@example.com"); n != 2 {
		t.Errorf("%d of the 2 components answered:\n%s", n, body)
	}
	if strings.Contains(body, "NEEDS-ACTION") {
		t.Errorf("the reply left a NEEDS-ACTION behind:\n%s", body)
	}

	// The properties this package does not model are the principal's data, and
	// a reply that dropped them would destroy the invitation it answered.
	for _, keep := range []string{
		"RRULE:FREQ=WEEKLY;BYDAY=MO",
		"X-EXAMPLE-ROOM:Meeting room 3",
		"BEGIN:VALARM",
		"TRIGGER:-PT10M",
		"RECURRENCE-ID:20261123T090000Z",
		"ORGANIZER:mailto:zack@example.com",
		"METHOD:REQUEST",
		"PRODID:-//Example Corp//Scheduler//EN",
	} {
		if !strings.Contains(body, keep) {
			t.Errorf("the reply dropped %q:\n%s", keep, body)
		}
	}

	// Another attendee's answer is not the engine's to change.
	if !strings.Contains(body, `ROLE=CHAIR;PARTSTAT=ACCEPTED:mailto:chair@example.com`) {
		t.Errorf("the chair's line changed:\n%s", body)
	}
	if obj.ETag != "etag-2" {
		t.Errorf("the returned etag is %q and not the one the server answered", obj.ETag)
	}
}

// TestClient_ReplyAddsThePartStatWhenTheLineCarriesNone pins the second
// component of the fixture, whose ATTENDEE line has no PARTSTAT parameter at
// all. A rewrite that only replaced an existing value would leave it unanswered.
func TestClient_ReplyAddsThePartStatWhenTheLineCarriesNone(t *testing.T) {
	srv, seen := newScriptedServer(t,
		scriptedResponse{status: http.StatusOK, body: recordedInvitation},
		scriptedResponse{status: http.StatusNoContent},
	)

	if _, err := writeClient(t, srv).Reply(context.Background(),
		"/calendars/zack/default/review.ics", "etag-1", PartStatTentative); err != nil {
		t.Fatalf("Reply: %v", err)
	}

	body := unfoldedBody((*seen)[1].Body)
	if !strings.Contains(body, "ROLE=REQ-PARTICIPANT;PARTSTAT=TENTATIVE:mailto:zack@example.com") {
		t.Errorf("the line that carried no PARTSTAT was not answered:\n%s", body)
	}
}

func TestClient_ReplyRefusesAResourceThatNamesNoSuchAttendee(t *testing.T) {
	srv, seen := newScriptedServer(t,
		scriptedResponse{status: http.StatusOK, body: recordedInvitation},
	)

	c := testClient(t, srv, func(cfg *Config) { cfg.Identity = "someone-else@example.com" })
	if _, err := c.Reply(context.Background(),
		"/calendars/zack/default/review.ics", "etag-1", PartStatAccepted); err == nil {
		t.Fatal("a reply that changed nothing reported success, and the organizer waits for an answer")
	}
	if len(*seen) != 1 {
		t.Errorf("the client made %d requests, and it must not write a document it did not change", len(*seen))
	}
}

func TestClient_ReplyRefusesAnAnswerItDoesNotKnow(t *testing.T) {
	srv, seen := newScriptedServer(t)

	if _, err := writeClient(t, srv).Reply(context.Background(),
		"/calendars/zack/default/review.ics", "etag-1", "DELEGATED"); err == nil {
		t.Fatal("an answer outside accept, decline and tentative was sent")
	}
	if len(*seen) != 0 {
		t.Errorf("the client made %d requests for an answer it rejects", len(*seen))
	}
}

func TestClient_ReplyRefusesToActWithNoIdentity(t *testing.T) {
	srv, seen := newScriptedServer(t)

	c := testClient(t, srv, nil)
	if _, err := c.Reply(context.Background(),
		"/calendars/zack/default/review.ics", "etag-1", PartStatAccepted); err == nil {
		t.Fatal("the client replied without knowing which attendee it is")
	}
	if len(*seen) != 0 {
		t.Errorf("the client made %d requests with no identity", len(*seen))
	}
}

func TestClient_ReplyAcceptsAnIdentityWrittenAsAMailtoURI(t *testing.T) {
	srv, seen := newScriptedServer(t,
		scriptedResponse{status: http.StatusOK, body: recordedInvitation},
		scriptedResponse{status: http.StatusNoContent},
	)

	// The engine's calendar settings may spell the identity either way, and a
	// reply that silently matched nothing would report success and write nothing.
	c := testClient(t, srv, func(cfg *Config) { cfg.Identity = "mailto:Zack@Example.COM" })
	if _, err := c.Reply(context.Background(),
		"/calendars/zack/default/review.ics", "etag-1", PartStatDeclined); err != nil {
		t.Fatalf("Reply: %v", err)
	}
	if !strings.Contains(unfoldedBody((*seen)[1].Body), "PARTSTAT=DECLINED") {
		t.Error("the identity written as a mailto uri matched no attendee")
	}
}

// TestOnlyTheGatedToolsCallTheWriteMethods replaces the KOP-355 guard that
// forbade every caller. KOP-358 adds the approval gate, and the gated calendar
// tools in internal/agent/tools/calendar_write.go are the one file that may call
// the write methods. Their own tests prove that no write runs without approval.
//
// Reply is still forbidden everywhere: no tool answers an invitation yet.
//
// The guard reads the tree rather than a list, so a new caller added anywhere
// else fails it and must pass the same approval gate first.
func TestOnlyTheGatedToolsCallTheWriteMethods(t *testing.T) {
	root := repoRoot(t)
	methods := []string{".CreateEvent(", ".UpdateEvent(", ".CancelEvent(", ".Reply("}
	gated := filepath.Join(root, "internal", "agent", "tools", "calendar_write.go")
	gatedMethods := []string{".CreateEvent(", ".UpdateEvent(", ".CancelEvent("}
	sawGatedCaller := false

	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case ".git", ".claude", "vendor", "testdata", "node_modules":
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") {
			return nil
		}
		if filepath.Dir(path) == filepath.Join(root, "internal", "calendar") {
			return nil
		}
		// internal/calsim's own tests are exempt. The simulator exists to be
		// driven by the engine's real client, the write client included, and a
		// fake that was never driven by it proves nothing. The guard forbids an
		// agent turn reaching a write, and a conformance test is not an agent
		// turn. Production files in that package are still read: the exemption
		// names test files only.
		if filepath.Dir(path) == filepath.Join(root, "internal", "calsim") && strings.HasSuffix(path, "_test.go") {
			return nil
		}

		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		text := string(raw)
		if !strings.Contains(text, "roboticus/internal/calendar") {
			return nil
		}
		for _, m := range methods {
			if !strings.Contains(text, m) {
				continue
			}
			if path == gated && slices.Contains(gatedMethods, m) {
				sawGatedCaller = true
				continue
			}
			rel, _ := filepath.Rel(root, path)
			t.Errorf("%s calls %s, and only the approval-gated calendar tools may write", rel, strings.Trim(m, ".("))
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walking the tree: %v", err)
	}
	// A guard that never matched the one allowed caller has stopped reading the
	// file it exempts, so a rename would silently widen the exemption.
	if !sawGatedCaller {
		t.Errorf("the gated caller %s was not found, so the exemption names a file that no longer writes", gated)
	}
}

// repoRoot walks up from the test's directory to the module root. A test that
// guessed a relative depth would pass silently once the package moved.
func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("working directory: %v", err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("no go.mod above the test, so the guard cannot read the tree")
		}
		dir = parent
	}
}
