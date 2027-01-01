package core

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"sync"

	"roboticus/internal/events"
)

// ConfigChangeSource labels the entry point that triggered a config mutation.
type ConfigChangeSource string

const (
	SourceFilePoll  ConfigChangeSource = "file_poll"  // ConfigWatcher poll loop
	SourceHTTPPatch ConfigChangeSource = "http_patch" // config.patch API route
	SourceRawWrite  ConfigChangeSource = "raw_write"  // config.raw API route
	SourceRepair    ConfigChangeSource = "repair"     // mechanic repair
	SourceSetConfig ConfigChangeSource = "set_config" // agent tool
)

// ConfigChangeRecord is the persisted audit entry for one config change
// attempt. It is what the dashboard reads to show change history.
type ConfigChangeRecord struct {
	// ID is a monotonically increasing seq within this process run.
	ID int64 `json:"id"`

	// Timestamp is when the change was attempted (wall clock, epoch seconds).
	Timestamp int64 `json:"timestamp"`

	// Source identifies the mutation path (file_poll, http_patch, etc.).
	Source ConfigChangeSource `json:"source"`

	// Status is the outcome: applied, rolled_back, validation_failed, etc.
	Status events.ChangeStatus `json:"status"`

	// Error is non-empty when the change failed or rolled back.
	Error string `json:"error,omitempty"`

	// Fields is the list of changed config sections.
	Fields []string `json:"fields,omitempty"`

	// Applied is the leaf paths a reloader genuinely live-applied.
	Applied []string `json:"applied,omitempty"`

	// RestartRequired is the leaf paths that need a daemon restart.
	RestartRequired []string `json:"restart_required,omitempty"`

	// SourceFile is the config file path that was the target.
	SourceFile string `json:"source_file,omitempty"`

	// FailureStage names which lifecycle step failed, on failure records only. It is
	// carried separately from Error because it is structured state rather than prose,
	// and separately from SourceFile because a stage is not a path.
	FailureStage events.FailureStage `json:"failure_stage,omitempty"`
}

// ConfigChangeStore persists config change events for the audit trail and
// surfaces recent history to the dashboard. It uses the narrow DBExecer
// interface (same as config_service.go) to avoid importing internal/db.
type ConfigChangeStore struct {
	mu      sync.Mutex
	db      DBExecer
	seq     int64
	recent  []ConfigChangeRecord
	maxRows int
}

// NewConfigChangeStore creates a store backed by db (may be nil for pure
// in-memory operation) with a fixed-size ring of recent records.
func NewConfigChangeStore(db DBExecer, maxRows int) *ConfigChangeStore {
	if maxRows <= 0 {
		maxRows = 100
	}
	return &ConfigChangeStore{
		db:      db,
		maxRows: maxRows,
	}
}

// Record persists one change event. It is safe for concurrent access.
func (s *ConfigChangeStore) Record(record ConfigChangeRecord) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	s.seq++
	record.ID = s.seq
	s.recent = append(s.recent, record)

	// Trim to maxRows.
	if len(s.recent) > s.maxRows {
		s.recent = s.recent[len(s.recent)-s.maxRows:]
	}

	// Persist to DB when available.
	if s.db != nil {
		s.persist(record)
	}
}

// Recent returns the most recent n records, newest first. n <= 0 returns all.
func (s *ConfigChangeStore) Recent(n int) []ConfigChangeRecord {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	if len(s.recent) == 0 {
		return nil
	}

	// Newest first.
	result := make([]ConfigChangeRecord, len(s.recent))
	for i, r := range s.recent {
		result[len(s.recent)-1-i] = r
	}

	if n > 0 && n < len(result) {
		result = result[:n]
	}
	return result
}

func (s *ConfigChangeStore) persist(record ConfigChangeRecord) {
	fieldsJSON, _ := json.Marshal(record.Fields)
	appliedJSON, _ := json.Marshal(record.Applied)
	restartJSON, _ := json.Marshal(record.RestartRequired)
	payload := map[string]any{
		"timestamp":        record.Timestamp,
		"source":           string(record.Source),
		"status":           string(record.Status),
		"error":            record.Error,
		"fields":           string(fieldsJSON),
		"applied":          string(appliedJSON),
		"restart_required": string(restartJSON),
		"source_file":      record.SourceFile,
	}
	val, _ := json.Marshal(payload)
	_, err := s.db.ExecContext(context.Background(),
		`INSERT INTO identity (key, value) VALUES ('config_change:'||?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`,
		fmt.Sprintf("%020d", record.ID), string(val))
	if err != nil {
		// Persistence failure is non-fatal, the in-memory ring still holds
		// the record, and the hub events are unaffected.
		return
	}
}

