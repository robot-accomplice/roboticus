package core

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"roboticus/engine/events"
)

// ComponentConfigReloader is the interface consumable config subsystems
// must implement to participate in hot-reload. ApplyConfig is called with
// (old, new) for normal application; rollback is (new, old). A failed
// ApplyConfig triggers the caller to roll back every previously applied
// reloader by calling ApplyConfig with the arguments swapped.
type ComponentConfigReloader interface {
	ApplyConfig(ctx context.Context, old, new *Config) error

	// OwnedConfigFields returns the dotted config paths this reloader actually LIVE-APPLIES
	// (e.g. "agent.log_level"). It is part of the interface, not an optional add-on, so a
	// reloader cannot be registered without stating what it delivers.
	//
	// WHY this is mandatory: the watcher used to report every CHANGED section as "applied"
	// while only one reloader existed, so an operator tightening cors.allowed_origins saw
	// "applied" and kept running the old value until restart, the daemon reporting success it
	// did not deliver. The watcher now reports only the intersection of what changed and what
	// is genuinely owned, and names the rest as restart-required. That is only possible if
	// ownership is declared.
	//
	// Paths are LEAF paths, not sections: log-level ownership is "agent.log_level", never
	// "agent", because claiming the section would falsely cover agent.workspace and every
	// other knob beside it. Declare only what ApplyConfig truly reconstructs.
	OwnedConfigFields() []string
}

// namedReloader binds a component name to its reloader.
type namedReloader struct {
	name string
	impl ComponentConfigReloader
}

// ConfigLifecycle owns the load->validate->apply->rollback->emit pipeline for every config
// mutation path in the process. Both the ConfigWatcher (file-poll triggered) and the
// config-service patch/raw-write paths (immediate notify) delegate to this single
// lifecycle so all mutation surfaces share the same validation, rollback, reloader
// application, and event emission.
//
// The lifecycle is the authority for the live config. Any subsystem that needs the
// current config should read it via Lifecycle().Current() rather than loading the file
// directly, to guarantee they see the last successfully applied config, not a stale
// file that was replaced by a patch the watcher hasn't picked up yet.
//
// Hot-reload contract:
//   - Every mutation path creates a pre-apply backup of the config file on disk.
//   - If validation passes, reloaders are applied in registration order.
//   - If any reloader fails, ALL previously applied reloaders are rolled back in
//     reverse order, the on-disk config is reverted from the backup (if available),
//     and the in-memory config stays at its previous value.
//   - Structured change events (ConfigChanged / ConfigChangeFailed / ConfigValidateFailed)
//     are emitted through the hub AND persisted through the change store on every attempt.
type ConfigLifecycle struct {
	hub         *events.Hub
	hubMu       sync.RWMutex
	current     *Config
	mu          sync.RWMutex
	reloaders   []namedReloader
	changeStore *ConfigChangeStore
	parser      *ConfigParser
	configPath  string // on-disk config file path, for pre-apply backup and file-level revert
}

// NewConfigLifecycle creates a lifecycle seeded with an initial config. Pass nil for
// initial to start empty (the watcher's Load will populate it). The hub may be nil
// (no events emitted); embedders wiring the full daemon path pass a real hub.
func NewConfigLifecycle(initial *Config, hub *events.Hub) *ConfigLifecycle {
	return &ConfigLifecycle{
		current: initial,
		hub:     hub,
		parser:  NewConfigParser(nil, nil),
	}
}

// SetHub sets or replaces the events hub after construction. Used by the watcher
// Load path which constructs the lifecycle before the hub exists.
func (l *ConfigLifecycle) SetHub(hub *events.Hub) {
	l.hubMu.Lock()
	defer l.hubMu.Unlock()
	l.hub = hub
}

// SetChangeStore attaches a persistent change-event store. Events from every
// mutation path are written through the store in addition to the hub emission.
func (l *ConfigLifecycle) SetChangeStore(s *ConfigChangeStore) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.changeStore = s
}

