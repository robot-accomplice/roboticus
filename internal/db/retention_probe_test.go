package db

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// probeColumn is one column as SQLite reports it from pragma_table_info.
type probeColumn struct {
	name     string
	declType string
	notNull  bool
	hasDflt  bool
	pkPos    int // PRAGMA table_info.pk: 0 = not a key; 1..n = position in a COMPOSITE key
}

// isPK reports whether the column participates in the primary key, single-column or composite.
func (c probeColumn) isPK() bool { return c.pkPos > 0 }

// probeTableColumns reads a table's real column definitions from SQLite.
func probeTableColumns(ctx context.Context, store *Store, table string) ([]probeColumn, error) {
	rows, err := store.QueryContext(ctx,
		`SELECT name, type, "notnull", dflt_value IS NOT NULL, pk FROM pragma_table_info(?)`, table)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var cols []probeColumn
	for rows.Next() {
		var c probeColumn
		if err := rows.Scan(&c.name, &c.declType, &c.notNull, &c.hasDflt, &c.pkPos); err != nil {
			return nil, err
		}
		cols = append(cols, c)
	}
	return cols, rows.Err()
}

// probeOverrides supplies values for columns whose CHECK constraints reject a generic
// placeholder. Keyed "table.column" first, then bare "column". Kept deliberately small: every
// entry is a real constraint the schema enforces, so a probe row is a row the app could
// actually have written. A probe that inserted schema-invalid rows would prove nothing about
// whether real data gets reclaimed.
var probeOverrides = map[string]any{
	"severity":                        "low",
	"decision":                        "allow",
	"disposition":                     "observe_only",
	"role":                            "user",
	"status":                          "completed",
	"complexity_level":                "L1",
	"app_action_outcomes.outcome":     "approved",
	"outbound_write_attempts.outcome": "failed",
	// service_request_events.outcome CHECK: only the guard's two verdicts.
	"service_request_events.outcome": "accepted",
	"mail_messages.direction":        "inbound",
}

func probeOverride(table string, c probeColumn) (any, bool) {
	if v, ok := probeOverrides[table+"."+c.name]; ok {
		return v, true
	}
	v, ok := probeOverrides[c.name]
	return v, ok
}

// probeAgeValue returns the probe's age in the storage form the column actually declares.
//
// sessions, turns and session_messages store their times as INTEGER epoch ms (migration 199)
// while the other probed tables still store TEXT. A text value written into an epoch-ms column
// keeps TEXT affinity, and SQLite sorts every TEXT value AFTER every INTEGER, so a 400-day-old
// probe row would compare as NEWER than any cutoff. The dormancy probe would then read the
// fixture session as freshly active and spare it, and the guard would report nine tables as
// unreclaimed for a reason that has nothing to do with retention.
func probeAgeValue(c probeColumn, agedAt time.Time) any {
	if strings.Contains(strings.ToUpper(c.declType), "INT") {
		return EpochMs(agedAt)
	}
	return agedAt.Format("2006-01-02 15:04:05")
}

// probeValue returns a type-appropriate placeholder for a column, following SQLite's declared
// type affinity rules (substring matching, as SQLite itself does).
func probeValue(table string, c probeColumn, id string, agedAt time.Time, parents map[string]string) any {
	if c.name == cutoffColumnFor(table) {
		return probeAgeValue(c, agedAt)
	}
	switch c.name {
	case "id":
		return id
	case "created_at", "updated_at", "timestamp", "occurred_at", "recorded_at":
		return probeAgeValue(c, agedAt)
	}
	// A real parent id when the fixture built one, so the row satisfies its FK and is
	// reclaimed by the parent's lifecycle exactly as a production row would be.
	if v, ok := parents[c.name]; ok {
		return v
	}
	if v, ok := probeOverride(table, c); ok {
		return v
	}
	t := strings.ToUpper(c.declType)
	switch {
	case strings.Contains(t, "INT"):
		return 1
	case strings.Contains(t, "REAL"), strings.Contains(t, "FLOA"), strings.Contains(t, "DOUB"):
		return 1.0
	case strings.Contains(t, "BLOB"):
		return []byte("probe")
	default:
		// TEXT and everything else. '{}' parses as JSON for the many *_json columns
		// while remaining a valid plain string elsewhere.
		return "{}"
	}
}

// insertProbeRow inserts one aged row into table, supplying a value for every column that would
// otherwise violate NOT NULL. It is schema-driven (pragma_table_info) rather than a hand-written
// INSERT per table so a retention probe cannot silently skip a table whose columns changed --
// the whole point of these guards is to catch the table nobody remembered.
//
// agedAt is applied to timestamp-ish columns so the row lands OUTSIDE any retention window;
// sessionID is bound to a session_id column when the table has one, so cascade-owned tables hang
// off a real reapable parent instead of orphaning.
func insertProbeRow(ctx context.Context, store *Store, table, id string, agedAt time.Time, parents map[string]string) error {
	cols, err := probeTableColumns(ctx, store, table)
	if err != nil {
		return fmt.Errorf("columns: %w", err)
	}
	var names []string
	var args []any
	for _, c := range cols {
		_, isParent := parents[c.name]
		// Supply a value when the column demands one, or when it is a column the probe
		// must control (identity, parent link, or the age the retention rule reads).
		needed := c.notNull || c.isPK() || isParent || c.name == cutoffColumnFor(table) || c.name == "id"
		if !needed {
			continue
		}
		// A defaulted column keeps its default unless the probe must control it.
		if c.hasDflt && !isParent && c.name != cutoffColumnFor(table) && c.name != "id" {
			continue
		}
		// An INTEGER PRIMARY KEY is SQLite's rowid alias (often AUTOINCREMENT): let the engine
		// assign it rather than forcing a text id into an integer column.
		if c.isPK() && c.name == "id" && strings.Contains(strings.ToUpper(c.declType), "INT") {
			continue
		}
		names = append(names, c.name)
		args = append(args, probeValue(table, c, id, agedAt, parents))
	}
	if len(names) == 0 {
		return fmt.Errorf("no insertable columns found for %s", table)
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(names)), ",")
	stmt := fmt.Sprintf("INSERT INTO %s (%s) VALUES (%s)", table, strings.Join(names, ","), placeholders)
	if _, err := store.ExecContext(ctx, stmt, args...); err != nil {
		return fmt.Errorf("%s: %w", stmt, err)
	}
	return nil
}
