package keystore

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/rs/zerolog/log"
)

// AuditEvent records a keystore operation for the audit trail.
// Matches the Rust reference's append_audit_event() pattern.
type AuditEvent struct {
	Op        string          `json:"op"`  // "set", "delete", "get", "save", "rekey", "initialize"
	Key       string          `json:"key"` // secret name (never the value)
	Timestamp time.Time       `json:"timestamp"`
	Metadata  json.RawMessage `json:"metadata,omitempty"`
}

// auditLog is the in-memory audit trail. Protected by the Keystore's mu lock.
// Not exported — access via Keystore.AuditLog().
type auditLog struct {
	events []AuditEvent
}

// auditLogPath returns the append-only JSONL audit file path alongside ks.path,
// or "" for purely in-memory keystores with no backing path.
func (ks *Keystore) auditLogPath() string {
	p := strings.TrimSpace(ks.path)
	if p == "" {
		return ""
	}
	base := strings.TrimSuffix(p, filepath.Ext(p))
	return base + ".audit.jsonl"
}

// loadAuditLog loads previously persisted audit events from disk, if present.
// Must be called during OpenKeystore before concurrent access begins.
func (ks *Keystore) loadAuditLog() {
	p := ks.auditLogPath()
	if p == "" {
		return
	}
	f, err := os.Open(p)
	if err != nil {
		if !os.IsNotExist(err) {
			log.Warn().Err(err).Str("path", p).Msg("keystore: failed to open audit log")
		}
		return
	}
	defer func() { _ = f.Close() }()

	var loaded []AuditEvent
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var ev AuditEvent
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			log.Warn().Err(err).Str("path", p).Msg("keystore: skipping malformed audit log line")
			continue
		}
		loaded = append(loaded, ev)
	}
	if err := scanner.Err(); err != nil {
		log.Warn().Err(err).Str("path", p).Msg("keystore: error reading audit log")
	}
	if len(loaded) > 0 {
		ks.audit = &auditLog{events: loaded}
	}
}

// appendAuditEvent records an operation in the audit log and appends it to disk
// when the keystore has a backing path so audit events survive restarts.
// Must be called while holding the Keystore's write lock.
func (ks *Keystore) appendAuditEvent(op, key string, meta map[string]interface{}) {
	var metaJSON json.RawMessage
	if meta != nil {
		if data, err := json.Marshal(meta); err == nil {
			metaJSON = data
		}
	}
	if ks.audit == nil {
		ks.audit = &auditLog{}
	}
	ev := AuditEvent{
		Op:        op,
		Key:       key,
		Timestamp: time.Now().UTC(),
		Metadata:  metaJSON,
	}
	ks.audit.events = append(ks.audit.events, ev)
	ks.persistAuditEvent(ev)
}

func (ks *Keystore) persistAuditEvent(ev AuditEvent) {
	p := ks.auditLogPath()
	if p == "" {
		return
	}
	if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
		log.Warn().Err(err).Str("path", p).Msg("keystore: failed to create audit log directory")
		return
	}
	line, err := json.Marshal(ev)
	if err != nil {
		log.Warn().Err(err).Str("path", p).Msg("keystore: failed to marshal audit event")
		return
	}
	line = append(line, '\n')
	f, err := os.OpenFile(p, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		log.Warn().Err(err).Str("path", p).Msg("keystore: failed to open audit log for append")
		return
	}
	if _, err := f.Write(line); err != nil {
		log.Warn().Err(err).Str("path", p).Msg("keystore: failed to write audit event")
	}
	if err := f.Close(); err != nil {
		log.Warn().Err(err).Str("path", p).Msg("keystore: failed to close audit log")
	}
}

// AuditLog returns a copy of the audit trail.
func (ks *Keystore) AuditLog() []AuditEvent {
	ks.mu.RLock()
	defer ks.mu.RUnlock()
	if ks.audit == nil {
		return nil
	}
	out := make([]AuditEvent, len(ks.audit.events))
	copy(out, ks.audit.events)
	return out
}
