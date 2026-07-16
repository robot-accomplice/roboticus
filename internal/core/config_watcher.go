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

// ConfigWatcher monitors a config file for changes, validates the result,
// applies it atomically across registered reloaders, and rolls back the
// entire batch on any single failure. Events are emitted to the canonical
// engine events.Hub so dashboard / websocket / audit surfaces can react.
type ConfigWatcher struct {
	filePath  string
	hub       *events.Hub
	pollDelay time.Duration // file-content poll; default 5s

	mu              sync.RWMutex
	current         *Config
	lastContentHash [32]byte
	reloaders       []namedReloader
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

// NewConfigWatcher creates a watcher with a 5-second poll cycle.
// Use Register before calling Load to attach component reloaders.
func NewConfigWatcher(filePath string, hub *events.Hub) *ConfigWatcher {
	return &ConfigWatcher{
		filePath:  filePath,
		hub:       hub,
		pollDelay: 5 * time.Second,
	}
}

// PollInterval overrides the default 5-second poll delay. Useful in tests.
func (w *ConfigWatcher) PollInterval(d time.Duration) {
	if d > 0 {
		w.pollDelay = d
	}
}

// Register adds a named component that will receive ApplyConfig calls on
// every accepted reload. Reloaders are applied in registration order and
// rolled back in reverse order.
func (w *ConfigWatcher) Register(name string, r ComponentConfigReloader) {
	if name == "" || r == nil {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.reloaders = append(w.reloaders, namedReloader{name: name, impl: r})
}

// Load loads the initial config synchronously and starts the background
// polling goroutine. Returns the first error from initial parsing or
// validation.
func (w *ConfigWatcher) Load(ctx context.Context) error {
	cfg, err := LoadEffectiveConfigFromFile(w.filePath)
	if err != nil {
		return fmt.Errorf("initial config load: %w", err)
	}
	cfg.NormalizePaths()

	if err := cfg.Validate(); err != nil {
		return fmt.Errorf("initial config validation: %w", err)
	}

	w.mu.Lock()
	w.current = &cfg
	if h, err := hashConfigFile(w.filePath); err == nil {
		w.lastContentHash = h
	}
	reloaders := make([]namedReloader, len(w.reloaders))
	copy(reloaders, w.reloaders)
	w.mu.Unlock()

	for _, nr := range reloaders {
		if err := nr.impl.ApplyConfig(ctx, nil, &cfg); err != nil {
			return fmt.Errorf("initial apply %s: %w", nr.name, err)
		}
	}

	// Emit initial-loaded event.
	if w.hub != nil {
		w.hub.Publish(events.ConfigFileChanged, events.ConfigChangePayload{
			Timestamp:   time.Now().Unix(),
			Status:      events.StatusApplied,
			NewSnapshot: &cfg,
			Fields:      []string{"*"},
		})
	}

	go w.pollLoop(ctx)
	return nil
}

// Watch seeds the watcher with an already-loaded boot config and starts the
// background poll loop WITHOUT re-reading the file or re-applying reloaders.
// This is the daemon wiring entry point: the boot path loads config through
// viper (env/flag overlays a plain file read cannot reproduce) and constructs
// every subsystem from it, so re-applying the initial config would be
// redundant and a file re-read would silently drop boot-time overlays. Those
// overlays remain authoritative until the file actually changes on disk, at
// which point the file (plus provider merges) becomes the live source of
// truth.
func (w *ConfigWatcher) Watch(ctx context.Context, initial *Config) {
	if initial == nil {
		return
	}
	w.mu.Lock()
	w.current = initial
	if h, err := hashConfigFile(w.filePath); err == nil {
		w.lastContentHash = h
	}
	w.mu.Unlock()
	go w.pollLoop(ctx)
}

// Current returns the last successfully applied config, safe for concurrent
// access.
func (w *ConfigWatcher) Current() *Config {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.current
}

// pollLoop is the background goroutine that checks the file's content hash on a
// ticker and triggers a reload when the file changes.
func (w *ConfigWatcher) pollLoop(ctx context.Context) {
	ticker := time.NewTicker(w.pollDelay)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			hash, err := hashConfigFile(w.filePath)
			if err != nil {
				// File disappeared or is inaccessible — wait for next tick.
				w.emitError("config_file_read", fmt.Sprintf("cannot read config file: %v", err))
				continue
			}
			w.mu.RLock()
			lastHash := w.lastContentHash
			w.mu.RUnlock()
			if hash == lastHash {
				continue
			}

			w.mu.Lock()
			w.lastContentHash = hash
			w.mu.Unlock()

			w.emitEvent(events.ConfigFileChanged, events.ConfigChangePayload{
				Timestamp: time.Now().Unix(),
				Status:    events.StatusFileDetected,
			})

			if err := w.reloadFromDisk(ctx); err != nil {
				w.emitError("config_reload", err.Error())
			}
		}
	}
}

