package calsim

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const twoEventFixture = `
[[event]]
uid = "standup"
summary = "Daily standup"
start = 2026-03-02T09:00:00Z
end = 2026-03-02T09:15:00Z
organizer = "zack@example.com"
attendees = ["zack@example.com", "ops@example.com"]

[[event]]
href = "review.ics"
uid = "design-review"
summary = "Design review"
start = 2026-03-03T14:00:00Z
end = 2026-03-03T15:00:00Z
`

func fixtureFile(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "calendar.toml")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("writing the fixture: %v", err)
	}
	return path
}

// TestLoadFixtureSeedsTheStore pins the first "done when": a test seeds the
// store from a fixture and reads the events back.
//
// The resources are read back as iCalendar, because that is what the transport
// in KOP-362 sends. A store that held parsed events would make the handler
// serialize on every read, and the fixture would never prove the document the
// engine's own parser must accept.
func TestLoadFixtureSeedsTheStore(t *testing.T) {
	store, err := LoadFixture(fixtureFile(t, twoEventFixture), "/calendars/zack/default/")
	if err != nil {
		t.Fatalf("loading the fixture: %v", err)
	}

	resources := store.List()
	if len(resources) != 2 {
		t.Fatalf("the store holds %d resources, want 2", len(resources))
	}

	// The href defaults from the uid, and an explicit href is kept.
	if got := resources[0].Href; got != "standup.ics" {
		t.Errorf("the first href is %q, want %q", got, "standup.ics")
	}
	if got := resources[1].Href; got != "review.ics" {
		t.Errorf("the second href is %q, want %q", got, "review.ics")
	}

	for _, want := range []string{"BEGIN:VCALENDAR", "UID:standup", "SUMMARY:Daily standup", "ORGANIZER:mailto:zack@example.com"} {
		if !strings.Contains(resources[0].Data, want) {
			t.Errorf("the first resource does not carry %q:\n%s", want, resources[0].Data)
		}
	}
	if resources[0].ETag == "" {
		t.Error("a seeded resource carries no etag, so a conditional read cannot name it")
	}
}

// TestLoadFixtureRefusesADuplicateHref pins that the fixture cannot seed two
// resources at one href. The second would replace the first in silence, and the
// test that seeded them would assert against a store it does not have.
func TestLoadFixtureRefusesADuplicateHref(t *testing.T) {
	body := `
[[event]]
uid = "same"
summary = "First"
start = 2026-03-02T09:00:00Z
end = 2026-03-02T09:15:00Z

[[event]]
uid = "same"
summary = "Second"
start = 2026-03-02T10:00:00Z
end = 2026-03-02T10:15:00Z
`
	if _, err := LoadFixture(fixtureFile(t, body), "/calendars/zack/default/"); err == nil {
		t.Fatal("a fixture that names one href twice was accepted")
	}
}

// TestLoadFixtureRefusesAnEventWithNoUID pins that a seeded resource can always
// be named. An event with no uid has no href to default from.
func TestLoadFixtureRefusesAnEventWithNoUID(t *testing.T) {
	body := `
[[event]]
summary = "Nameless"
start = 2026-03-02T09:00:00Z
end = 2026-03-02T09:15:00Z
`
	if _, err := LoadFixture(fixtureFile(t, body), "/calendars/zack/default/"); err == nil {
		t.Fatal("a fixture event with no uid was accepted")
	}
}

// TestPutUnderAStaleETagIsAConflict pins the second "done when": a write, then
// a second write under the etag the first write replaced, reports a conflict.
func TestPutUnderAStaleETagIsAConflict(t *testing.T) {
	store := NewStore("/calendars/zack/default/")

	first, err := store.Put("new.ics", "BEGIN:VCALENDAR\r\nEND:VCALENDAR\r\n", Precondition{IfNoneMatchAny: true})
	if err != nil {
		t.Fatalf("the first write failed: %v", err)
	}

	second, err := store.Put("new.ics", "BEGIN:VCALENDAR\r\nX-ONE:1\r\nEND:VCALENDAR\r\n", Precondition{IfMatch: first.ETag})
	if err != nil {
		t.Fatalf("a write under the current etag failed: %v", err)
	}

	_, err = store.Put("new.ics", "BEGIN:VCALENDAR\r\nX-TWO:2\r\nEND:VCALENDAR\r\n", Precondition{IfMatch: first.ETag})
	if !errors.Is(err, ErrConflict) {
		t.Fatalf("a write under the stale etag returned %v, want ErrConflict", err)
	}

	// The conflict left the resource as the second write wrote it. A conflict
	// that half applied would be worse than one that was never reported.
	held, ok := store.Get("new.ics")
	if !ok {
		t.Fatal("the resource is gone after a refused write")
	}
	if held.ETag != second.ETag {
		t.Errorf("the held etag is %q, want %q", held.ETag, second.ETag)
	}
	if strings.Contains(held.Data, "X-TWO") {
		t.Error("the refused write reached the store")
	}
}

