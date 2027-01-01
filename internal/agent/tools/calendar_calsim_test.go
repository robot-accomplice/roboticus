package tools

import (
	"context"
	"encoding/json"
	"net/url"
	"path"
	"strings"
	"testing"
	"time"

	"roboticus/internal/calendar"
	"roboticus/internal/calsim"
)

const calsimCollection = "/calendars/zack/default/"

// calsimTools runs the calendar tools against the CalDAV simulator over real HTTP, so the
// conditional headers, the REPORT range query and the etags are the ones a server sees.
func calsimTools(t *testing.T) (*calsim.Store, []Tool) {
	t.Helper()
	store := calsim.NewStore(calsimCollection)
	srv, err := calsim.ListenHTTP(store, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	loc := dubaiLoc(t)
	client, err := calendar.NewClient(calendar.Config{CalendarURL: srv.CalendarURL(), Identity: "zack@example.com", Floating: loc})
	if err != nil {
		t.Fatal(err)
	}
	return store, NewCalendarTools(client, calendarSettings(t, 3))
}

func seedPrincipalEvent(t *testing.T, store *calsim.Store, uid string, start time.Time) {
	t.Helper()
	data := calendar.SerializeCalendar(calendar.Event{UID: uid, Title: "Board", Start: start, End: start.Add(time.Hour), Status: calendar.StatusConfirmed})
	if _, err := store.Put(uid+".ics", data, calsim.Precondition{IfNoneMatchAny: true}); err != nil {
		t.Fatal(err)
	}
}

func run(t *testing.T, tools []Tool, name, args string, tctx *Context) *Result {
	t.Helper()
	res, err := calendarTool(t, tools, name).Execute(context.Background(), args, tctx)
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return res
}

// The full approved life of an engine event on a CalDAV server: free time avoids the principal's
// meeting, create lands, a stale etag is refused without a write, update and cancel use the
// current etag, and the principal's own event is never touched.
func TestCalendarTools_AgainstTheSimulator(t *testing.T) {
	store, tools := calsimTools(t)
	loc := dubaiLoc(t)
	seedPrincipalEvent(t, store, "board", time.Date(2026, 11, 17, 9, 0, 0, 0, loc))

	// Free time on Tuesday starts after the 09:00-10:00 board meeting.
	res := run(t, tools, ToolCalendarFreeTime, `{"from":"2026-11-17","to":"2026-11-18","duration_minutes":60}`, nil)
	var free struct{ Slots []struct{ Start string } }
	if err := json.Unmarshal([]byte(res.Output), &free); err != nil || len(free.Slots) == 0 {
		t.Fatalf("free time: %v %q", err, res.Output)
	}
	if free.Slots[0].Start != "2026-11-17T10:00:00+04:00" {
		t.Fatalf("first free slot %s; the board meeting holds 09:00-10:00", free.Slots[0].Start)
	}

	// Without approval nothing reaches the server.
	before := len(store.List())
	res = run(t, tools, ToolCalendarCreateEvent, `{"title":"Focus","start":"2026-11-17T10:00","end":"2026-11-17T11:00"}`, nil)
	if res.Outcome != OutcomeFailed || len(store.List()) != before {
		t.Fatalf("unapproved create: outcome=%v store=%d", res.Outcome, len(store.List()))
	}

	// A create over the board meeting is refused (EA-R18).
	res = run(t, tools, ToolCalendarCreateEvent, `{"title":"Focus","start":"2026-11-17T09:30","end":"2026-11-17T10:30"}`, approved)
	if res.Outcome != OutcomeFailed || len(store.List()) != before {
		t.Fatalf("double-booking create: outcome=%v output=%q", res.Outcome, res.Output)
	}

	res = run(t, tools, ToolCalendarCreateEvent, `{"title":"Focus","start":"2026-11-17T10:00","end":"2026-11-17T11:00"}`, approved)
	if res.Outcome != OutcomeSuccess {
		t.Fatalf("create: %q", res.Output)
	}
	var created calendarWriteRecord
	if err := json.Unmarshal(res.Metadata, &created); err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(created.Href)
	if err != nil {
		t.Fatal(err)
	}
	name := path.Base(u.Path) // the store keys a resource by its member name
	held, ok := store.Get(name)
	if !ok || held.ETag != created.ETagAfter {
		t.Fatalf("store holds %+v, the tool reported %+v", held, created)
	}

	// The read reports the engine event in the principal's zone with its etag.
	res = run(t, tools, ToolCalendarReadEvent, `{"href":"`+created.Href+`"}`, nil)
	if !strings.Contains(res.Output, `"engine_created":true`) || !strings.Contains(res.Output, "2026-11-17T10:00:00+04:00") {
		t.Fatalf("read: %q", res.Output)
	}

	// A stale etag writes nothing.
	res = run(t, tools, ToolCalendarUpdateEvent, `{"href":"`+created.Href+`","etag":"stale","title":"Moved"}`, approved)
	if after, _ := store.Get(name); res.Outcome != OutcomeFailed || after.ETag != held.ETag {
		t.Fatalf("stale update: outcome=%v etag %s -> %s", res.Outcome, held.ETag, after.ETag)
	}

	res = run(t, tools, ToolCalendarUpdateEvent, `{"href":"`+created.Href+`","etag":"`+held.ETag+`","start":"2026-11-17T14:00","end":"2026-11-17T15:00"}`, approved)
	if res.Outcome != OutcomeSuccess {
		t.Fatalf("update: %q", res.Output)
	}
	updated, _ := store.Get(name)
	if updated.ETag == held.ETag || !strings.Contains(updated.Data, "SEQUENCE:1") {
		t.Fatalf("update did not land: %+v", updated)
	}

	// The principal's event cannot be changed or cancelled by the engine.
	board, _ := store.Get("board.ics")
	boardHref := calsimCollection + board.Href
	res = run(t, tools, ToolCalendarCancelEvent, `{"href":"`+boardHref+`","etag":"`+board.ETag+`"}`, approved)
	if _, still := store.Get(board.Href); res.Outcome != OutcomeFailed || !still {
		t.Fatalf("cancel of the principal's event: outcome=%v still=%v", res.Outcome, still)
	}

	// Cancel with the old etag is refused; with the current one it deletes.
	res = run(t, tools, ToolCalendarCancelEvent, `{"href":"`+created.Href+`","etag":"`+held.ETag+`"}`, approved)
	if _, still := store.Get(name); res.Outcome != OutcomeFailed || !still {
		t.Fatalf("stale cancel: outcome=%v still=%v", res.Outcome, still)
	}
	res = run(t, tools, ToolCalendarCancelEvent, `{"href":"`+created.Href+`","etag":"`+updated.ETag+`"}`, approved)
	if _, still := store.Get(name); res.Outcome != OutcomeSuccess || still {
		t.Fatalf("cancel: outcome=%v still=%v output=%q", res.Outcome, still, res.Output)
	}

	// The list shows only the board meeting again.
	res = run(t, tools, ToolCalendarListEvents, `{"from":"2026-11-16","to":"2026-11-21"}`, nil)
	var list struct{ Events []json.RawMessage }
	if err := json.Unmarshal([]byte(res.Output), &list); err != nil || len(list.Events) != 1 {
		t.Fatalf("list: %v %q", err, res.Output)
	}
}