// reloadFromDisk reads the file, validates, applies across reloaders, and
// rolls back on failure.
func (w *ConfigWatcher) reloadFromDisk(ctx context.Context) error {
	w.mu.RLock()
	oldCfg := w.current
	w.mu.RUnlock()

	// 1. Load with boot-path parity (provider pack + bundled defaults), so a
	// reload cannot strip merge-supplied behavior flags the running daemon
	// was booted with (e.g. reject_required_tool_choice on local providers).
	newCfg, err := LoadEffectiveConfigFromFile(w.filePath)
	if err != nil {
		return fmt.Errorf("load new config: %w", err)
	}
	newCfg.NormalizePaths()

	// 2. Validate.
	if err := newCfg.Validate(); err != nil {
		w.emitEvent(events.ConfigValidateFailed, events.ConfigChangePayload{
			Timestamp:   time.Now().Unix(),
			Status:      events.StatusValidationFailed,
			Error:       err.Error(),
			OldSnapshot: oldCfg,
			NewSnapshot: &newCfg,
		})
		return fmt.Errorf("config validation failed: %w", err)
	}

	// 3. Build change metadata.
	fields := changedFields(oldCfg, &newCfg)

	// 4. Apply to reloaders in registration order.
	w.mu.RLock()
	reloaders := make([]namedReloader, len(w.reloaders))
	copy(reloaders, w.reloaders)
	w.mu.RUnlock()

	var applied int
	for _, nr := range reloaders {
		if err := nr.impl.ApplyConfig(ctx, oldCfg, &newCfg); err != nil {
			// 5. Rollback — call ApplyConfig with swapped args on every
			// reloader that was already applied.
			w.rollback(ctx, reloaders[:applied], &newCfg, oldCfg)

			w.emitEvent(events.ConfigChangeFailed, events.ConfigChangePayload{
				Timestamp:   time.Now().Unix(),
				Status:      events.StatusRolledBack,
				Fields:      fields,
				Error:       fmt.Sprintf("reloader %s rejected: %v", nr.name, err),
				OldSnapshot: oldCfg,
				NewSnapshot: &newCfg,
			})
			return fmt.Errorf("reloader %s: %w", nr.name, err)
		}
		applied++
	}

	// 6. Commit.
	w.mu.Lock()
	w.current = &newCfg
	w.mu.Unlock()

	// 7. Report what actually happened, not merely what changed.
	//
	// This used to emit a bare StatusApplied listing every changed section, while only one
	// reloader existed: an operator tightening cors.allowed_origins was told "applied" and kept
	// running the old value until they restarted. The daemon was reporting success it had not
	// delivered. Now the changed knobs are partitioned against what the registered reloaders
	// genuinely own, and anything unowned is named as restart-required.
	var owned []string
	for _, nr := range reloaders {
		owned = append(owned, nr.impl.OwnedConfigFields()...)
	}
	appliedPaths, restartRequired := partitionByOwnership(changedLeafPaths(oldCfg, &newCfg), owned)

	status := events.StatusApplied
	switch {
	case len(restartRequired) > 0 && len(appliedPaths) > 0:
		status = events.StatusPartiallyApplied
	case len(restartRequired) > 0:
		status = events.StatusRestartRequired
	}

	w.emitEvent(events.ConfigChanged, events.ConfigChangePayload{
		Timestamp:       time.Now().Unix(),
		Status:          status,
		Fields:          fields,
		Applied:         appliedPaths,
		RestartRequired: restartRequired,
		OldSnapshot:     oldCfg,
		NewSnapshot:     &newCfg,
	})

	return nil
}

// rollback calls ApplyConfig with swapped arguments so each reloader can
// undo the just-applied change. Errors are emitted as events but do not
// terminate the rollback — we want to undo as much as possible.
func (w *ConfigWatcher) rollback(ctx context.Context, reloaders []namedReloader, badNew, rollbackTo *Config) {
	// Roll back in reverse order.
	for i := len(reloaders) - 1; i >= 0; i-- {
		nr := reloaders[i]
		if err := nr.impl.ApplyConfig(ctx, badNew, rollbackTo); err != nil {
			w.emitError("rollback_failure",
				fmt.Sprintf("rollback failed for component %s: %v", nr.name, err))
		}
	}
}

// emitEvent publishes to the hub when non-nil.
func (w *ConfigWatcher) emitEvent(eventType string, payload events.ConfigChangePayload) {
	if w.hub == nil {
		return
	}
	w.hub.Publish(eventType, payload)
}

// emitError publishes an error-level event.
func (w *ConfigWatcher) emitError(source, msg string) {
	if w.hub == nil {
		return
	}
	w.hub.Publish(events.ConfigChangeFailed, events.ConfigChangePayload{
		Timestamp: time.Now().Unix(),
		Status:    events.StatusRolledBack,
		Error:     msg,
	})
}

// changedFields returns the names of the config SECTIONS that differ, derived from
// changedLeafPaths so it can never drift behind Config again.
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
