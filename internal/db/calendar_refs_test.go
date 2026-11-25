package db

import (
	"context"
	"testing"
	"time"
)

// The calendar reference store (KOP-356) has three acceptance criteria, and each one is a property
// the executive assistant depends on:
//
//  1. a write and a read-back return the same fields, because EA-R54 asks the ledger to say which
//     event an action produced, and a field that does not survive storage cannot answer that;
//  2. a reference written under one principal scope is not returned under another, because the
//     scope IS the privacy boundary (E9);
//  3. the retention job deletes a reference older than the configured day count (EA-R85, KOP-287).

func testRef(scopeID string) CalendarRef {
	return CalendarRef{
		ScopeKind:           "principal",
		ScopeID:             scopeID,
		Calendar:            "work",
		ProviderEventID:     "evt-1",
		Start:               time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC),
		End:                 time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC),
		Title:               "Quarterly review",
		Attendees:           []string{"zack@kustum.ae", "ops@example.com"},
		Status:              "confirmed",
		InvitationMessageID: "<invite-1@example.com>",
	}
}

func assertSameRef(t *testing.T, got, want CalendarRef) {
	t.Helper()
	if got.ScopeKind != want.ScopeKind || got.ScopeID != want.ScopeID {
		t.Errorf("scope: got %q/%q, want %q/%q", got.ScopeKind, got.ScopeID, want.ScopeKind, want.ScopeID)
	}
	if got.Calendar != want.Calendar || got.ProviderEventID != want.ProviderEventID {
		t.Errorf("identity: got %q/%q, want %q/%q", got.Calendar, got.ProviderEventID, want.Calendar, want.ProviderEventID)
	}
	if !got.Start.Equal(want.Start) {
		t.Errorf("start: got %v, want %v", got.Start, want.Start)
	}
	if !got.End.Equal(want.End) {
		t.Errorf("end: got %v, want %v", got.End, want.End)
	}
	if got.Title != want.Title {
		t.Errorf("title: got %q, want %q", got.Title, want.Title)
	}
	if got.Status != want.Status {
		t.Errorf("status: got %q, want %q", got.Status, want.Status)
	}
	if got.InvitationMessageID != want.InvitationMessageID {
		t.Errorf("invitation message id: got %q, want %q", got.InvitationMessageID, want.InvitationMessageID)
	}
	if len(got.Attendees) != len(want.Attendees) {
		t.Fatalf("attendees: got %v, want %v", got.Attendees, want.Attendees)
	}
	for i := range want.Attendees {
		if got.Attendees[i] != want.Attendees[i] {
			t.Errorf("attendee %d: got %q, want %q", i, got.Attendees[i], want.Attendees[i])
		}
	}
}

// TestCalendarRefs_RoundTripReturnsEveryField is acceptance criterion 1. A dropped or mangled field
// is invisible at the call site -- the read succeeds and returns a reference that is quietly wrong --
// so every field is compared and not just the key.
func TestCalendarRefs_RoundTripReturnsEveryField(t *testing.T) {
	store := openTestStore(t)
	refs := NewCalendarRefs(store)
	ctx := context.Background()

	want := testRef("zack")
	if err := refs.Put(ctx, want); err != nil {
		t.Fatal(err)
	}

	got, found, err := refs.Get(ctx, want.ScopeKind, want.ScopeID, want.Calendar, want.ProviderEventID)
	if err != nil {
		t.Fatal(err)
	}
	if !found {
		t.Fatal("the reference just written was not found")
	}
	assertSameRef(t, got, want)
}

