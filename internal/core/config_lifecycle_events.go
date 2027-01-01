package core

import (
	"time"

	"roboticus/internal/events"
)

// Event emission for the config lifecycle: the one place a mutation attempt becomes a
// published event and a persisted audit record.
//
// Split out of config_lifecycle.go, which owns the load -> validate -> apply -> rollback
// pipeline and had grown past the 500-line cap. The seam is responsibility rather than
// size: the pipeline decides WHAT happened, this file decides HOW it is recorded, and the
// failure-stage contract lives entirely on this side of it.

// emitConfigChangeEvent publishes through the hub AND persists through the
// change store in a single call. It replaces the old emitEvent + emitToChangeStore
// two-step so every mutation path records both halves without duplicating logic.
func (l *ConfigLifecycle) emitConfigChangeEvent(eventType string, payload events.ConfigChangePayload, source ConfigChangeSource, path string) {
	l.hubMu.RLock()
	hub := l.hub
	l.hubMu.RUnlock()

	l.mu.RLock()
	store := l.changeStore
	l.mu.RUnlock()

	EmitConfigChangeEvent(hub, eventType, payload, store, source, path)
}

// emitError publishes an error-level event through hub and store.
// The stage is carried as a typed field. Without it the four call sites reaching here
// (config_file_read, config_reload, file_revert_failure, rollback_failure) are
// indistinguishable once written, and the audit record the dashboard reads says only that
// something failed.
//
// It is deliberately NOT the path argument. That lands in ConfigChangeRecord.SourceFile,
// documented as the config file that was the target and rendered as one, so a stage there
// would show operators "source_file: rollback_failure" as though it were a filename. None
// of these failures has a target file; a rollback failure is not about a path.
//
// The parameter is named stage rather than source because emitConfigChangeEvent takes a
// real `source ConfigChangeSource` two arguments along, and that collision is what made
// passing one for the other look natural.
func (l *ConfigLifecycle) emitError(stage events.FailureStage, msg string) {
	l.emitFailure(stage, events.ConfigChangeFailed, events.ConfigChangePayload{
		Timestamp: time.Now().Unix(),
		Status:    events.StatusRolledBack,
		Error:     msg,
	}, SourceFilePoll, "")
}

// emitFailure is the ONLY path by which a failure event may be emitted, and the stage is
// a required argument rather than a field a payload literal may or may not set.
//
// That is the whole design. Setting FailureStage at each site would have worked for the
// sites that exist today and done nothing about the next one: a protection applied where
// the author is looking cannot see its siblings, and this record has already been through
// that once. Making the stage a parameter means a new failure site does not compile
// without deciding what failed, which is a stronger guarantee than remembering to fill in
// a field. TestFailureEventsAlwaysNameTheirStage catches anyone routing around it.
func (l *ConfigLifecycle) emitFailure(
	stage events.FailureStage,
	eventType string,
	payload events.ConfigChangePayload,
	source ConfigChangeSource,
	path string,
) {
	payload.FailureStage = stage
	l.emitConfigChangeEvent(eventType, payload, source, path)
}
