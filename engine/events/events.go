package events

import (
	"context"
	"sync"
)

// Config lifecycle event types emitted by core.ConfigWatcher.
const (
	ConfigFileChanged    = "config.file_changed"
	ConfigValidateFailed = "config.validate_failed"
	ConfigChangeFailed   = "config.change_failed"
	ConfigChanged        = "config.changed"
)

// ChangeStatus classifies a config reload attempt.
type ChangeStatus string

const (
	StatusFileDetected     ChangeStatus = "file_detected"
	StatusValidationFailed ChangeStatus = "validation_failed"
	StatusRolledBack       ChangeStatus = "rolled_back"
	StatusApplied          ChangeStatus = "applied"
	// StatusPartiallyApplied: some changed knobs were live-applied and others need a restart.
	// StatusRestartRequired: the config is valid and loaded, but NOTHING changed took effect yet.
	// Both exist because reporting a bare "applied" for a change no reloader delivers is the
	// daemon claiming success it did not deliver.
	StatusPartiallyApplied ChangeStatus = "partially_applied"
	StatusRestartRequired  ChangeStatus = "restart_required"
)

// ConfigChangePayload is the structured payload for config lifecycle events.
// Snapshots are opaque to avoid an import cycle with internal/core.
// FailureStage names WHICH step of the config lifecycle failed. A ConfigChangeFailed
// event without it says only that something failed, which is what the audit record
// carried: four distinct failures, indistinguishable once written.
//
// It is a typed field rather than a prefix on Error because the stage is structured state
// the emitter already knows, and prose that has to be parsed back out is the shape this
// codebase has been bitten by (a result type with no outcome field forced every downstream
// truth-check into string matching). It is also not the path argument, which lands in
// ConfigChangeRecord.SourceFile and means the config file that was the target: none of
// these failures has one, and a rollback failure is not about a path.
//
// The zero value is the empty string and means "not a staged failure", which is the
// ordinary case for every non-failure event. Absent, rather than unknown and assumed fine.
type FailureStage string

const (
	// StageConfigFileRead: the watcher could not read the config file at all.
	StageConfigFileRead FailureStage = "config_file_read"
	// StageConfigReload: the file was read, and reloading it failed.
	StageConfigReload FailureStage = "config_reload"
	// StageFileRevertFailure: a rejected config could not be reverted on disk, so the file
	// and the running config now disagree.
	StageFileRevertFailure FailureStage = "file_revert_failure"
	// StageRollbackFailure: the in-memory rollback itself failed, which is the worst of
	// these because the daemon is left running a config nobody chose.
	StageRollbackFailure FailureStage = "rollback_failure"
	// StageConfigParse: the file was readable and did not parse into a config. Distinct
	// from StageConfigFileRead, which is not getting the bytes at all.
	StageConfigParse FailureStage = "config_parse"
	// StageConfigValidate: it parsed, and Validate rejected the result.
	StageConfigValidate FailureStage = "config_validate"
	// StageReloaderApply: a registered reloader refused the new config, which is what
	// triggers rollback of every reloader already applied.
	StageReloaderApply FailureStage = "reloader_apply"
)

type ConfigChangePayload struct {
	Timestamp int64        `json:"timestamp"`
	Status    ChangeStatus `json:"status"`
	Error     string       `json:"error,omitempty"`
	// FailureStage is set only on failure events. See FailureStage.
	FailureStage FailureStage `json:"failure_stage,omitempty"`
	Fields       []string     `json:"fields,omitempty"`
	// Applied lists the dotted config paths a registered reloader genuinely live-applied.
	// RestartRequired lists the paths that changed but need a daemon restart to take effect.
	// Fields stays the coarse list of changed SECTIONS; these two say what actually happened.
	Applied         []string `json:"applied,omitempty"`
	RestartRequired []string `json:"restart_required,omitempty"`
	OldSnapshot     any      `json:"old_snapshot,omitempty"`
	NewSnapshot     any      `json:"new_snapshot,omitempty"`
}

// Event is a typed publish unit delivered to hub subscribers.
type Event struct {
	Type    string
	Payload any
}

// HandlerFunc receives published events. Errors are ignored by the hub; handlers
// should log or record failures themselves.
type HandlerFunc func(ctx context.Context, e Event) error

// Hub is the canonical in-process pub/sub surface for engine-level events.
// Dashboard, websocket, and audit adapters subscribe here.
type Hub struct {
	mu   sync.RWMutex
	subs map[string][]HandlerFunc
}

// NewHub creates an empty event hub.
func NewHub() *Hub {
	return &Hub{subs: make(map[string][]HandlerFunc)}
}

// SubscribeFunc registers a handler for a specific event type.
func (h *Hub) SubscribeFunc(eventType string, fn HandlerFunc) {
	if h == nil || eventType == "" || fn == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.subs[eventType] = append(h.subs[eventType], fn)
}

// Publish synchronously delivers an event to all handlers registered for its type.
func (h *Hub) Publish(eventType string, payload any) {
	if h == nil || eventType == "" {
		return
	}
	h.mu.RLock()
	handlers := append([]HandlerFunc(nil), h.subs[eventType]...)
	h.mu.RUnlock()

	e := Event{Type: eventType, Payload: payload}
	ctx := context.Background()
	for _, fn := range handlers {
		_ = fn(ctx, e)
	}
}
