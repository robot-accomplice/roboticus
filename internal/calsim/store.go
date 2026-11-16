// Package calsim holds a calendar simulator for the engine's own tests.
//
// It answers only the subset of CalDAV that internal/calendar actually issues.
// It is not a general purpose CalDAV server, and it is not a model of one: a
// behaviour that the engine's client never exercises is not implemented here.
//
// This file holds the store. The store keeps calendar object resources in
// memory and applies the conditional write rules. The HTTP transport is a
// separate concern and lives beside this file.
package calsim

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"sync"
	"time"

	"github.com/pelletier/go-toml/v2"

	"kopos/internal/calendar"
)

var (
	// ErrConflict reports a write that a precondition refused. The transport
	// maps it to 412.
	ErrConflict = errors.New("calsim: the precondition failed")

	// ErrNotFound reports a href the store does not hold. The transport maps it
	// to 404. It is kept apart from ErrConflict so the handler does not have to
	// guess which answer a failed delete deserves.
	ErrNotFound = errors.New("calsim: no resource at that href")
)

// Resource is one calendar object resource: the document, its href inside the
// collection, and the current etag.
type Resource struct {
	Href string
	ETag string
	Data string
}

// Precondition carries the conditional headers the engine's client sends.
//
// The client sends If-None-Match: * on a create and If-Match on an update. It
// never sends an unconditional write, so a Precondition with neither field set
// is allowed here, as a real server allows it. A store that refused it would
// refuse a request the engine cannot make, and the permissiveness cannot weaken
// an engine test.
type Precondition struct {
	IfMatch        string
	IfNoneMatchAny bool
}

// Store holds the resources of one collection.
type Store struct {
	mu         sync.Mutex
	collection string
	byHref     map[string]*Resource
	// order keeps the href sequence that List answers in. A map iteration would
	// change the order between runs, and a report over the collection would be
	// unstable for a reason the test author cannot see.
	order []string
	seq   int
}

// NewStore returns an empty store for the given collection path.
func NewStore(collection string) *Store {
	return &Store{collection: collection, byHref: make(map[string]*Resource)}
}

// Collection reports the collection path the store serves.
func (s *Store) Collection() string { return s.collection }

// fixture is the TOML document shape, which mirrors the one mailsim uses for a
// mailbox: structured fields, not raw iCalendar. The fixture author states what
// the event is, and the store serializes it with the engine's own serializer.
// A fixture that held iCalendar text would let a hand written document that the
// engine's parser cannot read seed a test that then proves nothing.
type fixture struct {
	Events []fixtureEvent `toml:"event"`
}

type fixtureEvent struct {
	// Href names the resource. It defaults to the uid with a ".ics" suffix,
	// which is the shape the engine's client writes.
	Href      string    `toml:"href"`
	UID       string    `toml:"uid"`
	Summary   string    `toml:"summary"`
	Start     time.Time `toml:"start"`
	End       time.Time `toml:"end"`
	Organizer string    `toml:"organizer"`
	Attendees []string  `toml:"attendees"`
}

// LoadFixture reads a TOML fixture and returns a seeded store.
func LoadFixture(path, collection string) (*Store, error) {
	//nolint:gosec // operator-supplied test fixture path
	text, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("calsim: reading the fixture: %w", err)
	}

	var doc fixture
	if err := toml.Unmarshal(text, &doc); err != nil {
		return nil, fmt.Errorf("calsim: parsing the fixture %s: %w", path, err)
	}

	store := NewStore(collection)
	for i, entry := range doc.Events {
		if entry.UID == "" {
			return nil, fmt.Errorf("calsim: fixture %s: event %d: the uid is empty, so the resource cannot be named", path, i)
		}
		href := entry.Href
		if href == "" {
			href = entry.UID + ".ics"
		}
		if _, held := store.byHref[href]; held {
			return nil, fmt.Errorf("calsim: fixture %s: event %d: the href %q is already seeded", path, i, href)
		}

		attendees := make([]calendar.Attendee, 0, len(entry.Attendees))
		for _, email := range entry.Attendees {
			attendees = append(attendees, calendar.Attendee{Email: email})
		}
		data := calendar.SerializeCalendar(calendar.Event{
			UID:       entry.UID,
			Start:     entry.Start,
			End:       entry.End,
			Title:     entry.Summary,
			Organizer: entry.Organizer,
			Attendees: attendees,
		})
		store.insert(href, data)
	}
	return store, nil
}

// List answers the resources in the order they were added.
func (s *Store) List() []Resource {
	s.mu.Lock()
	defer s.mu.Unlock()

	out := make([]Resource, 0, len(s.order))
	for _, href := range s.order {
		out = append(out, *s.byHref[href])
	}
	return out
}

// Get answers one resource.
func (s *Store) Get(href string) (Resource, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	held, ok := s.byHref[href]
	if !ok {
		return Resource{}, false
	}
	return *held, true
}

// Put writes a resource under the precondition and answers what the store now
// holds. A refused write changes nothing.
func (s *Store) Put(href, data string, cond Precondition) (Resource, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	held, exists := s.byHref[href]
	switch {
	case cond.IfNoneMatchAny && exists:
		return Resource{}, fmt.Errorf("%w: %q already exists and the write carries If-None-Match: *", ErrConflict, href)
	case cond.IfMatch != "" && !exists:
		return Resource{}, fmt.Errorf("%w: %q does not exist, so the etag %q cannot match", ErrConflict, href, cond.IfMatch)
	case cond.IfMatch != "" && held.ETag != cond.IfMatch:
		return Resource{}, fmt.Errorf("%w: %q holds the etag %q and the write carries %q", ErrConflict, href, held.ETag, cond.IfMatch)
	}

	return s.insert(href, data), nil
}

// Delete removes a resource. An empty ifMatch deletes whatever the store holds.
func (s *Store) Delete(href, ifMatch string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	held, exists := s.byHref[href]
	if !exists {
		return fmt.Errorf("%w: %q", ErrNotFound, href)
	}
	if ifMatch != "" && held.ETag != ifMatch {
		return fmt.Errorf("%w: %q holds the etag %q and the delete carries %q", ErrConflict, href, held.ETag, ifMatch)
	}

	delete(s.byHref, href)
	for i, name := range s.order {
		if name == href {
			s.order = append(s.order[:i], s.order[i+1:]...)
			break
		}
	}
	return nil
}

// insert writes the resource and stamps a fresh etag. The caller holds the lock.
//
// The etag comes from a counter and not from the content. Two writes of the same
// bytes must still answer different etags: a client that held the first etag
// would otherwise pass a conditional write that the server had already
// overtaken, which is the exact race the etag exists to report.
func (s *Store) insert(href, data string) Resource {
	s.seq++
	held, exists := s.byHref[href]
	if !exists {
		held = &Resource{Href: href}
		s.byHref[href] = held
		s.order = append(s.order, href)
	}
	held.ETag = strconv.Itoa(s.seq)
	held.Data = data
	return *held
}
