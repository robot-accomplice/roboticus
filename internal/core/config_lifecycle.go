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
	// "applied" and kept running the old value until restart — the daemon reporting success it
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

// ConfigLifecycle owns the load→validate→apply→rollback→emit pipeline for every config
// mutation path in the process. Both the ConfigWatcher (file-poll triggered) and the
// config-service patch/raw-write paths (immediate notify) delegate to this single
// lifecycle so all mutation surfaces share the same validation, rollback, reloader
// application, and event emission.
//
// The lifecycle is the authority for the live config. Any subsystem that needs the
// current config should read it via Lifecycle().Current() rather than loading the file
// directly, to guarantee they see the last successfully applied config — not a stale
// file that was replaced by a patch the watcher hasn't picked up yet.
type ConfigLifecycle struct {
	hub       *events.Hub
	hubMu     sync.RWMutex
	current   *Config
	mu        sync.RWMutex
	reloaders []namedReloader
}

// NewConfigLifecycle creates a lifecycle seeded with an initial config. Pass nil for
// initial to start empty (the watcher's Load will populate it). The hub may be nil
// (no events emitted); embedders wiring the full daemon path pass a real hub.
func NewConfigLifecycle(initial *Config, hub *events.Hub) *ConfigLifecycle {
	return &ConfigLifecycle{
		current: initial,
		hub:     hub,
	}
}

// SetHub sets or replaces the events hub after construction. Used by the watcher
// Load path which constructs the lifecycle before the hub exists.
func (l *ConfigLifecycle) SetHub(hub *events.Hub) {
	l.hubMu.Lock()
	defer l.hubMu.Unlock()
	l.hub = hub
}

// Register adds a named component that will receive ApplyConfig calls on every
// accepted reload. Reloaders are applied in registration order and rolled back in
// reverse order. Safe for concurrent access; must be called before the first
// ApplyFromFile / NotifyFileChanged call for correct registration ordering.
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
	l.mu.RUnlock()

	// 1. Load with boot-path parity so a reload cannot strip merge-supplied
	// behavior flags the running daemon was booted with.
	newCfg, err := LoadEffectiveConfigFromFile(path)
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}
	newCfg.NormalizePaths()

	return l.applyParsed(ctx, oldCfg, &newCfg)
}

// ApplyFromBytes loads config from raw TOML bytes (no provider-pack merges), validates,
// applies reloaders with rollback, emits events, and commits. Used by the raw-write path
// and test injection.
func (l *ConfigLifecycle) ApplyFromBytes(ctx context.Context, oldCfg *Config, content []byte) error {
	newCfg := DefaultConfig()
	if err := tomlUnmarshal(content, &newCfg); err != nil {
		return fmt.Errorf("parse config bytes: %w", err)
	}
	newCfg.NormalizePaths()
	return l.applyParsed(ctx, oldCfg, &newCfg)
}

// applyParsed is the shared spine of every mutation path: validate → apply reloaders
// (with rollback) → emit events → commit. Callers that need to read the file
// themselves (the watcher's content-hash path) call this directly after loading.
func (l *ConfigLifecycle) applyParsed(ctx context.Context, oldCfg, newCfg *Config) error {
	// 2. Validate.
	if err := newCfg.Validate(); err != nil {
		l.emitEvent(events.ConfigValidateFailed, events.ConfigChangePayload{
			Timestamp:   time.Now().Unix(),
			Status:      events.StatusValidationFailed,
			Error:       err.Error(),
			OldSnapshot: oldCfg,
			NewSnapshot: newCfg,
		})
		return fmt.Errorf("config validation failed: %w", err)
	}

	// 3. Build change metadata from leaf-granular diff.
	fields := changedFields(oldCfg, newCfg)
	leafDiffs := changedLeafPaths(oldCfg, newCfg)

	// 4. Apply to reloaders in registration order.
	l.mu.RLock()
	reloaders := make([]namedReloader, len(l.reloaders))
	copy(reloaders, l.reloaders)
	l.mu.RUnlock()

	var applied int
	for _, nr := range reloaders {
		if err := nr.impl.ApplyConfig(ctx, oldCfg, newCfg); err != nil {
			// 5. Rollback — call ApplyConfig with swapped args on every
			// reloader that was already applied.
			l.rollback(ctx, reloaders[:applied], newCfg, oldCfg)

			l.emitEvent(events.ConfigChangeFailed, events.ConfigChangePayload{
				Timestamp:   time.Now().Unix(),
				Status:      events.StatusRolledBack,
				Fields:      fields,
				Error:       fmt.Sprintf("reloader %s rejected: %v", nr.name, err),
				OldSnapshot: oldCfg,
				NewSnapshot: newCfg,
			})
			return fmt.Errorf("reloader %s: %w", nr.name, err)
		}
		applied++
	}

	// 6. Commit.
	l.mu.Lock()
	l.current = newCfg
	l.mu.Unlock()

	// 7. Report what actually happened, not merely what changed: partition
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
		l.emitEvent(events.ConfigChanged, events.ConfigChangePayload{
			Timestamp:       time.Now().Unix(),
			Status:          status,
			Fields:          fields,
			Applied:         appliedPaths,
			RestartRequired: restartRequired,
			OldSnapshot:     oldCfg,
			NewSnapshot:     newCfg,
		})
	}

	return nil
}

// rollback calls ApplyConfig with swapped arguments so each reloader can
// undo the just-applied change. Errors are emitted as events but do not
// terminate the rollback — we want to undo as much as possible.
func (l *ConfigLifecycle) rollback(ctx context.Context, reloaders []namedReloader, badNew, rollbackTo *Config) {
	for i := len(reloaders) - 1; i >= 0; i-- {
		nr := reloaders[i]
		if err := nr.impl.ApplyConfig(ctx, badNew, rollbackTo); err != nil {
			l.emitError("rollback_failure",
				fmt.Sprintf("rollback failed for component %s: %v", nr.name, err))
		}
	}
}

// emitEvent publishes to the hub when non-nil.
func (l *ConfigLifecycle) emitEvent(eventType string, payload events.ConfigChangePayload) {
	l.hubMu.RLock()
	hub := l.hub
	l.hubMu.RUnlock()
	if hub == nil {
		return
	}
	hub.Publish(eventType, payload)
}

// emitError publishes an error-level event.
func (l *ConfigLifecycle) emitError(source, msg string) {
	l.emitEvent(events.ConfigChangeFailed, events.ConfigChangePayload{
		Timestamp: time.Now().Unix(),
		Status:    events.StatusRolledBack,
		Error:     msg,
	})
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

// SetDaemonLifecycle registers the daemon's shared config lifecycle so
// config-service write paths (ApplyConfigPatch, WriteConfigRaw) can:
//   - emit structured change events immediately after writing
//   - apply registered hot-reloaders without waiting for the next watcher poll
//   - keep the lifecycle as the authority for live config reads
//
// Must be called during daemon boot, before any config writes. Pass nil to
// clear (tests). Use the watcher's Lifecycle() accessor to obtain the instance
// the watcher was constructed with.
func SetDaemonLifecycle(lc *ConfigLifecycle) {
	daemonLifecycle = lc
}

// DaemonLifecycle returns the registered daemon lifecycle, or nil when no
// lifecycle has been set (embedded/test boots). Callers needing the live
// config should read Lifecycle().Current() here rather than loading the file
// directly.
func DaemonLifecycle() *ConfigLifecycle {
	return daemonLifecycle
}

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
