package core

import (
	"context"
	"fmt"
	"sync"
	"time"

	"roboticus/engine/events"
)

// ConfigWatcher monitors a config file for changes, delegating the full
// load->validate->apply->rollback->emit pipeline to its ConfigLifecycle.
//
// The watcher is a thin polling layer: it tracks the file's content hash,
// polls on a ticker, and calls Lifecycle.ApplyFromFile when the content
// changes. All reloader management, validation, rollback, and event
// emission lives in the lifecycle, not here, so every config mutation path
// (file poll, service patch, raw write) shares the same lifecycle pipeline.
type ConfigWatcher struct {
	filePath  string
	lifecycle *ConfigLifecycle
	pollDelay time.Duration // file-content poll; default 5s

	mu              sync.Mutex
	lastContentHash [32]byte
}

// NewConfigWatcher creates a watcher with a 5-second poll cycle, backed
// by a fresh ConfigLifecycle with the given hub. Use Register before calling
// Load to attach component reloaders.
func NewConfigWatcher(filePath string, hub *events.Hub) *ConfigWatcher {
	w := &ConfigWatcher{
		filePath:  filePath,
		lifecycle: NewConfigLifecycle(nil, hub),
		pollDelay: 5 * time.Second,
	}
	w.lifecycle.SetConfigPath(filePath)
	return w
}

// Lifecycle returns the underlying ConfigLifecycle so callers can register
// reloaders, read the live config, or notify of file writes directly.
func (w *ConfigWatcher) Lifecycle() *ConfigLifecycle {
	return w.lifecycle
}

// PollInterval overrides the default 5-second poll delay. Useful in tests.
func (w *ConfigWatcher) PollInterval(d time.Duration) {
	if d > 0 {
		w.pollDelay = d
	}
}

// Register adds a named component reloader to the lifecycle. Reloaders are
// applied in registration order and rolled back in reverse order.
func (w *ConfigWatcher) Register(name string, r ComponentConfigReloader) {
	w.lifecycle.Register(name, r)
}

// Load loads the initial config synchronously and starts the background
// polling goroutine. Returns the first error from initial parsing or
// validation.
func (w *ConfigWatcher) Load(ctx context.Context) error {
	// Use the parser's ParseFileForLifecycle (provider-pack + bundled merges,
	// validate, normalize) so the initial load shares the same pipeline as
	// every subsequent hot-reload, watcher tick, and test-injected config.
	result := w.lifecycle.parser.ParseFile(w.filePath)
	if result.Failed() {
		return fmt.Errorf("initial config load: %w", result.Err)
	}
	cfg := result.Config
	if err := cfg.MergeProviderPackFromFile(cfg.ProvidersFile); err != nil {
		return fmt.Errorf("apply provider pack: %w", err)
	}
	cfg.MergeBundledProviders()
	if err := cfg.Validate(); err != nil {
		return fmt.Errorf("initial config validation: %w", err)
	}

	if h, err := FileHash(w.filePath); err == nil {
		w.mu.Lock()
		w.lastContentHash = h
		w.mu.Unlock()
	}

	// Apply to reloaders through the lifecycle.
	if err := w.lifecycle.applyParsed(ctx, nil, cfg, SourceFilePoll, w.filePath); err != nil {
		return fmt.Errorf("initial config apply: %w", err)
	}

	// Emit initial-loaded event.
	w.lifecycle.emitConfigChangeEvent(events.ConfigFileChanged, events.ConfigChangePayload{
		Timestamp:   time.Now().Unix(),
		Status:      events.StatusApplied,
		NewSnapshot: cfg,
		Fields:      []string{"*"},
	}, SourceFilePoll, w.filePath)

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
	// Seed the lifecycle so Current() reflects the boot config immediately,
	// without re-applying reloaders (subsystems were already built from it).
	w.lifecycle.Seed(initial)
	if h, err := FileHash(w.filePath); err == nil {
		w.mu.Lock()
		w.lastContentHash = h
		w.mu.Unlock()
	}
	go w.pollLoop(ctx)
}

// Current returns the last successfully applied config through the lifecycle,
// safe for concurrent access.
func (w *ConfigWatcher) Current() *Config {
	return w.lifecycle.Current()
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
			hash, err := FileHash(w.filePath)
			if err != nil {
				// File disappeared or is inaccessible, wait for next tick.
				w.lifecycle.emitError("config_file_read",
					fmt.Sprintf("cannot read config file: %v", err))
				continue
			}
			w.mu.Lock()
			lastHash := w.lastContentHash
			if hash == lastHash {
				w.mu.Unlock()
				continue
			}
			w.lastContentHash = hash
			w.mu.Unlock()

			w.lifecycle.emitConfigChangeEvent(events.ConfigFileChanged, events.ConfigChangePayload{
				Timestamp: time.Now().Unix(),
				Status:    events.StatusFileDetected,
			}, SourceFilePoll, w.filePath)

			if err := w.lifecycle.ApplyFromFile(ctx, w.filePath); err != nil {
				w.lifecycle.emitError("config_reload", err.Error())
			}
		}
	}
}