// TestPutIfNoneMatchAnyOnAnExistingHrefIsAConflict pins the third "done when".
func TestPutIfNoneMatchAnyOnAnExistingHrefIsAConflict(t *testing.T) {
	store, err := LoadFixture(fixtureFile(t, twoEventFixture), "/calendars/zack/default/")
	if err != nil {
		t.Fatalf("loading the fixture: %v", err)
	}

	_, err = store.Put("review.ics", "BEGIN:VCALENDAR\r\nEND:VCALENDAR\r\n", Precondition{IfNoneMatchAny: true})
	if !errors.Is(err, ErrConflict) {
		t.Fatalf("a create over an existing href returned %v, want ErrConflict", err)
	}

	// The same precondition on a free href is allowed. A guard that refused
	// every create would pass the test above and serve no purpose.
	if _, err := store.Put("fresh.ics", "BEGIN:VCALENDAR\r\nEND:VCALENDAR\r\n", Precondition{IfNoneMatchAny: true}); err != nil {
		t.Fatalf("a create on a free href was refused: %v", err)
	}
}

// TestPutChangesTheETagEveryTime pins the fourth "done when".
//
// The second write holds the same bytes as the first. A store that derived the
// etag from the content would return the etag the caller already holds, and a
// later conditional write that must fail would succeed.
func TestPutChangesTheETagEveryTime(t *testing.T) {
	store := NewStore("/calendars/zack/default/")
	const body = "BEGIN:VCALENDAR\r\nEND:VCALENDAR\r\n"

	first, err := store.Put("same.ics", body, Precondition{})
	if err != nil {
		t.Fatalf("the first write failed: %v", err)
	}
	second, err := store.Put("same.ics", body, Precondition{IfMatch: first.ETag})
	if err != nil {
		t.Fatalf("the second write failed: %v", err)
	}
	if first.ETag == second.ETag {
		t.Fatalf("both writes carry the etag %q, so a stale precondition would pass", first.ETag)
	}
}

// TestPutUnderAnIfMatchOnAMissingHrefIsAConflict pins that the precondition is
// tested against what the store holds, not against what the caller claims. An
// If-Match on a href the store does not hold cannot match.
func TestPutUnderAnIfMatchOnAMissingHrefIsAConflict(t *testing.T) {
	store := NewStore("/calendars/zack/default/")
	_, err := store.Put("gone.ics", "BEGIN:VCALENDAR\r\nEND:VCALENDAR\r\n", Precondition{IfMatch: "1"})
	if !errors.Is(err, ErrConflict) {
		t.Fatalf("an If-Match on a missing href returned %v, want ErrConflict", err)
	}
}

// TestDeleteUnderAStaleETagIsAConflict pins that a delete carries the same rule
// as a write. A delete is the write that cannot be undone.
func TestDeleteUnderAStaleETagIsAConflict(t *testing.T) {
	store := NewStore("/calendars/zack/default/")
	first, err := store.Put("doomed.ics", "BEGIN:VCALENDAR\r\nEND:VCALENDAR\r\n", Precondition{})
	if err != nil {
		t.Fatalf("the write failed: %v", err)
	}
	if _, err := store.Put("doomed.ics", "BEGIN:VCALENDAR\r\nX-ONE:1\r\nEND:VCALENDAR\r\n", Precondition{IfMatch: first.ETag}); err != nil {
		t.Fatalf("the second write failed: %v", err)
	}

	if err := store.Delete("doomed.ics", first.ETag); !errors.Is(err, ErrConflict) {
		t.Fatalf("a delete under the stale etag returned %v, want ErrConflict", err)
	}
	if _, ok := store.Get("doomed.ics"); !ok {
		t.Fatal("the refused delete removed the resource")
	}

	held, _ := store.Get("doomed.ics")
	if err := store.Delete("doomed.ics", held.ETag); err != nil {
		t.Fatalf("a delete under the current etag was refused: %v", err)
	}
	if _, ok := store.Get("doomed.ics"); ok {
		t.Fatal("the resource survived its delete")
	}
}

// TestDeleteOnAMissingHrefIsNotFound pins that a missing resource and a stale
// etag are different answers. The transport maps them to 404 and 412, and a
// store that returned one error for both would make the handler guess.
func TestDeleteOnAMissingHrefIsNotFound(t *testing.T) {
	store := NewStore("/calendars/zack/default/")
	if err := store.Delete("never.ics", "1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a delete on a missing href returned %v, want ErrNotFound", err)
	}
}

// TestListKeepsTheFixtureOrder pins that a report over the collection answers in
// a stable order. A map iteration would make the handler's output change between
// runs, and a test over it would be flaky for a reason the author cannot see.
func TestListKeepsTheFixtureOrder(t *testing.T) {
	store, err := LoadFixture(fixtureFile(t, twoEventFixture), "/calendars/zack/default/")
	if err != nil {
		t.Fatalf("loading the fixture: %v", err)
	}
	if _, err := store.Put("added.ics", "BEGIN:VCALENDAR\r\nEND:VCALENDAR\r\n", Precondition{IfNoneMatchAny: true}); err != nil {
		t.Fatalf("the write failed: %v", err)
	}

	want := []string{"standup.ics", "review.ics", "added.ics"}
	for run := 0; run < 5; run++ {
		got := make([]string, 0, 3)
		for _, r := range store.List() {
			got = append(got, r.Href)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("run %d: the order is %v, want %v", run, got, want)
			}
		}
	}
}
