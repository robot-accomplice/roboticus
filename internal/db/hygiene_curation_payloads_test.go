package db

import (
	"context"
	"testing"
	"time"

	"roboticus/internal/core"
)

// The curation logs hold each model request and reply, up to chunk_runes of mail per source
// extraction row, and a long-lived session keeps its rows. Hygiene clears an aged payload and keeps
// the row: the row is the watermark that stops curation from sending the unit again, so deleting
// it would buy space with repeat model calls. A fresh payload stays for RCA.
func TestCurationPayloads_AgedPayloadIsClearedAndTheWatermarkStays(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC()
	aged := now.AddDate(0, 0, reclamationProbeAge)
	parents := map[string]string{}

	for _, log := range curationPayloadLogs {
		cols, err := probeTableColumns(ctx, store, log.table)
		if err != nil {
			t.Fatalf("%s: %v", log.table, err)
		}
		key := ""
		for _, c := range cols {
			if c.isPK() && key == "" {
				key = c.name
			}
		}
		// The aged row first, then its key is moved aside so the fresh row can take the probe key.
		for _, at := range []time.Time{aged, now} {
			if err := insertProbeRow(ctx, store, log.table, "probe", at, parents); err != nil {
				t.Fatalf("%s: %v", log.table, err)
			}
			for _, c := range log.columns {
				if _, err := store.ExecContext(ctx, "UPDATE "+log.table+" SET "+c+" = 'payload', status = 'ok'"); err != nil {
					t.Fatalf("%s.%s: %v", log.table, c, err)
				}
			}
			if at.Equal(aged) {
				if _, err := store.ExecContext(ctx, "UPDATE "+log.table+" SET "+key+" = "+key+" || '-aged'"); err != nil {
					t.Fatalf("%s: move key %s: %v", log.table, key, err)
				}
			}
		}
	}

	if _, err := store.RunHygiene(ctx, RetentionPolicy{QuarantineDays: core.DefaultMechanicQuarantineRetentionDays}, now); err != nil {
		t.Fatalf("hygiene: %v", err)
	}

	for _, log := range curationPayloadLogs {
		var rows, ok int
		if err := store.QueryRowContext(ctx, "SELECT COUNT(*), SUM(status = 'ok') FROM "+log.table).Scan(&rows, &ok); err != nil {
			t.Fatalf("%s: %v", log.table, err)
		}
		if rows != 2 || ok != 2 {
			t.Errorf("%s: %d rows with %d status ok after hygiene, want both watermark rows kept", log.table, rows, ok)
		}
		for _, c := range log.columns {
			var held int
			if err := store.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+log.table+" WHERE "+c+" = 'payload'").Scan(&held); err != nil {
				t.Fatalf("%s.%s: %v", log.table, c, err)
			}
			if held != 1 {
				t.Errorf("%s.%s: %d rows still hold a payload, want 1 (the fresh row only)", log.table, c, held)
			}
		}
	}
}

// A new curation log with a request column must be added to curationPayloadLogs, or its payloads
// grow without a bound. The schema, not a list someone remembers, decides what is covered.
func TestCurationPayloads_EveryCurationLogIsCleared(t *testing.T) {
	store := openTestStore(t)
	rows, err := store.QueryContext(context.Background(),
		`SELECT DISTINCT m.name FROM sqlite_master m
		   JOIN pragma_table_info(m.name) p ON p.name = 'request'
		   JOIN pragma_table_info(m.name) q ON q.name = 'response'
		  WHERE m.type = 'table' AND m.name LIKE '%\_log' ESCAPE '\'`)
	if err != nil {
		t.Fatalf("enumerate: %v", err)
	}
	defer func() { _ = rows.Close() }()
	covered := map[string]bool{}
	for _, l := range curationPayloadLogs {
		covered[l.table] = true
	}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		// A user-decided table (fact_supersession_log) keeps its payload as an audit record for the
		// operator's audit window; the whole row is pruned on that window instead.
		if c, ok := retentionClassification[name]; ok && c.bucket == retentionUserDecided {
			continue
		}
		if !covered[name] {
			t.Errorf("%s holds request and response payloads but clearAgedCurationPayloads does not clear them", name)
		}
	}
}
