package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"roboticus/internal/calendar"
)

// engineUIDSuffix marks an event the engine created. calendar.Client.UpdateEvent replaces the whole
// resource and loses every property the package does not model (RRULE, overrides, alarms), so the
// update and cancel tools act only on events that carry this suffix and hold no organizer and no
// attendees. The suffix is a marker, not proof: anyone with write access to the calendar can set
// it. An invitation from an outside party always carries an ORGANIZER, so that check refuses it.
const engineUIDSuffix = "@engine.roboticus"

func isEngineCreated(ev calendar.Event) bool { return strings.HasSuffix(ev.UID, engineUIDSuffix) }

// calendarWriteApproved is the approval gate check (EA-R15). The agent loop sets ConsentConfirmed
// only when approvals are enabled and a human cleared THIS call. With approvals disabled the loop
// warn-and-proceeds, so a write tool that ran on that path would write with no human decision. The
// tools refuse instead: fail closed.
func calendarWriteApproved(tctx *Context) bool { return tctx != nil && tctx.ConsentConfirmed }

const calendarNotApproved = "This calendar write was not approved by a person, so nothing was written. Calendar writes run only through the approval gate."

// calendarConflictMessage answers a 412 from the server. The calendar changed after the read; a
// retry would overwrite the principal's own change, so the model must read again and re-propose.
func calendarConflictMessage(href string) string {
	return fmt.Sprintf("The event %s changed since it was read, so nothing was written. Read it again with calendar_read_event and propose the change again. Do not retry the same write.", href)
}

// calendarWriteRecord is the tool_calls-ledger record of a write: the RCA needs the href and both
// etags to tie the write to the server state before and after it.
type calendarWriteRecord struct {
	Action     string `json:"action"`
	Href       string `json:"href"`
	UID        string `json:"uid,omitempty"`
	ETagBefore string `json:"etag_before,omitempty"`
	ETagAfter  string `json:"etag_after,omitempty"`
	Start      string `json:"start,omitempty"`
	End        string `json:"end,omitempty"`
}

func (d *calendarDeps) written(summary string, rec calendarWriteRecord) (*Result, error) {
	meta, err := json.Marshal(rec)
	if err != nil {
		return nil, fmt.Errorf("encode calendar write record: %w", err)
	}
	return &Result{Output: summary, Metadata: meta, Source: "builtin", Outcome: OutcomeSuccess}, nil
}

// refuseIfBusy re-checks the slot just before an approved write (EA-R18). The approval was for a
// slot that was free when proposed; if it is taken now, the write would double-book.
func (d *calendarDeps) refuseIfBusy(ctx context.Context, start, end time.Time, ignoreHref string) (*Result, error) {
	clash, err := d.overlapping(ctx, start, end, ignoreHref)
	if err != nil {
		return nil, fmt.Errorf("re-check the slot: %w", err)
	}
	if len(clash) == 0 {
		return nil, nil
	}
	views := make([]calendarEventView, 0, len(clash))
	for _, obj := range clash {
		views = append(views, d.view(obj))
	}
	raw, _ := json.Marshal(views)
	return calendarFailed("The slot is no longer free, so nothing was written. Conflicting events: %s", raw)
}

func (d *calendarDeps) readOwned(ctx context.Context, href, etag string) (calendar.CalendarObject, *Result, error) {
	if strings.TrimSpace(href) == "" || strings.TrimSpace(etag) == "" {
		r, err := calendarFailed("href and etag are required: read the event first")
		return calendar.CalendarObject{}, r, err
	}
	obj, err := d.client.GetEvent(ctx, href)
	if err != nil {
		return calendar.CalendarObject{}, nil, fmt.Errorf("read calendar event: %w", err)
	}
	if obj.ETag != etag {
		r, err := calendarFailed("%s", calendarConflictMessage(href))
		return calendar.CalendarObject{}, r, err
	}
	if !isEngineCreated(obj.Event) || obj.Event.Organizer != "" || len(obj.Event.Attendees) > 0 {
		r, err := calendarFailed("The event %s was not created by the engine, or has an organizer or attendees. The engine changes only its own events with no organizer and no attendees; ask the principal to change this one.", href)
		return calendar.CalendarObject{}, r, err
	}
	return obj, nil, nil
}