// TestCalendarRefs_EmptyAttendeesStoreAsAnEmptyList pins the encoding of a reference with no
// attendees. A nil slice encodes as JSON 'null', which disagrees with the column's own '[]'
// default and makes json_each() over the column fail rather than return no rows. The Go read path
// cannot see the difference, so only the stored text answers it.
func TestCalendarRefs_EmptyAttendeesStoreAsAnEmptyList(t *testing.T) {
	store := openTestStore(t)
	refs := NewCalendarRefs(store)
	ctx := context.Background()

	ref := testRef("zack")
	ref.Attendees = nil
	if err := refs.Put(ctx, ref); err != nil {
		t.Fatal(err)
	}

	var stored string
	if err := store.QueryRowContext(ctx,
		`SELECT attendees FROM calendar_refs WHERE scope_id = ? AND provider_event_id = ?`,
		ref.ScopeID, ref.ProviderEventID).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if stored != "[]" {
		t.Errorf("attendees stored as %q, want %q", stored, "[]")
	}

	var count int
	if err := store.QueryRowContext(ctx,
		`SELECT count(*) FROM calendar_refs, json_each(calendar_refs.attendees) WHERE scope_id = ?`,
		ref.ScopeID).Scan(&count); err != nil {
		t.Fatalf("json_each over the stored attendees failed: %v", err)
	}
	if count != 0 {
		t.Errorf("json_each returned %d attendees, want 0", count)
	}
}

// TestCalendarRefs_PutUpdatesTheSameEvent pins the upsert. A provider sends the same event again
// whenever it changes, and a second ROW would leave two reads disagreeing about the meeting time
// with nothing to say which is current.
func TestCalendarRefs_PutUpdatesTheSameEvent(t *testing.T) {
	store := openTestStore(t)
	refs := NewCalendarRefs(store)
	ctx := context.Background()

	first := testRef("zack")
	if err := refs.Put(ctx, first); err != nil {
		t.Fatal(err)
	}
	moved := first
	moved.Start = first.Start.Add(time.Hour)
	moved.End = first.End.Add(time.Hour)
	moved.Status = "cancelled"
	if err := refs.Put(ctx, moved); err != nil {
		t.Fatal(err)
	}

	list, err := refs.List(ctx, "principal", "zack")
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 {
		t.Fatalf("a second write of the same event made %d rows, want 1", len(list))
	}
	assertSameRef(t, list[0], moved)
}

// TestCalendarRefs_ScopeIsolatesReferences is acceptance criterion 2. Knowing a provider event id
// must not be enough to read it: the scope is part of the key, so a read under the wrong principal
// matches nothing rather than filtering afterwards.
func TestCalendarRefs_ScopeIsolatesReferences(t *testing.T) {
	store := openTestStore(t)
	refs := NewCalendarRefs(store)
	ctx := context.Background()

	mine := testRef("zack")
	if err := refs.Put(ctx, mine); err != nil {
		t.Fatal(err)
	}

	_, found, err := refs.Get(ctx, "principal", "someone-else", mine.Calendar, mine.ProviderEventID)
	if err != nil {
		t.Fatal(err)
	}
	if found {
		t.Error("another principal read a reference it does not own")
	}

	// A different scope KIND with the same id is a different scope too. The engine attaches no
	// meaning to a kind, so it cannot treat two kinds as interchangeable.
	_, found, err = refs.Get(ctx, "team", "zack", mine.Calendar, mine.ProviderEventID)
	if err != nil {
		t.Fatal(err)
	}
	if found {
		t.Error("a different scope kind read a reference it does not own")
	}

	list, err := refs.List(ctx, "principal", "someone-else")
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 0 {
		t.Errorf("List returned %d references under another principal, want 0", len(list))
	}
}

// TestCalendarRefs_PutRejectsAnUnscopedReference pins the guard that makes criterion 2 reachable.
// A reference with no scope would belong to no principal, and the privacy boundary is only a
// boundary if an unscoped row cannot exist.
func TestCalendarRefs_PutRejectsAnUnscopedReference(t *testing.T) {
	store := openTestStore(t)
	refs := NewCalendarRefs(store)
	ctx := context.Background()

	for _, bad := range []struct {
		name string
		ref  CalendarRef
	}{
		{"no scope kind", CalendarRef{ScopeID: "zack", Calendar: "work", ProviderEventID: "e"}},
		{"no scope id", CalendarRef{ScopeKind: "principal", Calendar: "work", ProviderEventID: "e"}},
		{"no calendar", CalendarRef{ScopeKind: "principal", ScopeID: "zack", ProviderEventID: "e"}},
		{"no event id", CalendarRef{ScopeKind: "principal", ScopeID: "zack", Calendar: "work"}},
	} {
		if err := refs.Put(ctx, bad.ref); err == nil {
			t.Errorf("%s: Put accepted a reference it must reject", bad.name)
		}
	}
}

