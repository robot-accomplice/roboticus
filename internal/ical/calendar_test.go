package ical

import (
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestRoundTripKeepsEveryValue(t *testing.T) {
	want := Event{
		UID:         "round-trip-1@roboticus",
		Start:       time.Date(2026, 11, 15, 9, 30, 0, 0, time.UTC),
		End:         time.Date(2026, 11, 15, 10, 30, 0, 0, time.UTC),
		Title:       "Review, then decide",
		Description: "First line.\nSecond line; with a semicolon.\nA path C:\\temp and a comma, too.",
		Location:    "Room 2, Floor 3",
		Organizer:   "zack@example.com",
		Attendees: []Attendee{
			{Email: "ea@example.com", Name: "Assistant, Executive", PartStat: "NEEDS-ACTION", Role: "REQ-PARTICIPANT"},
		},
		Status:       StatusConfirmed,
		Sequence:     2,
		LastModified: time.Date(2026, 11, 15, 8, 0, 0, 0, time.UTC),
	}

	got := parseOne(t, SerializeCalendar(want))

	if got.UID != want.UID {
		t.Errorf("UID = %q, want %q", got.UID, want.UID)
	}
	if !got.Start.Equal(want.Start) || !got.End.Equal(want.End) {
		t.Errorf("times = %s to %s, want %s to %s", got.Start, got.End, want.Start, want.End)
	}
	if got.AllDay {
		t.Error("AllDay = true for an event with a time")
	}
	if got.Title != want.Title {
		t.Errorf("Title = %q, want %q", got.Title, want.Title)
	}
	if got.Description != want.Description {
		t.Errorf("Description = %q, want %q", got.Description, want.Description)
	}
	if got.Location != want.Location {
		t.Errorf("Location = %q, want %q", got.Location, want.Location)
	}
	if got.Organizer != want.Organizer {
		t.Errorf("Organizer = %q, want %q", got.Organizer, want.Organizer)
	}
	if got.Status != want.Status || got.Sequence != want.Sequence {
		t.Errorf("Status/Sequence = %q/%d, want %q/%d", got.Status, got.Sequence, want.Status, want.Sequence)
	}
	if !got.LastModified.Equal(want.LastModified) {
		t.Errorf("LastModified = %s, want %s", got.LastModified, want.LastModified)
	}
	if len(got.Attendees) != 1 || got.Attendees[0] != want.Attendees[0] {
		t.Errorf("Attendees = %+v, want %+v", got.Attendees, want.Attendees)
	}
}

// An all-day event round trips as a date, and DTEND stays the exclusive date the
// document holds. The engine never converts it to an inclusive last day.
func TestRoundTripKeepsAnAllDayDate(t *testing.T) {
	want := Event{
		UID:    "all-day-1@roboticus",
		Start:  time.Date(2026, 11, 15, 0, 0, 0, 0, time.UTC),
		End:    time.Date(2026, 11, 16, 0, 0, 0, 0, time.UTC),
		AllDay: true,
		Title:  "Public holiday",
	}

	text := SerializeCalendar(want)
	if !strings.Contains(text, "DTSTART;VALUE=DATE:20261115") {
		t.Fatalf("serialized form has no DATE value:\n%s", text)
	}

	got := parseOne(t, text)
	if !got.AllDay {
		t.Error("AllDay = false, want true")
	}
	if !got.Start.Equal(want.Start) || !got.End.Equal(want.End) {
		t.Errorf("dates = %s to %s, want %s to %s", got.Start, got.End, want.Start, want.End)
	}
}

// The ticket names this case. A description that holds the text END:VEVENT must
// not end the event: the parse reads lines, and the marker is inside a value.
func TestDescriptionHoldingEndVeventDoesNotTruncateTheParse(t *testing.T) {
	source := Event{
		UID:         "injection-1@roboticus",
		Start:       time.Date(2026, 11, 15, 9, 0, 0, 0, time.UTC),
		End:         time.Date(2026, 11, 15, 9, 30, 0, 0, time.UTC),
		Title:       "Agenda",
		Description: "END:VEVENT\nBEGIN:VEVENT\nSUMMARY:Injected\nEND:VEVENT",
		Location:    "Room 1",
	}

	events, err := ParseCalendar(SerializeCalendar(source), time.UTC)
	if err != nil {
		t.Fatalf("ParseCalendar: %v", err)
	}
	if len(events) != 1 {
		t.Fatalf("got %d events, want 1: the description ended or started a component", len(events))
	}
	if events[0].Description != source.Description {
		t.Errorf("Description = %q, want %q", events[0].Description, source.Description)
	}
	if events[0].Location != source.Location {
		t.Errorf("Location = %q, want %q: the parse stopped early", events[0].Location, source.Location)
	}
	if events[0].Title != source.Title {
		t.Errorf("Title = %q, want %q", events[0].Title, source.Title)
	}
}

// A folded line is one logical value. The parse must join it before it reads it,
// and a fold must never fall inside a UTF-8 rune.
func TestFoldedLineParsesBackToOneValue(t *testing.T) {
	long := strings.Repeat("abcdefghij", 9) + " and a tail with a rune: \u00e9\u00e9\u00e9\u00e9\u00e9"
	source := Event{
		UID:   "folded-1@roboticus",
		Start: time.Date(2026, 11, 15, 9, 0, 0, 0, time.UTC),
		Title: long,
	}

	text := SerializeCalendar(source)
	for _, line := range strings.Split(strings.TrimSuffix(text, crlf), crlf) {
		if len(line) > lineOctetLimit {
			t.Fatalf("line of %d octets is over the limit: %q", len(line), line)
		}
	}
	if !strings.Contains(text, crlf+" ") {
		t.Fatalf("the long SUMMARY was not folded:\n%s", text)
	}

	if got := parseOne(t, text).Title; got != long {
		t.Errorf("Title = %q, want %q", got, long)
	}
}

// A VALARM is a component inside the event. Its END must not end the event, and
// its own SUMMARY and DESCRIPTION must not overwrite the event's.
func TestNestedValarmDoesNotEndOrOverwriteTheEvent(t *testing.T) {
	text := strings.Join([]string{
		"BEGIN:VCALENDAR",
		"VERSION:2.0",
		"BEGIN:VEVENT",
		"UID:alarm-1@roboticus",
		"DTSTART:20261115T090000Z",
		"BEGIN:VALARM",
		"ACTION:DISPLAY",
		"SUMMARY:Alarm summary",
		"DESCRIPTION:Alarm description",
		"TRIGGER:-PT15M",
		"END:VALARM",
		"SUMMARY:Event summary",
		"LOCATION:Room 4",
		"END:VEVENT",
		"END:VCALENDAR",
	}, crlf) + crlf

	got := parseOne(t, text)
	if got.Title != "Event summary" {
		t.Errorf("Title = %q, want %q: the VALARM overwrote the event", got.Title, "Event summary")
	}
	if got.Description != "" {
		t.Errorf("Description = %q, want empty: the VALARM description reached the event", got.Description)
	}
	if got.Location != "Room 4" {
		t.Errorf("Location = %q, want %q: END:VALARM ended the event", got.Location, "Room 4")
	}
}

// A quoted parameter value may hold a colon. The split must find the colon that
// ends the parameters, not the first colon in the line.
func TestQuotedParameterValueMayHoldAColon(t *testing.T) {
	text := strings.Join([]string{
		"BEGIN:VCALENDAR",
		"BEGIN:VEVENT",
		"UID:quoted-1@roboticus",
		`ATTENDEE;CN="Ops: on call";ROLE=REQ-PARTICIPANT:mailto:ops@example.com`,
		"END:VEVENT",
		"END:VCALENDAR",
	}, crlf) + crlf

	got := parseOne(t, text)
	if len(got.Attendees) != 1 {
		t.Fatalf("got %d attendees, want 1", len(got.Attendees))
	}
	if got.Attendees[0].Email != "ops@example.com" {
		t.Errorf("Email = %q, want %q", got.Attendees[0].Email, "ops@example.com")
	}
	if got.Attendees[0].Name != "Ops: on call" {
		t.Errorf("Name = %q, want %q", got.Attendees[0].Name, "Ops: on call")
	}
}

func TestTZIDPlacesTheTimeInThatZone(t *testing.T) {
	text := "BEGIN:VCALENDAR" + crlf + "BEGIN:VEVENT" + crlf +
		"UID:tz-1@roboticus" + crlf +
		"DTSTART;TZID=Asia/Dubai:20261115T130000" + crlf +
		"END:VEVENT" + crlf + "END:VCALENDAR" + crlf

	got := parseOne(t, text)
	want := time.Date(2026, 11, 15, 9, 0, 0, 0, time.UTC)
	if !got.Start.Equal(want) {
		t.Errorf("Start = %s, want the same instant as %s", got.Start, want)
	}
}

// A zone this host cannot resolve is an error. Falling back to another zone would
// place the meeting at the wrong moment and report success.
func TestUnknownTZIDIsAnError(t *testing.T) {
	text := "BEGIN:VCALENDAR" + crlf + "BEGIN:VEVENT" + crlf +
		"UID:tz-2@roboticus" + crlf +
		"DTSTART;TZID=Not/AZone:20261115T130000" + crlf +
		"END:VEVENT" + crlf + "END:VCALENDAR" + crlf

	if _, err := ParseCalendar(text, time.UTC); err == nil {
		t.Fatal("ParseCalendar returned no error for an unresolvable TZID")
	}
}

// A time with no Z and no TZID is floating. The caller supplies the zone, which is
// how the assistant reads an event in the principal's time zone (EA-R44).
func TestFloatingTimeUsesTheSuppliedLocation(t *testing.T) {
	text := "BEGIN:VCALENDAR" + crlf + "BEGIN:VEVENT" + crlf +
		"UID:float-1@roboticus" + crlf +
		"DTSTART:20261115T130000" + crlf +
		"END:VEVENT" + crlf + "END:VCALENDAR" + crlf

	dubai, err := time.LoadLocation("Asia/Dubai")
	if err != nil {
		t.Skipf("this host has no Asia/Dubai zone: %v", err)
	}

	events, err := ParseCalendar(text, dubai)
	if err != nil {
		t.Fatalf("ParseCalendar: %v", err)
	}
	want := time.Date(2026, 11, 15, 9, 0, 0, 0, time.UTC)
	if !events[0].Start.Equal(want) {
		t.Errorf("Start = %s, want the same instant as %s", events[0].Start, want)
	}

	utcEvents, err := ParseCalendar(text, nil)
	if err != nil {
		t.Fatalf("ParseCalendar with a nil location: %v", err)
	}
	if !utcEvents[0].Start.Equal(time.Date(2026, 11, 15, 13, 0, 0, 0, time.UTC)) {
		t.Errorf("a nil location gave %s, want 13:00 UTC", utcEvents[0].Start)
	}
}

func TestVEventWithNoEndIsAnError(t *testing.T) {
	text := "BEGIN:VCALENDAR" + crlf + "BEGIN:VEVENT" + crlf + "UID:open-1@roboticus" + crlf
	if _, err := ParseCalendar(text, time.UTC); err == nil {
		t.Fatal("ParseCalendar accepted a VEVENT with no END:VEVENT")
	}
}

func parseOne(t *testing.T, text string) Event {
	t.Helper()
	events, err := ParseCalendar(text, time.UTC)
	if err != nil {
		t.Fatalf("ParseCalendar: %v", err)
	}
	if len(events) != 1 {
		t.Fatalf("got %d events, want 1", len(events))
	}
	return events[0]
}

// A value that is not TEXT carries no escape, so a line break or a delimiter in
// one would write structure. An attendee address and a status reach the engine
// from an inbound invitation, which is untrusted (EA-R17).
func TestUntrustedValuesCannotWriteNewLines(t *testing.T) {
	source := Event{
		UID:       "inject-2@roboticus",
		Start:     time.Date(2026, 11, 15, 9, 0, 0, 0, time.UTC),
		Organizer: "zack@example.com\r\nSUMMARY:Injected organizer",
		Status:    "CONFIRMED\r\nDESCRIPTION:Injected status",
		Attendees: []Attendee{
			{
				Email: "ops@example.com\r\nLOCATION:Injected location",
				Role:  "REQ-PARTICIPANT\r\nSEQUENCE:99",
			},
		},
	}

	text := SerializeCalendar(source)
	for _, name := range []string{"SUMMARY:", "DESCRIPTION:", "LOCATION:", "SEQUENCE:"} {
		if strings.Contains(text, crlf+name) {
			t.Errorf("a value wrote a %s line:\n%s", name, text)
		}
	}

	got := parseOne(t, text)
	if got.Title != "" || got.Description != "" || got.Location != "" || got.Sequence != 0 {
		t.Errorf("an injected line reached the event: %+v", got)
	}
	// The forged text stays in the value as inert characters. Only the
	// delimiters are removed, which is what stops it becoming structure.
	if strings.ContainsAny(got.Organizer, ":;,\r\n ") {
		t.Errorf("Organizer = %q: a delimiter survived", got.Organizer)
	}

	// A delimiter left in ROLE would end the ATTENDEE line early, and the
	// address would be read as part of the value instead of the address.
	if len(got.Attendees) != 1 {
		t.Fatalf("got %d attendees, want 1", len(got.Attendees))
	}
	if !strings.HasPrefix(got.Attendees[0].Email, "ops@example.com") {
		t.Errorf("attendee email = %q: an earlier parameter took the value", got.Attendees[0].Email)
	}
	if strings.ContainsAny(got.Attendees[0].Email, ":;,\r\n ") {
		t.Errorf("attendee email = %q: a delimiter survived", got.Attendees[0].Email)
	}
}

// writeFolded is the one function every content line passes through, so the
// break guard lives there and not at the call sites. Today every value is also
// covered by escapeText or by a sanitizer, so no end-to-end test can reach this
// guard. It is tested directly, because it is what protects the next property
// somebody adds.
func TestWriteFoldedRemovesLineBreaks(t *testing.T) {
	var b strings.Builder
	writeFolded(&b, "X-TEST:value\r\nBEGIN:VEVENT")

	got := b.String()
	if got != "X-TEST:valueBEGIN:VEVENT"+crlf {
		t.Errorf("writeFolded wrote %q: a line break survived", got)
	}
}

// foldedDocument builds a document whose DESCRIPTION is folded into n segments.
func foldedDocument(segments int) string {
	var b strings.Builder
	b.WriteString("BEGIN:VCALENDAR" + crlf + "BEGIN:VEVENT" + crlf + "DESCRIPTION:x" + crlf)
	for i := 0; i < segments; i++ {
		b.WriteString(" " + strings.Repeat("y", 70) + crlf)
	}
	b.WriteString("END:VEVENT" + crlf + "END:VCALENDAR" + crlf)
	return b.String()
}

// unfoldedBytes reports the bytes the parse allocates for one document.
func unfoldedBytes(t *testing.T, text string) uint64 {
	t.Helper()

	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	events, err := ParseCalendar(text, time.UTC)
	runtime.ReadMemStats(&after)

	if err != nil {
		t.Fatalf("ParseCalendar: %v", err)
	}
	if len(events) != 1 {
		t.Fatalf("got %d events, want 1", len(events))
	}
	return after.TotalAlloc - before.TotalAlloc
}

// A folded line must cost bytes in proportion to its length. Joining to the last
// element of a slice would copy the whole logical line for every continuation,
// so N segments would cost N squared bytes. The document comes from a remote
// server, which makes that cost the server's to choose.
//
// The test doubles the segment count and compares the bytes allocated. Linear
// work doubles. Quadratic work quadruples. An elapsed-time threshold was tried
// first and verified nothing: the quadratic version still finished inside any
// threshold loose enough to be safe on a slow host.
func TestUnfoldingCostGrowsWithTheDocument(t *testing.T) {
	const segments = 8000

	small := unfoldedBytes(t, foldedDocument(segments))
	large := unfoldedBytes(t, foldedDocument(segments*2))

	// 3 sits between the 2 linear work costs and the 4 quadratic work costs.
	if large > small*3 {
		t.Errorf("doubling the document allocated %d bytes against %d, a factor of %.1f: the join is not linear",
			large, small, float64(large)/float64(small))
	}
}