func calendarWriteError(err error, href string) (*Result, error) {
	if errors.Is(err, calendar.ErrConflict) {
		return calendarFailed("%s", calendarConflictMessage(href))
	}
	return nil, fmt.Errorf("calendar write: %w", err)
}

// CalendarCreateEventTool creates an event with no attendees. It is RiskDangerous and gated.
type CalendarCreateEventTool struct{ d *calendarDeps }

func (t *CalendarCreateEventTool) Name() string { return ToolCalendarCreateEvent }
func (t *CalendarCreateEventTool) Description() string {
	return "Create an event on the principal's calendar. Needs approval by a person. The slot is checked again before the write, and the write is refused if the slot is no longer free. The event has no attendees and sends no invitations."
}
func (t *CalendarCreateEventTool) Risk() RiskLevel { return RiskDangerous }
func (t *CalendarCreateEventTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"title":{"type":"string"},"start":{"type":"string","description":"RFC 3339, or YYYY-MM-DDTHH:MM in the principal's zone"},"end":{"type":"string","description":"Exclusive end, same format"},"description":{"type":"string"},"location":{"type":"string"}},"required":["title","start","end"]}`)
}

func (t *CalendarCreateEventTool) Execute(ctx context.Context, params string, tctx *Context) (*Result, error) {
	if !calendarWriteApproved(tctx) {
		return calendarFailed(calendarNotApproved)
	}
	var args struct {
		Title       string `json:"title"`
		Start       string `json:"start"`
		End         string `json:"end"`
		Description string `json:"description"`
		Location    string `json:"location"`
	}
	if err := decodeCalendarParams(params, &args); err != nil {
		return nil, err
	}
	if strings.TrimSpace(args.Title) == "" {
		return calendarFailed("title is required")
	}
	start, end, err := t.d.parseRange(args.Start, args.End)
	if err != nil {
		return calendarFailed("%v", err)
	}
	if r, err := t.d.refuseIfBusy(ctx, start, end, ""); r != nil || err != nil {
		return r, err
	}
	ev := calendar.Event{
		UID: uuid.NewString() + engineUIDSuffix, Start: start, End: end,
		Title: args.Title, Description: args.Description, Location: args.Location,
		Status: calendar.StatusConfirmed, LastModified: t.d.now().UTC(),
	}
	obj, err := t.d.client.CreateEvent(ctx, ev)
	if err != nil {
		return calendarWriteError(err, "(new)")
	}
	return t.d.written(fmt.Sprintf("Created %q from %s to %s (href %s, etag %s).", ev.Title,
		start.Format(time.RFC3339), end.Format(time.RFC3339), obj.Href, obj.ETag),
		calendarWriteRecord{Action: "create", Href: obj.Href, UID: ev.UID, ETagAfter: obj.ETag,
			Start: start.Format(time.RFC3339), End: end.Format(time.RFC3339)})
}

// CalendarUpdateEventTool changes an engine-created event under If-Match. It is gated.
type CalendarUpdateEventTool struct{ d *calendarDeps }

func (t *CalendarUpdateEventTool) Name() string { return ToolCalendarUpdateEvent }
func (t *CalendarUpdateEventTool) Description() string {
	return "Change an event the engine created. Needs approval by a person and the etag from your last read; if the event changed since then, nothing is written. Omitted fields keep their values. A new time is checked again before the write."
}
func (t *CalendarUpdateEventTool) Risk() RiskLevel { return RiskDangerous }
func (t *CalendarUpdateEventTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"href":{"type":"string"},"etag":{"type":"string"},"title":{"type":"string"},"start":{"type":"string"},"end":{"type":"string"},"description":{"type":"string"},"location":{"type":"string"}},"required":["href","etag"]}`)
}

