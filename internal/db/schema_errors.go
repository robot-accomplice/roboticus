package db

import "strings"

// schema_errors.go centralizes the "is this error because the schema element
// isn't there yet?" check. Persistence sub-packages used to each hand-roll
// strings.Contains(err, "no such table") — brittle, duplicated, and easy to get
// subtly inconsistent. These sentinels are the single source of that match.

// IsMissingTable reports whether err is a SQLite "no such table" error: the
// signal that a query ran before its table was created (fresh DB / pre-migration).
// Callers use it to treat a not-yet-initialized table as empty rather than a
// hard failure.
func IsMissingTable(err error) bool {
	if err == nil {
		return false
	}
	return strings.Contains(strings.ToLower(err.Error()), "no such table")
}

// IsMissingColumn reports whether err is a SQLite "no such column" error: a
// stale-schema signal (the table exists but predates a migration that added the
// column).
func IsMissingColumn(err error) bool {
	if err == nil {
		return false
	}
	return strings.Contains(strings.ToLower(err.Error()), "no such column")
}

// IsMissingRelation reports whether err indicates a missing table OR column —
// the schema element a query needs is not present. Use this where a read should
// degrade to "empty" on either a fresh DB or a not-yet-migrated column; use
// IsMissingTable where only an absent table (not a stale column) should be
// tolerated.
func IsMissingRelation(err error) bool {
	return IsMissingTable(err) || IsMissingColumn(err)
}
