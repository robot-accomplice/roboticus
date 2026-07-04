package db

import "context"

// ResourceDiagnosisRow is one recent turn's recorded diagnosis plus its host-resource
// snapshot, read by the autonomic mechanic to aggregate a memory-pressure conclusion from
// state the framework already recorded (Rule 17 — conclude from recorded state).
type ResourceDiagnosisRow struct {
	PrimaryDiagnosis     string
	ResourceSnapshotJSON string
}

// RecentResourceDiagnoses returns up to limit of the most recent turn_diagnostics rows
// that carry a host-resource snapshot, newest first. It is the read half of the autonomic
// mechanic's CONCLUDE step; the caller aggregates these into a memory-pressure conclusion.
func (s *Store) RecentResourceDiagnoses(ctx context.Context, limit int) ([]ResourceDiagnosisRow, error) {
	rows, err := s.QueryContext(ctx,
		`SELECT COALESCE(primary_diagnosis, ''), COALESCE(resource_snapshot_json, '')
		   FROM turn_diagnostics
		  WHERE COALESCE(resource_snapshot_json, '') != ''
		  ORDER BY created_at DESC
		  LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var out []ResourceDiagnosisRow
	for rows.Next() {
		var r ResourceDiagnosisRow
		if err := rows.Scan(&r.PrimaryDiagnosis, &r.ResourceSnapshotJSON); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// RecentRequestToolCounts returns the request_tools count (how many tool schemas were
// exposed to the model) for up to limit of the most recent turns, newest first. It is the
// read half of the autonomic mechanic's tool-bloat conclusion: a sustained-high tool count
// means the tool schema is inflating every prompt (the dominant prompt-latency driver).
func (s *Store) RecentRequestToolCounts(ctx context.Context, limit int) ([]int, error) {
	rows, err := s.QueryContext(ctx,
		`SELECT request_tools FROM turn_diagnostics ORDER BY created_at DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var out []int
	for rows.Next() {
		var n int
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}
