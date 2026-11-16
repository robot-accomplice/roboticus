package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// sqliteTimeLayout is the text form every timestamp in this schema uses. It is
// the form datetime('now') writes and the form the retention cutoff is built
// in, so a column stored this way compares correctly against that cutoff.
const sqliteTimeLayout = "2006-01-02 15:04:05"

// CalendarRef is the engine's record of one calendar event it knows about.
//
// It is a pointer and not a copy of the event. The calendar holds the event;
// this row holds enough to find it again, to say what was written, and to link
// the write to the invitation that produced it (EA-R54).
//
// Scope is the privacy boundary. Kind and Id are free-form, as in memory_scope,
// and the engine attaches no meaning to any kind. The executive assistant
// writes "principal" and the principal id (E9).
type CalendarRef struct {
	ScopeKind           string
	ScopeID             string
	Calendar            string
	ProviderEventID     string
	Start               time.Time
	End                 time.Time
	Title               string
	Attendees           []string
	Status              string
	InvitationMessageID string
}

// CalendarRefs is the calendar reference store (KOP-356).
type CalendarRefs struct{ store *Store }

// NewCalendarRefs returns the store, or nil for a nil Store so the caller wires
// nothing rather than a store whose every read silently answers "no events".
func NewCalendarRefs(store *Store) *CalendarRefs {
	if store == nil {
		return nil
	}
	return &CalendarRefs{store: store}
}

// Put writes one reference, replacing any earlier reference to the same event.
//
// A second write of the same provider event is an update of what the engine
// knows, not a second event. Two rows for one event would let two reads
// disagree about its time, and nothing downstream could say which was current.
func (c *CalendarRefs) Put(ctx context.Context, ref CalendarRef) error {
	if ref.ScopeKind == "" || ref.ScopeID == "" {
		return errors.New("calendar refs: a reference must carry a scope, because the scope is the privacy boundary")
	}
	if ref.Calendar == "" || ref.ProviderEventID == "" {
		return errors.New("calendar refs: a reference must name its calendar and its provider event id")
	}

	attendees, err := json.Marshal(nonNilStrings(ref.Attendees))
	if err != nil {
		return fmt.Errorf("calendar refs: encoding the attendees of %q: %w", ref.ProviderEventID, err)
	}

	_, err = c.store.ExecContext(ctx,
		`INSERT INTO calendar_refs
		   (scope_kind, scope_id, calendar, provider_event_id,
		    starts_at, ends_at, title, attendees, status, invitation_message_id)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(scope_kind, scope_id, calendar, provider_event_id) DO UPDATE SET
		   starts_at = excluded.starts_at,
		   ends_at = excluded.ends_at,
		   title = excluded.title,
		   attendees = excluded.attendees,
		   status = excluded.status,
		   invitation_message_id = excluded.invitation_message_id`,
		ref.ScopeKind, ref.ScopeID, ref.Calendar, ref.ProviderEventID,
		sqliteTime(ref.Start), retentionTime(ref), ref.Title, string(attendees),
		ref.Status, ref.InvitationMessageID)
	return err
}

// Get returns one reference. The scope is part of the key and not a filter
// applied afterwards, so a caller cannot read another principal's event by
// knowing its id.
func (c *CalendarRefs) Get(ctx context.Context, scopeKind, scopeID, calendar, providerEventID string) (CalendarRef, bool, error) {
	row := c.store.QueryRowContext(ctx,
		`SELECT scope_kind, scope_id, calendar, provider_event_id,
		        starts_at, ends_at, title, attendees, status, invitation_message_id
		   FROM calendar_refs
		  WHERE scope_kind = ? AND scope_id = ? AND calendar = ? AND provider_event_id = ?`,
		scopeKind, scopeID, calendar, providerEventID)

	ref, err := scanCalendarRef(row)
	if errors.Is(err, sql.ErrNoRows) {
		return CalendarRef{}, false, nil
	}
	if err != nil {
		return CalendarRef{}, false, err
	}
	return ref, true, nil
}

// List returns one scope's references in time order.
func (c *CalendarRefs) List(ctx context.Context, scopeKind, scopeID string) ([]CalendarRef, error) {
	rows, err := c.store.QueryContext(ctx,
		`SELECT scope_kind, scope_id, calendar, provider_event_id,
		        starts_at, ends_at, title, attendees, status, invitation_message_id
		   FROM calendar_refs
		  WHERE scope_kind = ? AND scope_id = ?
		  ORDER BY starts_at, provider_event_id`,
		scopeKind, scopeID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var out []CalendarRef
	for rows.Next() {
		ref, sErr := scanCalendarRef(rows)
		if sErr != nil {
			return nil, sErr
		}
		out = append(out, ref)
	}
	return out, rows.Err()
}

// scanCalendarRef serves both Get and List, so the column order cannot drift
// between them. scannerRow is satisfied by *sql.Row and *sql.Rows alike.
func scanCalendarRef(src scannerRow) (CalendarRef, error) {
	var (
		ref       CalendarRef
		start     sql.NullString
		end       sql.NullString
		attendees string
	)
	if err := src.Scan(&ref.ScopeKind, &ref.ScopeID, &ref.Calendar, &ref.ProviderEventID,
		&start, &end, &ref.Title, &attendees, &ref.Status, &ref.InvitationMessageID); err != nil {
		return CalendarRef{}, err
	}

	ref.Start = parseSQLiteTime(start)
	ref.End = parseSQLiteTime(end)
	if attendees != "" {
		if err := json.Unmarshal([]byte(attendees), &ref.Attendees); err != nil {
			return CalendarRef{}, fmt.Errorf("calendar refs: the stored attendees of %q are not a list: %w", ref.ProviderEventID, err)
		}
	}
	return ref, nil
}

// retentionTime is the value the retention cutoff reads. It is the event's end,
// falling back to its start when the end is unknown: an event with no end is
// still over once its start has passed, and a row that never ages would never
// be pruned. Both unknown stores NULL, which the cutoff never matches, so a
// reference whose time the engine does not know is retained and not destroyed.
func retentionTime(ref CalendarRef) any {
	if !ref.End.IsZero() {
		return sqliteTime(ref.End)
	}
	return sqliteTime(ref.Start)
}

// sqliteTime renders a time for storage. A zero time stores NULL rather than
// the year 1, which would read as older than every cutoff.
func sqliteTime(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return t.UTC().Format(sqliteTimeLayout)
}

func parseSQLiteTime(v sql.NullString) time.Time {
	if !v.Valid || v.String == "" {
		return time.Time{}
	}
	t, err := time.ParseInLocation(sqliteTimeLayout, v.String, time.UTC)
	if err != nil {
		return time.Time{}
	}
	return t
}

// nonNilStrings keeps a nil slice from encoding as JSON null, which would make
// the column disagree with its own '[]' default.
func nonNilStrings(in []string) []string {
	if in == nil {
		return []string{}
	}
	return in
}