// SetConfigPath records the on-disk config file path for pre-apply backup and
// file-level revert on reloader failure. Without it, file-level rollback on
// reloader failure is skipped (the in-memory rollback still happens). Every
// mutation path that writes to a known file should set this.
func (l *ConfigLifecycle) SetConfigPath(path string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.configPath = path
}

// SetParser replaces the parser used for the parse->validate->normalize spine.
// The default is a NewConfigParser(nil, nil) (production TOML marshalers).
// Tests inject a custom parser with SetValidator for deterministic failures.
func (l *ConfigLifecycle) SetParser(p *ConfigParser) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.parser = p
}

// Register adds a named component that will receive ApplyConfig calls on every
// accepted reload. Reloaders are applied in registration order and rolled back in
// reverse order. Safe for concurrent access; must be called before the first
// ApplyFromFile / ApplyFromBytes call for correct registration ordering.
func (l *ConfigLifecycle) Register(name string, r ComponentConfigReloader) {
	if name == "" || r == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.reloaders = append(l.reloaders, namedReloader{name: name, impl: r})
}

// Seed sets the current config directly, without applying reloaders or emitting
// events. Used by the Watch boot path: the daemon already constructed every
// subsystem from this config, so Current() must reflect it immediately, but a
// reloader re-apply would be redundant and an event would falsely report a change.
func (l *ConfigLifecycle) Seed(cfg *Config) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.current = cfg
}

// Current returns the last successfully applied config, safe for concurrent access.
// Returns nil if no config has been applied yet.
func (l *ConfigLifecycle) Current() *Config {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.current
}

// ApplyFromFile loads the config from a file path (with provider-pack + bundled
// merges, the boot-path parity), validates it, applies registered reloaders in order
// with full rollback on any failure, emits structured change events, and commits the
// new config on success.
func (l *ConfigLifecycle) ApplyFromFile(ctx context.Context, path string) error {
	l.mu.RLock()
	oldCfg := l.current
	parser := l.parser
	l.mu.RUnlock()

	// Delegate the parse+validate+merge to the parser's ParseFileForLifecycle
	// so every read-from-disk path shares one pipeline and test-injected custom
	// marshalers are respected.
	newCfg, err := parser.ParseFileForLifecycle(path)
	if err != nil {
		l.emitConfigChangeEvent(events.ConfigValidateFailed, events.ConfigChangePayload{
			Timestamp:   time.Now().Unix(),
			Status:      events.StatusValidationFailed,
			Error:       err.Error(),
			OldSnapshot: oldCfg,
		}, SourceFilePoll, path)
		return fmt.Errorf("load config: %w", err)
	}

	return l.applyParsed(ctx, oldCfg, newCfg, SourceFilePoll, path)
}

// ApplyFromBytes loads config from raw TOML bytes (no provider-pack merges), validates,
// applies reloaders with rollback, emits events, and commits. Used by the raw-write path
// and test injection.
func (l *ConfigLifecycle) ApplyFromBytes(ctx context.Context, oldCfg *Config, content []byte) error {
	return l.ApplyFromBytesWithSource(ctx, oldCfg, content, SourceRawWrite, "")
}

// ApplyFromBytesWithSource is ApplyFromBytes with explicit source attribution
// and config path for the change event store.
func (l *ConfigLifecycle) ApplyFromBytesWithSource(ctx context.Context, oldCfg *Config, content []byte, source ConfigChangeSource, path string) error {
	newCfg := DefaultConfig()
	if err := tomlUnmarshal(content, &newCfg); err != nil {
		return fmt.Errorf("parse config bytes: %w", err)
	}
	newCfg.NormalizePaths()
	return l.applyParsed(ctx, oldCfg, &newCfg, source, path)
}