func (t *CalendarUpdateEventTool) Execute(ctx context.Context, params string, tctx *Context) (*Result, error) {
	if !calendarWriteApproved(tctx) {
		return calendarFailed(calendarNotApproved)
	}
	var args struct {
		Href        string  `json:"href"`
		ETag        string  `json:"etag"`
		Title       *string `json:"title"`
		Start       *string `json:"start"`
		End         *string `json:"end"`
		Description *string `json:"description"`
		Location    *string `json:"location"`
	}
	if err := decodeCalendarParams(params, &args); err != nil {
		return nil, err
	}
	obj, refused, err := t.d.readOwned(ctx, args.Href, args.ETag)
	if refused != nil || err != nil {
		return refused, err
	}
	ev := obj.Event
	if args.Title != nil {
		ev.Title = *args.Title
	}
	if args.Description != nil {
		ev.Description = *args.Description
	}
	if args.Location != nil {
		ev.Location = *args.Location
	}
	if args.Start != nil || args.End != nil {
		from, to := ev.Start.Format(time.RFC3339), ev.End.Format(time.RFC3339)
		if args.Start != nil {
			from = *args.Start
		}
		if args.End != nil {
			to = *args.End
		}
		start, end, err := t.d.parseRange(from, to)
		if err != nil {
			return calendarFailed("%v", err)
		}
		if r, err := t.d.refuseIfBusy(ctx, start, end, obj.Href); r != nil || err != nil {
			return r, err
		}
		ev.Start, ev.End = start, end
	}
	ev.Sequence++
	ev.LastModified = t.d.now().UTC()
	updated, err := t.d.client.UpdateEvent(ctx, obj.Href, args.ETag, ev)
	if err != nil {
		return calendarWriteError(err, obj.Href)
	}
	return t.d.written(fmt.Sprintf("Updated %s (new etag %s).", obj.Href, updated.ETag),
		calendarWriteRecord{Action: "update", Href: obj.Href, UID: ev.UID, ETagBefore: args.ETag, ETagAfter: updated.ETag,
			Start: ev.Start.In(t.d.loc()).Format(time.RFC3339), End: ev.End.In(t.d.loc()).Format(time.RFC3339)})
}

// CalendarCancelEventTool deletes an engine-created event under If-Match. It is gated.
type CalendarCancelEventTool struct{ d *calendarDeps }

func (t *CalendarCancelEventTool) Name() string { return ToolCalendarCancelEvent }
func (t *CalendarCancelEventTool) Description() string {
	return "Cancel (delete) an event the engine created. Needs approval by a person and the etag from your last read; if the event changed since then, nothing is deleted."
}
func (t *CalendarCancelEventTool) Risk() RiskLevel { return RiskDangerous }
func (t *CalendarCancelEventTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"href":{"type":"string"},"etag":{"type":"string"}},"required":["href","etag"]}`)
}

func (t *CalendarCancelEventTool) Execute(ctx context.Context, params string, tctx *Context) (*Result, error) {
	if !calendarWriteApproved(tctx) {
		return calendarFailed(calendarNotApproved)
	}
	var args struct{ Href, ETag string }
	if err := decodeCalendarParams(params, &args); err != nil {
		return nil, err
	}
	obj, refused, err := t.d.readOwned(ctx, args.Href, args.ETag)
	if refused != nil || err != nil {
		return refused, err
	}
	if err := t.d.client.CancelEvent(ctx, obj.Href, args.ETag); err != nil {
		return calendarWriteError(err, obj.Href)
	}
	return t.d.written(fmt.Sprintf("Cancelled %s.", obj.Href),
		calendarWriteRecord{Action: "cancel", Href: obj.Href, UID: obj.Event.UID, ETagBefore: args.ETag})
}
