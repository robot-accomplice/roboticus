package core

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"reflect"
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

	w.emitEvent(events.ConfigChanged, events.ConfigChangePayload{
		Timestamp:   time.Now().Unix(),
		Status:      events.StatusApplied,
		Fields:      fields,
		OldSnapshot: oldCfg,
		NewSnapshot: &newCfg,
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

// changedFields performs a shallow top-level field comparison between two
// Config values and returns the names of sections that differ. Fields is
// always populated in order of Config struct fields for deterministic output.
func changedFields(old, new *Config) []string {
	if old == nil || new == nil {
		return nil
	}
	var fields []string
	if !reflect.DeepEqual(old.Agent, new.Agent) {
		fields = append(fields, "agent")
	}
	if !reflect.DeepEqual(old.Server, new.Server) {
		fields = append(fields, "server")
	}
	if !reflect.DeepEqual(old.Database, new.Database) {
		fields = append(fields, "database")
	}
	if !reflect.DeepEqual(old.Models, new.Models) {
		fields = append(fields, "models")
	}
	if old.ProvidersFile != new.ProvidersFile {
		fields = append(fields, "providers_file")
	}
	if !reflect.DeepEqual(old.Memory, new.Memory) {
		fields = append(fields, "memory")
	}
	if !reflect.DeepEqual(old.Cache, new.Cache) {
		fields = append(fields, "cache")
	}
	if !reflect.DeepEqual(old.Treasury, new.Treasury) {
		fields = append(fields, "treasury")
	}
	if !reflect.DeepEqual(old.Channels, new.Channels) {
		fields = append(fields, "channels")
	}
	if !reflect.DeepEqual(old.Security, new.Security) {
		fields = append(fields, "security")
	}
	if !reflect.DeepEqual(old.Skills, new.Skills) {
		fields = append(fields, "skills")
	}
	if !reflect.DeepEqual(old.Session, new.Session) {
		fields = append(fields, "session")
	}
	if !reflect.DeepEqual(old.Wallet, new.Wallet) {
		fields = append(fields, "wallet")
	}
	if !reflect.DeepEqual(old.Agency, new.Agency) {
		fields = append(fields, "agency")
	}
	if !reflect.DeepEqual(old.MCP, new.MCP) {
		fields = append(fields, "mcp")
	}
	return fields
}