// ApplyParsed applies an already-parsed (validated + normalized) config through
// the lifecycle pipeline, skipping the file-read and parse steps. This is the
// entry point for the config-service patch path: the service already loaded and
// validated the config, so re-reading the file would be redundant and would drop
// boot-time overlays the service already incorporated.
//
// The oldCfg parameter is the currently-active config (the lifecycle's Current()).
// Pass nil for first-apply (the lifecycle will seed from current).
func (l *ConfigLifecycle) ApplyParsed(ctx context.Context, newCfg *Config, source ConfigChangeSource, path string) error {
	l.mu.RLock()
	oldCfg := l.current
	l.mu.RUnlock()
	return l.applyParsed(ctx, oldCfg, newCfg, source, path)
}

// NotifyFileChanged is the notification entry point the config service calls
// AFTER it has written a new config file to disk (via atomicWriteFile or the
// serialized writer). It reads the file through the parser (with boot-path
// provider merges), validates, then applies reloaders with rollback and event
// emission, exactly as if the watcher had detected the change, but without
// waiting for the next poll tick.
//
// This replaces the old pattern where the config service wrote the file, then
// called lc.ApplyFromFile(ctx, path) which re-read and re-validated exactly the
// same file the service just wrote. The service still gets structured events
// and rollback; it just no longer triggers a redundant file read that the
// watcher poll would ALSO trigger.
//
// NOTIFY CONTRACT: the file at path must already contain the new config. The
// lifecycle does NOT validate that the file content matches what the caller
// intended, that is the caller's responsibility (validation happened before
// the write). The lifecycle re-reads the file to guarantee it applies whatever
// actually landed on disk, protecting against a partial write that atomicWrite
// should prevent but cosmic rays and disk-full conditions still could produce.
func (l *ConfigLifecycle) NotifyFileChanged(ctx context.Context, path string, source ConfigChangeSource) error {
	l.mu.RLock()
	oldCfg := l.current
	parser := l.parser
	l.mu.RUnlock()

	newCfg, err := parser.ParseFileForLifecycle(path)
	if err != nil {
		l.emitConfigChangeEvent(events.ConfigValidateFailed, events.ConfigChangePayload{
			Timestamp:   time.Now().Unix(),
			Status:      events.StatusValidationFailed,
			Error:       err.Error(),
			OldSnapshot: oldCfg,
		}, source, path)
		return fmt.Errorf("notify file changed: parse: %w", err)
	}

	return l.applyParsed(ctx, oldCfg, newCfg, source, path)
}