// TestCalendarRefs_RetentionPrunesOnTheEventEnd is acceptance criterion 3, and it pins the column
// the cutoff reads. Every row here is CREATED now, so a prune keyed on created_at deletes nothing
// and the long-past meeting survives. Only a prune keyed on ends_at passes.
func TestCalendarRefs_RetentionPrunesOnTheEventEnd(t *testing.T) {
	store := openTestStore(t)
	refs := NewCalendarRefs(store)
	ctx := context.Background()
	now := time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC)

	put := func(id string, start, end time.Time) {
		t.Helper()
		ref := testRef("zack")
		ref.ProviderEventID = id
		ref.Start, ref.End = start, end
		if err := refs.Put(ctx, ref); err != nil {
			t.Fatal(err)
		}
	}
	// Ended 200 days ago: past any configured window, nothing reads it.
	put("old", now.AddDate(0, 0, -200), now.AddDate(0, 0, -200).Add(time.Hour))
	// Ended 10 days ago: still inside the window, still explains a recent action.
	put("recent", now.AddDate(0, 0, -10), now.AddDate(0, 0, -10).Add(time.Hour))
	// Starts in two months. Its row was written today, so a created_at prune would be WRONG here:
	// this is the live record for a meeting that has not happened.
	put("future", now.AddDate(0, 2, 0), now.AddDate(0, 2, 0).Add(time.Hour))
	// Time unknown. ends_at is NULL, and "NULL < cutoff" is never true, so it is retained rather
	// than destroyed on no evidence.
	put("undated", time.Time{}, time.Time{})

	removed, err := store.repairAgedCalendarRefs(ctx, 90, now)
	if err != nil {
		t.Fatal(err)
	}
	if removed != 1 {
		t.Errorf("the prune removed %d references, want 1", removed)
	}

	list, err := refs.List(ctx, "principal", "zack")
	if err != nil {
		t.Fatal(err)
	}
	kept := map[string]bool{}
	for _, r := range list {
		kept[r.ProviderEventID] = true
	}
	if kept["old"] {
		t.Error("a meeting that ended 200 days ago was kept past the 90 day window")
	}
	for _, id := range []string{"recent", "future", "undated"} {
		if !kept[id] {
			t.Errorf("the %q reference was deleted; only references whose event is long over may be pruned", id)
		}
	}
}

// TestCalendarRefs_RetentionFloorIsHonoured pins calendarRefRetentionMinDays. A short or
// misconfigured retention must not erase last week's meetings: the assistant still has to answer
// "which event did I create for that proposal" over the recent past.
func TestCalendarRefs_RetentionFloorIsHonoured(t *testing.T) {
	store := openTestStore(t)
	refs := NewCalendarRefs(store)
	ctx := context.Background()
	now := time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC)

	ref := testRef("zack")
	// Ended 10 days ago: inside the 30 day floor, outside a 1 day retention.
	ref.Start = now.AddDate(0, 0, -10)
	ref.End = ref.Start.Add(time.Hour)
	if err := refs.Put(ctx, ref); err != nil {
		t.Fatal(err)
	}

	removed, err := store.repairAgedCalendarRefs(ctx, 1, now)
	if err != nil {
		t.Fatal(err)
	}
	if removed != 0 {
		t.Fatalf("a 1 day retention deleted %d references inside the %d day floor", removed, calendarRefRetentionMinDays)
	}

	// The floor is a floor and not a fixed retention: a window LONGER than the floor still applies.
	if removed, err = store.repairAgedCalendarRefs(ctx, 365, now); err != nil {
		t.Fatal(err)
	}
	if removed != 0 {
		t.Errorf("a 365 day retention deleted a reference 10 days old")
	}
}

// TestNewCalendarRefs_NilStore pins the deliberate nil return. A store wrapping a nil *Store would
// panic on first use; returning nil makes the caller wire nothing instead.
func TestNewCalendarRefs_NilStore(t *testing.T) {
	if NewCalendarRefs(nil) != nil {
		t.Error("NewCalendarRefs(nil) returned a store")
	}
}
