package tools

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"roboticus/internal/calendar"
	"roboticus/internal/calendarruntime"
	"roboticus/internal/freebusy"
)

// fakeCalendar records every call, so a test can prove a refused write reached no server.
type fakeCalendar struct {
	events   []calendar.CalendarObject
	writes   []string
	writeErr error
}

func (f *fakeCalendar) ListEvents(_ context.Context, _, _ time.Time) ([]calendar.CalendarObject, error) {
	return append([]calendar.CalendarObject(nil), f.events...), nil
}

func (f *fakeCalendar) GetEvent(_ context.Context, href string) (calendar.CalendarObject, error) {
	for _, o := range f.events {
		if o.Href == href {
			return o, nil
		}
	}
	return calendar.CalendarObject{}, context.Canceled
}

func (f *fakeCalendar) CreateEvent(_ context.Context, ev calendar.Event) (calendar.CalendarObject, error) {
	f.writes = append(f.writes, "create")
	return calendar.CalendarObject{Href: "/cal/" + ev.UID + ".ics", ETag: "e1", Event: ev}, f.writeErr
}

func (f *fakeCalendar) UpdateEvent(_ context.Context, href, _ string, ev calendar.Event) (calendar.CalendarObject, error) {
	f.writes = append(f.writes, "update")
	return calendar.CalendarObject{Href: href, ETag: "e2", Event: ev}, f.writeErr
}

func (f *fakeCalendar) CancelEvent(context.Context, string, string) error {
	f.writes = append(f.writes, "cancel")
	return f.writeErr
}

func dubaiLoc(t *testing.T) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation("Asia/Dubai")
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

func calendarSettings(t *testing.T, slots int) calendarruntime.Settings {
	t.Helper()
	hours, err := freebusy.ParseWorkingHours("Mon-Fri 09:00-17:00")
	if err != nil {
		t.Fatal(err)
	}
	return calendarruntime.Settings{Location: dubaiLoc(t), Hours: hours, SlotLimit: slots}
}

func calendarTool(t *testing.T, tools []Tool, name string) Tool {
	t.Helper()
	for _, tool := range tools {
		if tool.Name() == name {
			return tool
		}
	}
	t.Fatalf("no tool %s", name)
	return nil
}

func engineEvent(t *testing.T, href string, start time.Time) calendar.CalendarObject {
	return calendar.CalendarObject{Href: href, ETag: "e1", Event: calendar.Event{
		UID: "x" + engineUIDSuffix, Start: start, End: start.Add(time.Hour), Title: "Focus",
	}}
}

var approved = &Context{ConsentConfirmed: true}

// The core rule of KOP-358 (EA-R15): no calendar write runs unless a person approved the call. The
// loop leaves ConsentConfirmed false when approvals are disabled, so this is also the
// "approvals off" path. Each write tool gets valid arguments, so only the gate can stop it.
func TestCalendarWriteTools_WriteNothingWithoutApproval(t *testing.T) {
	start := time.Date(2026, 11, 17, 10, 0, 0, 0, dubaiLoc(t))
	args := map[string]string{
		ToolCalendarCreateEvent: `{"title":"Focus","start":"2026-11-17T10:00","end":"2026-11-17T11:00"}`,
		ToolCalendarUpdateEvent: `{"href":"/cal/a.ics","etag":"e1","title":"Moved"}`,
		ToolCalendarCancelEvent: `{"href":"/cal/a.ics","etag":"e1"}`,
	}
	for _, tctx := range []*Context{nil, {}, {ConsentConfirmed: false, SessionID: "s"}} {
		for _, name := range CalendarWriteTools {
			fake := &fakeCalendar{events: []calendar.CalendarObject{engineEvent(t, "/cal/a.ics", start)}}
			tool := calendarTool(t, NewCalendarTools(fake, calendarSettings(t, 3)), name)
			res, err := tool.Execute(context.Background(), args[name], tctx)
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			if len(fake.writes) != 0 {
				t.Fatalf("%s wrote %v without approval", name, fake.writes)
			}
			if res.Outcome != OutcomeFailed {
				t.Fatalf("%s reported %v without approval, want failed", name, res.Outcome)
			}
		}
	}
}

// The daemon gates exactly CalendarWriteTools. A new tool that writes but is left off that list
// would run without approval, so the list must match the tools that declare RiskDangerous.
func TestCalendarWriteTools_MatchTheDangerousTools(t *testing.T) {
	var dangerous []string
	for _, tool := range NewCalendarTools(&fakeCalendar{}, calendarSettings(t, 3)) {
		if tool.Risk() == RiskDangerous {
			dangerous = append(dangerous, tool.Name())
		} else if tool.Risk() != RiskCaution {
			t.Errorf("%s has risk %v; read tools are RiskCaution", tool.Name(), tool.Risk())
		}
	}
	slices.Sort(dangerous)
	want := slices.Clone(CalendarWriteTools)
	slices.Sort(want)
	if !slices.Equal(dangerous, want) {
		t.Fatalf("dangerous tools %v, gated list %v", dangerous, want)
	}
}