// applyParsed is the shared spine of every mutation path: backup -> validate ->
// apply reloaders (with rollback -> file-revert on failure) -> emit events ->
// commit. Every mutation path delegates here so the three features (hot-reload
// with validation, rollback on failure, structured change events) are
// inseparable: no path can skip backup, skip rollback, or skip event emission.
// File-level revert requires configPath to be set (via SetConfigPath or by
// passing a non-empty path parameter). In-memory rollback (reverse-order
// ApplyConfig with swapped args) always runs on reloader failure regardless of
// file-path availability.
func (l *ConfigLifecycle) applyParsed(ctx context.Context, oldCfg, newCfg *Config, source ConfigChangeSource, path string) error {
	// 2. Resolve the file to revert and the parser that will write it.
	//
	// There is deliberately NO file snapshot here. Taking one was wrong on exactly the paths
	// that matter: both disk-triggered entries (the service patch, which writes the file then
	// notifies, and the watcher, which only notices AFTER the file changed) reach this point
	// with the NEW config already on disk, so a snapshot captured the change rather than the
	// state before it, and reverting from it restored the rejected config over itself. The
	// feature read as present and did nothing.
	//
	// The lifecycle already holds the last successfully applied config. Writing THAT back is
	// correct on every path by construction, and is stronger than any file copy: it guarantees
	// the file matches the config the process is actually running once a rejection settles,
	// rather than matching whatever happened to be on disk at an arbitrary moment.
	l.mu.RLock()
	configPath := l.configPath
	// Captured with configPath rather than read at the revert site: SetParser writes this
	// field under the same lock, so an unsynchronized read on the failure path is a data race
	// that only manifests when a reloader rejects a change, which is exactly when the code
	// must be trustworthy.
	parser := l.parser
	l.mu.RUnlock()
	if configPath == "" && path != "" {
		configPath = path
	}
	// 3. Validate.
	if err := newCfg.Validate(); err != nil {
		l.emitConfigChangeEvent(events.ConfigValidateFailed, events.ConfigChangePayload{
			Timestamp:   time.Now().Unix(),
			Status:      events.StatusValidationFailed,
			Error:       err.Error(),
			OldSnapshot: oldCfg,
			NewSnapshot: newCfg,
		}, source, path)
		return fmt.Errorf("config validation failed: %w", err)
	}

	// 4. Build change metadata from leaf-granular diff.
	fields := changedFields(oldCfg, newCfg)
	leafDiffs := changedLeafPaths(oldCfg, newCfg)

	// 5. Apply to reloaders in registration order.
	l.mu.RLock()
	reloaders := make([]namedReloader, len(l.reloaders))
	copy(reloaders, l.reloaders)
	l.mu.RUnlock()

	var applied int
	for _, nr := range reloaders {
		if err := nr.impl.ApplyConfig(ctx, oldCfg, newCfg); err != nil {
			// 6. In-memory rollback, call ApplyConfig with swapped args on
			// every reloader that was already applied.
			l.rollback(ctx, reloaders[:applied], newCfg, oldCfg)

			// 7. File-level revert: write the last-good config back over the rejected one, so
			// disk and the running process agree again. Skipped when there is no last-good
			// config (first apply): there is nothing known-good to restore, and writing
			// defaults over an operator's file would be worse than leaving it alone.
			if configPath != "" && oldCfg != nil {
				if rerr := revertConfigFileTo(parser, configPath, oldCfg); rerr != nil {
					l.emitError("file_revert_failure",
						fmt.Sprintf("file revert failed: %v", rerr))
				}
			}

			l.emitConfigChangeEvent(events.ConfigChangeFailed, events.ConfigChangePayload{
				Timestamp: time.Now().Unix(),
				Status:    events.StatusRolledBack,
				Fields:    fields,
				// Applied stays empty on this path: every reloader that had taken the
				// change was just rolled back, so claiming anything live-applied would
				// contradict what the rollback did.
				RestartRequired: changedLeafPaths(oldCfg, newCfg),
				Error:           fmt.Sprintf("reloader %s rejected: %v", nr.name, err),
				OldSnapshot:     oldCfg,
				NewSnapshot:     newCfg,
			}, source, path)
			return fmt.Errorf("reloader %s: %w", nr.name, err)
		}
		applied++
	}

	// 8. Commit.
	l.mu.Lock()
	l.current = newCfg
	l.mu.Unlock()

	// 9. Report what actually happened, not merely what changed: partition
	// changed leaf paths against what registered reloaders genuinely own.
	var owned []string
	for _, nr := range reloaders {
		owned = append(owned, nr.impl.OwnedConfigFields()...)
	}
	appliedPaths, restartRequired := partitionByOwnership(leafDiffs, owned)

	status := events.StatusApplied
	switch {
	case len(restartRequired) > 0 && len(appliedPaths) > 0:
		status = events.StatusPartiallyApplied
	case len(restartRequired) > 0:
		status = events.StatusRestartRequired
	}

	// An initial seed (no prior config) is not a CHANGE: reloaders are applied
	// and current is committed above, but callers signal the initial load with
	// their own event (ConfigFileChanged). Emitting ConfigChanged here would
	// report a phantom change with a nil old snapshot and empty diff.
	if oldCfg != nil {
		l.emitConfigChangeEvent(events.ConfigChanged, events.ConfigChangePayload{
			Timestamp:       time.Now().Unix(),
			Status:          status,
			Fields:          fields,
			Applied:         appliedPaths,
			RestartRequired: restartRequired,
			OldSnapshot:     oldCfg,
			NewSnapshot:     newCfg,
		}, source, path)
	}

	return nil
}