// recordFromPayload builds a ConfigChangeRecord from a hub event payload and
// call-site metadata. Used by both the lifecycle and service mutation paths so
// every caller produces the same shape.
func recordFromPayload(source ConfigChangeSource, path string, payload events.ConfigChangePayload) ConfigChangeRecord {
	return ConfigChangeRecord{
		Timestamp:       payload.Timestamp,
		Source:          source,
		Status:          payload.Status,
		Error:           payload.Error,
		Fields:          payload.Fields,
		Applied:         payload.Applied,
		RestartRequired: payload.RestartRequired,
		SourceFile:      path,
		FailureStage:    payload.FailureStage,
	}
}

// EmitConfigChangeEvent publishes a structured event through the hub and
// persists it through the store. It is the consolidated single location the
// lifecycle and service paths call so neither can forget one half and neither
// duplicates the record-construction logic.
//
// eventType is the hub event topic (ConfigChanged, ConfigChangeFailed, etc.).
// When eventType is empty, no hub publish happens (store-only emission).
func EmitConfigChangeEvent(
	hub *events.Hub,
	eventType string,
	payload events.ConfigChangePayload,
	store *ConfigChangeStore,
	source ConfigChangeSource,
	path string,
) {
	if hub != nil && eventType != "" {
		hub.Publish(eventType, payload)
	}
	if store != nil {
		store.Record(recordFromPayload(source, path, payload))
	}
}

// (preserving the operator's minimal file without materializing default fields) and
// returns the marshaled TOML bytes (KOP-490).
func marshalPatchedConfigTOML(path string, patch map[string]any, opts ConfigPatchOptions) ([]byte, error) {
	rawTree := make(map[string]any)
	if raw, err := os.ReadFile(path); err == nil && len(bytes.TrimSpace(raw)) > 0 {
		if err := tomlUnmarshal(raw, &rawTree); err != nil {
			return nil, fmt.Errorf("parse existing config %s: %w", path, err)
		}
	} else if err != nil && !os.IsNotExist(err) {
		return nil, fmt.Errorf("read existing config %s: %w", path, err)
	}

	normPatch, err := normalizePatchForTOML(patch)
	if err != nil {
		return nil, err
	}
	normalizeLegacySecurityPatch(normPatch)
	coerceArrayFields(normPatch)

	for k, v := range normPatch {
		if v == nil {
			delete(rawTree, k)
			continue
		}
		if k == "providers" && !opts.MergeMapSections {
			rawTree[k] = stripNilMapValues(v)
			continue
		}
		srcMap, srcIsMap := v.(map[string]any)
		dstMap, dstIsMap := rawTree[k].(map[string]any)
		if srcIsMap && dstIsMap {
			mergePatchMaps(dstMap, srcMap)
			continue
		}
		rawTree[k] = stripNilMapValues(v)
	}

	return tomlMarshal(rawTree)
}

func normalizePatchForTOML(patch map[string]any) (map[string]any, error) {
	raw, err := json.Marshal(patch)
	if err != nil {
		return nil, fmt.Errorf("encode patch: %w", err)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var out map[string]any
	if err := dec.Decode(&out); err != nil {
		return nil, fmt.Errorf("decode patch: %w", err)
	}
	return convertJSONNumbers(out).(map[string]any), nil
}

func convertJSONNumbers(v any) any {
	switch x := v.(type) {
	case json.Number:
		if i, err := x.Int64(); err == nil {
			return i
		}
		if f, err := x.Float64(); err == nil {
			return f
		}
		return x.String()
	case map[string]any:
		for k, val := range x {
			x[k] = convertJSONNumbers(val)
		}
		return x
	case []any:
		for i, val := range x {
			x[i] = convertJSONNumbers(val)
		}
		return x
	default:
		return v
	}
}

func stripNilMapValues(v any) any {
	m, ok := v.(map[string]any)
	if !ok {
		return v
	}
	for k, val := range m {
		if val == nil {
			delete(m, k)
			continue
		}
		m[k] = stripNilMapValues(val)
	}
	return m
}