// EA-R18: an approved slot can fill before the write runs. The create must re-check and refuse.
func TestCalendarCreate_RefusesASlotThatIsNoLongerFree(t *testing.T) {
	loc := dubaiLoc(t)
	fake := &fakeCalendar{events: []calendar.CalendarObject{{Href: "/cal/b.ics", ETag: "e", Event: calendar.Event{
		UID: "b", Start: time.Date(2026, 11, 17, 10, 30, 0, 0, loc), End: time.Date(2026, 11, 17, 11, 30, 0, 0, loc),
	}}}}
	tool := calendarTool(t, NewCalendarTools(fake, calendarSettings(t, 3)), ToolCalendarCreateEvent)
	res, err := tool.Execute(context.Background(), `{"title":"Focus","start":"2026-11-17T10:00","end":"2026-11-17T11:00"}`, approved)
	if err != nil {
		t.Fatal(err)
	}
	if len(fake.writes) != 0 || res.Outcome != OutcomeFailed || !strings.Contains(res.Output, "no longer free") {
		t.Fatalf("writes=%v outcome=%v output=%q", fake.writes, res.Outcome, res.Output)
	}

	// A cancelled event does not hold the slot.
	fake.events[0].Event.Status = calendar.StatusCancelled
	res, err = tool.Execute(context.Background(), `{"title":"Focus","start":"2026-11-17T10:00","end":"2026-11-17T11:00"}`, approved)
	if err != nil || res.Outcome != OutcomeSuccess || len(fake.writes) != 1 {
		t.Fatalf("err=%v outcome=%v writes=%v", err, res.Outcome, fake.writes)
	}
	var rec calendarWriteRecord
	if err := json.Unmarshal(res.Metadata, &rec); err != nil || rec.Action != "create" || !strings.HasSuffix(rec.UID, engineUIDSuffix) {
		t.Fatalf("write record %+v (%v): the RCA trail needs the action and the engine UID", rec, err)
	}
}

// UpdateEvent replaces the whole resource, so an event the principal wrote (with an RRULE, alarms,
// or attendees the package does not model) would lose them. The tools touch only their own events.
func TestCalendarUpdateAndCancel_RefuseEventsTheEngineDidNotCreate(t *testing.T) {
	start := time.Date(2026, 11, 17, 10, 0, 0, 0, dubaiLoc(t))
	foreign := engineEvent(t, "/cal/p.ics", start)
	foreign.Event.UID = "principal-authored"
	withGuests := engineEvent(t, "/cal/g.ics", start)
	withGuests.Event.Attendees = []calendar.Attendee{{Email: "guest@example.com"}}
	// An outside party can copy the engine suffix into an invitation's UID. The invitation still
	// carries the inviter as ORGANIZER, so the engine must not treat it as its own.
	spoofed := engineEvent(t, "/cal/s.ics", start)
	spoofed.Event.Organizer = "outsider@example.com"
	for _, obj := range []calendar.CalendarObject{foreign, withGuests, spoofed} {
		for _, name := range []string{ToolCalendarUpdateEvent, ToolCalendarCancelEvent} {
			fake := &fakeCalendar{events: []calendar.CalendarObject{obj}}
			tool := calendarTool(t, NewCalendarTools(fake, calendarSettings(t, 3)), name)
			res, err := tool.Execute(context.Background(), `{"href":"`+obj.Href+`","etag":"e1","title":"x"}`, approved)
			if err != nil || len(fake.writes) != 0 || res.Outcome != OutcomeFailed {
				t.Fatalf("%s on %s: err=%v writes=%v outcome=%v", name, obj.Href, err, fake.writes, res.Outcome)
			}
		}
	}
}

// A stale etag and a server 412 both mean the principal changed the event. The tool must not
// write over it and must tell the model to read again, never to retry.
func TestCalendarUpdate_StaleETagAndServerConflictWriteNothingAndSayReadAgain(t *testing.T) {
	start := time.Date(2026, 11, 17, 10, 0, 0, 0, dubaiLoc(t))
	fake := &fakeCalendar{events: []calendar.CalendarObject{engineEvent(t, "/cal/a.ics", start)}}
	tool := calendarTool(t, NewCalendarTools(fake, calendarSettings(t, 3)), ToolCalendarUpdateEvent)

	res, _ := tool.Execute(context.Background(), `{"href":"/cal/a.ics","etag":"old","title":"x"}`, approved)
	if len(fake.writes) != 0 || res.Outcome != OutcomeFailed || !strings.Contains(res.Output, "Read it again") {
		t.Fatalf("stale etag: writes=%v outcome=%v output=%q", fake.writes, res.Outcome, res.Output)
	}

	fake.writeErr = calendar.ErrConflict
	res, err := tool.Execute(context.Background(), `{"href":"/cal/a.ics","etag":"e1","title":"x"}`, approved)
	if err != nil || res.Outcome != OutcomeFailed || !strings.Contains(res.Output, "Do not retry") {
		t.Fatalf("412: err=%v outcome=%v output=%q", err, res.Outcome, res.Output)
	}
}

// EA-R14: the slot cap comes from config. The arguments cannot raise it, and an unset cap is a
// reported failure, not an empty result that reads as a full diary.
func TestCalendarFreeTime_CapComesFromConfig(t *testing.T) {
	args := `{"from":"2026-11-16","to":"2026-11-21","duration_minutes":30,"limit":50}`
	tool := calendarTool(t, NewCalendarTools(&fakeCalendar{}, calendarSettings(t, 2)), ToolCalendarFreeTime)
	res, err := tool.Execute(context.Background(), args, nil)
	if err != nil {
		t.Fatal(err)
	}
	var out struct {
		TimeZone string `json:"time_zone"`
		Slots    []struct{ Start string }
	}
	if err := json.Unmarshal([]byte(res.Output), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Slots) != 2 || out.TimeZone != "Asia/Dubai" || !strings.HasSuffix(out.Slots[0].Start, "+04:00") {
		t.Fatalf("got %+v; want 2 slots in the principal's zone", out)
	}

	tool = calendarTool(t, NewCalendarTools(&fakeCalendar{}, calendarSettings(t, 0)), ToolCalendarFreeTime)
	res, _ = tool.Execute(context.Background(), args, nil)
	if res.Outcome != OutcomeFailed || !strings.Contains(res.Output, "proposed_slot_count") {
		t.Fatalf("unset cap: outcome=%v output=%q", res.Outcome, res.Output)
	}
}