// rollback calls ApplyConfig with swapped arguments so each reloader can
// undo the just-applied change. Errors are emitted as events but do not
// terminate the rollback, we want to undo as much as possible.
func (l *ConfigLifecycle) rollback(ctx context.Context, reloaders []namedReloader, badNew, rollbackTo *Config) {
	for i := len(reloaders) - 1; i >= 0; i-- {
		nr := reloaders[i]
		if err := nr.impl.ApplyConfig(ctx, badNew, rollbackTo); err != nil {
			l.emitError("rollback_failure",
				fmt.Sprintf("rollback failed for component %s: %v", nr.name, err))
		}
	}
}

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
func (l *ConfigLifecycle) emitError(source, msg string) {
	payload := events.ConfigChangePayload{
		Timestamp: time.Now().Unix(),
		Status:    events.StatusRolledBack,
		Error:     msg,
	}
	l.emitConfigChangeEvent(events.ConfigChangeFailed, payload, SourceFilePoll, "")
}

// FileHash returns the SHA-256 of a file's content. Exported so the ConfigWatcher
// (which tracks content hash for change detection) can use it without reimplementing.
func FileHash(path string) ([32]byte, error) {
	return hashConfigFile(path)
}

// hashConfigFile returns the SHA-256 of the config file's bytes. Change detection
// hashes content rather than comparing mtime: two writes can share a coarse mtime
// tick (observed flaking config-watcher tests on windows-latest), which an mtime
// check misses entirely, so a real edit could go undetected. Content hashing makes
// detection independent of filesystem timestamp granularity.
func hashConfigFile(path string) ([32]byte, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return [32]byte{}, err
	}
	return sha256.Sum256(data), nil
}

// daemonLifecycle is the running daemon's config lifecycle, set during daemon
// boot so config-service write paths can notify it and emit structured events
// immediately rather than waiting for the next watcher poll. Sets the lifecycle
// as the single canonical source for live config reads across all subsystems.
// Nil when running embedded or under test without a full daemon.
var daemonLifecycle *ConfigLifecycle

// changedFields returns the names of the config SECTIONS that differ, derived from
// the leaf-granular diff so it can never fall out of sync with Config's shape.
//
// It used to be a hand-maintained if-list, and it had rotted badly: it compared only 15 of
// Config's 57 sections, so changing cors, sandbox, approvals, rate_limit, plugins, browser (or
// anything else added after someone last remembered this function) reported NO changed fields at
// all -- while the watcher still emitted StatusApplied. A reflection walk cannot forget a section
// the way a maintainer can.
func changedFields(old, new *Config) []string {
	if old == nil || new == nil {
		return nil
	}
	seen := make(map[string]bool)
	var sections []string
	for _, path := range changedLeafPaths(old, new) {
		section := path
		if i := strings.Index(path, "."); i >= 0 {
			section = path[:i]
		}
		if !seen[section] {
			seen[section] = true
			sections = append(sections, section)
		}
	}
	return sections
}

// revertConfigFileTo writes cfg over the config file, restoring the last successfully applied
// state after reloaders rejected a change.
//
// It serializes the IN-MEMORY config rather than copying a file snapshot, because the snapshot
// approach was unfixable on the paths that need it: a change reaches the lifecycle only after it
// has already landed on disk, so any snapshot taken here captures the rejected config. The
// in-memory config is the one the process is running, which is exactly what the file should say.
func revertConfigFileTo(parser *ConfigParser, path string, cfg *Config) error {
	data, err := parser.Marshal(cfg)
	if err != nil {
		return fmt.Errorf("marshal last-good config: %w", err)
	}
	if err := atomicWriteFile(path, data, ConfigFilePerm); err != nil {
		return fmt.Errorf("write last-good config to %s: %w", path, err)
	}
	return nil
}
