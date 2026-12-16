package db

import (
	"context"
	"sort"
	"strings"
	"testing"
)

// TestRetentionRegistry_EveryTimestampedTableClassified enforces the retention enumeration guard:
// every table carrying a created_at timestamp must be classified in retentionClassification, so a
// new growth-prone table cannot silently bloat state.db. WHY a hard test: the DB-bloat family
// (working/episodic memory 79-99% stale, ~46MB pipeline_traces) all came from append-only tables
// nobody remembered to prune; this turns "did you decide how this table earns its place?" into a
// compile-the-tests gate, not tribal memory. Detection is by created_at column, NOT naming
// (session_messages, a worst-offender, would dodge a *_events/_log naming heuristic). updated_at
// counts too: the memory curation logs stamp only updated_at, and seven of them, one holding up to
// 6,000 runes of mail per row, went unclassified while the test was green.
func TestRetentionRegistry_EveryTimestampedTableClassified(t *testing.T) {
	store := testStore(t)
	rows, err := store.QueryContext(context.Background(),
		`SELECT DISTINCT m.name
		   FROM sqlite_master m
		   JOIN pragma_table_info(m.name) p ON p.name IN ('created_at', 'updated_at')
		  WHERE m.type = 'table' AND m.name NOT LIKE 'sqlite_%'
		  ORDER BY m.name`)
	if err != nil {
		t.Fatalf("enumerate created_at tables: %v", err)
	}
	defer func() { _ = rows.Close() }()

	var unclassified []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatalf("scan table name: %v", err)
		}
		if _, ok := retentionClassification[name]; !ok {
			unclassified = append(unclassified, name)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate tables: %v", err)
	}

	if len(unclassified) > 0 {
		sort.Strings(unclassified)
		t.Errorf("these created_at- or updated_at-bearing tables are unclassified in retentionClassification.\n"+
			"Classify each (retentionAgeBounded | retentionUsageDriven | retentionUserDecided | retentionStaticExempt) with a reason so it cannot silently bloat state.db:\n  %s",
			strings.Join(unclassified, "\n  "))
	}

	// Every classification must carry a documented reason (Rule 16) and a valid bucket: the
	// reason records WHY a table earns its place, so a classification is a recorded decision,
	// not a silent omission (and keeps bucket/reason live, not dead documentation fields).
	for tbl, class := range retentionClassification {
		if strings.TrimSpace(class.reason) == "" {
			t.Errorf("table %q is classified without a reason; document why it earns its place", tbl)
		}
		if class.bucket < retentionAgeBounded || class.bucket > retentionStaticExempt {
			t.Errorf("table %q has an out-of-range retention bucket %d", tbl, class.bucket)
		}
	}
}
