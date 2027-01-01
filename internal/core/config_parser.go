// config_parser.go: the parse, validate, and normalize pipeline, extracted from
// config_loader.go into an injectable struct so every config mutation path
// (file load, watcher poll, HTTP patch, raw write, mechanic repair) shares one
// parse → validate → normalize → result pipeline and cannot skip a stage.
//
// Before this refactor:
//   - config_loader.go held standalone functions (LoadConfigFromFile,
//     LoadEffectiveConfigFromFile, safeUnmarshalConfig) with no common result
//     type and no first-class validation integration, callers loaded, then
//     separately validated, then normalized, with no compiler guard against
//     skipping a step.
//   - The lifecycle (config_lifecycle.go) called these directly, duplicating the
//     path-normalization call between loader and lifecycle.
//   - The raw-write path (config_service.go) used its own safeUnmarshalConfig,
//     a separate entry point that still had to remember to call Validate and
//     NormalizePaths separately.
//
// After this refactor:
//   - ConfigParser is the ONE place that reads, unmarshals, validates, and
//     normalizes a Config. The structured ParseResult tells callers exactly what
//     happened (loaded, warnings, source).
//   - Every mutation path goes through the parser. Safe for concurrent reads;
//     writes are still serialized through config_writer.go.
//   - LoadConfigFromFile (the raw file, for read-modify-write callers) and
//     LoadEffectiveConfigFromFile (the boot config) delegate to a package-level
//     parser instance.
//   - New subsystems that only need to read the config (not participate in the
//     reload lifecycle) can inject a ConfigParser and get the same pipeline
//     without coupling to ConfigLifecycle.

package core

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"roboticus/internal/events"
)

// ConfigParser owns the read→parse→validate→normalize pipeline for configuration
// files. It is safe for concurrent reads and injectable into consumers that need
// to parse config without coupling to the full lifecycle.
//
// Zero value is usable (uses the standard TOML marshaler/unmarshaler and the
// DefaultConfig function). Use NewConfigParser to wire custom marshalers (tests).
type ConfigParser struct {
	mu         sync.RWMutex
	unmarshal  func([]byte, any) error
	marshal    func(any) ([]byte, error)
	validateFn func(*Config) error
}

// NewConfigParser creates a parser with the given TOML marshal/unmarshal
// functions. Pass nil for either to use the package-level defaults (the
// production toml.Marshal / toml.Unmarshal).
func NewConfigParser(unmarshal func([]byte, any) error, marshal func(any) ([]byte, error)) *ConfigParser {
	p := &ConfigParser{}
	if unmarshal != nil {
		p.unmarshal = unmarshal
	} else {
		p.unmarshal = tomlUnmarshal
	}
	if marshal != nil {
		p.marshal = marshal
	} else {
		p.marshal = tomlMarshal
	}
	return p
}

// SetValidator overrides the default Config.Validate() call with a custom
// validation function. Used in tests to inject deterministic failures without
// crafting an invalid Config struct.
func (p *ConfigParser) SetValidator(fn func(*Config) error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.validateFn = fn
}

// Validator returns the effective validation function, the custom one if set,
// or the standard Config.Validate() otherwise.
func (p *ConfigParser) Validator() func(*Config) error {
	p.mu.RLock()
	defer p.mu.RUnlock()
	if p.validateFn != nil {
		return p.validateFn
	}
	return (*Config).Validate
}

// ParseResult carries the outcome of a parse operation: the parsed config (nil
// on failure), the source description (file path or "bytes"), optional warnings,
// and timing metadata. It replaces the raw (Config, error) return with structured
// information so consumers can distinguish "file not found" from "parse error"
// from "validation failure" without string-matching error text.
type ParseResult struct {
	// Config is the parsed, validated, and normalized config. Nil when the parse
	// or validation failed.
	Config *Config

	// Source describes where the config came from: the file path or "bytes".
	Source string

	// Err is non-nil when the parse or validation failed. It wraps the underlying
	// error with context (path, parse stage) so callers can log or classify it.
	Err error

	// Warnings are non-fatal observations from the parse or validation, such as
	// "unrecognized key" or "advisory retention window undershot". They never
	// prevent the config from being used.
	Warnings []string

	// LoadedAt is when the parse completed (wall clock).
	LoadedAt time.Time

	// Hash is the SHA-256 of the raw bytes that were parsed. Zero for byte
	// sources where the caller already has the bytes (callers track their own
	// hash in that case; the parser only hashes file reads).
	Hash [32]byte
}

// Failed reports whether the parse itself (read, unmarshal, or validation)
// failed. Returns false when the config is usable, even when warnings exist.
func (r *ParseResult) Failed() bool {
	return r.Err != nil
}

// ParseFile reads, parses, validates, and normalizes the config from the given
// file path. It is the single entry point for file-based config loading.
//
// The returned ParseResult carries the parsed config (nil on failure), the
// content hash, timing, and any non-fatal warnings. Every config mutation path
// delegates to this method through the package-level parser instance.
func instanceDirForConfigPath(path string) string {
	if path == "" {
		return ConfigDir()
	}
	if abs, err := filepath.Abs(path); err == nil {
		return filepath.Dir(abs)
	}
	return filepath.Dir(path)
}

func (p *ConfigParser) ParseFile(path string) *ParseResult {
	result := &ParseResult{
		Source:   path,
		LoadedAt: time.Now(),
	}
	instanceDir := instanceDirForConfigPath(path)

	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			// Return a default config with an ErrNotFound so callers can decide
			// whether to seed or fail. The default is normalized and anchored to
			// the target config's directory so a first-run or separate-instance
			// caller never leaks paths into ~/.roboticus (KOP-490).
			cfg := DefaultConfigForDir(instanceDir)
			cfg.NormalizePaths()
			result.Config = &cfg
			result.Err = fmt.Errorf("%w: config file %s", ErrNotFound, path)
			return result
		}
		result.Err = fmt.Errorf("read config %s: %w", path, err)
		return result
	}

	result = p.parseBytesForDir(data, path, instanceDir)
	result.Hash = sha256.Sum256(data)
	return result
}

// ParseBytes parses, validates, and normalizes config from raw bytes. The source
// label (typically the file path or "bytes") is set in the result for logging
// and event attribution. Unlike ParseFile, it does NOT hash the bytes (callers
// typically already have them and track their own hash).
func (p *ConfigParser) ParseBytes(data []byte, source string) *ParseResult {
	return p.parseBytesForDir(data, source, ConfigDir())
}

func (p *ConfigParser) parseBytesForDir(data []byte, source, instanceDir string) *ParseResult {
	result := &ParseResult{
		Source:   source,
		LoadedAt: time.Now(),
	}

	// Parse: start from defaults anchored to instanceDir and overlay the bytes.
	// This is the same merge strategy LoadConfigFromFile uses: defaults are the
	// base, TOML overlays on top. The zero-value fallback means a file with only
	// 2 fields still yields a fully populated Config rooted in its instance dir.
	cfg := DefaultConfigForDir(instanceDir)
	p.mu.RLock()
	unmarshal := p.unmarshal
	p.mu.RUnlock()

	if err := unmarshal(data, &cfg); err != nil {
		// Categorised as ErrConfig so callers can branch on the kind of failure
		// rather than string-matching a TOML library's message. A bare fmt.Errorf
		// wrapped only the library error, so errors.Is(err, ErrConfig) was false for
		// a malformed file while it was true for a semantically invalid one, the
		// same class of failure reported two different ways.
		result.Err = WrapError(ErrConfig, fmt.Sprintf("parse config %s", source), err)
		return result
	}

	if err := rejectRemovedModelOverrideKeys(data); err != nil {
		result.Err = WrapError(ErrConfig, fmt.Sprintf("parse config %s", source), err)
		return result
	}

	applyDeprecatedToolResultBytes(data, unmarshal, &cfg, source)

	// Resolve aliases and self-heal. ONE call: see HealAliases.
	cfg.HealAliases()

	// Validate.
	validator := p.Validator()
	if err := validator(&cfg); err != nil {
		result.Err = fmt.Errorf("validate config %s: %w", source, err)
		result.Config = &cfg // still return the parsed config for inspection
		return result
	}

	// Normalize paths after validation so normalized paths are also valid.
	cfg.NormalizePaths()

	result.Config = &cfg
	return result
}

// Marshal serializes a Config as TOML bytes using the parser's marshal function.
func (p *ConfigParser) Marshal(cfg *Config) ([]byte, error) {
	p.mu.RLock()
	marshal := p.marshal
	p.mu.RUnlock()
	return marshal(cfg)
}

// ParseFileWithEvents is a convenience wrapper around ParseFile that also emits
// a ConfigValidateFailed event when the parse or validation fails. It is the
// entry point the watcher and lifecycle use so every failure produces a
// structured event without each caller remembering to emit one.
func (p *ConfigParser) ParseFileWithEvents(ctx context.Context, path string, hub *events.Hub, oldCfg *Config) *ParseResult {
	result := p.ParseFile(path)
	if result.Failed() && hub != nil {
		hub.Publish(events.ConfigValidateFailed, events.ConfigChangePayload{
			Timestamp:   result.LoadedAt.Unix(),
			Status:      events.StatusValidationFailed,
			Error:       result.Err.Error(),
			OldSnapshot: oldCfg,
			NewSnapshot: result.Config,
		})
	}
	return result
}

// ParseBytesWithEvents is the byte-source analogue of ParseFileWithEvents.
func (p *ConfigParser) ParseBytesWithEvents(ctx context.Context, data []byte, source string, hub *events.Hub, oldCfg *Config) *ParseResult {
	result := p.ParseBytes(data, source)
	if result.Failed() && hub != nil {
		hub.Publish(events.ConfigValidateFailed, events.ConfigChangePayload{
			Timestamp:   result.LoadedAt.Unix(),
			Status:      events.StatusValidationFailed,
			Error:       result.Err.Error(),
			OldSnapshot: oldCfg,
			NewSnapshot: result.Config,
		})
	}
	return result
}

// ParseFileWithBackup creates a pre-parse backup, then parses. If the parse
// fails, the backup is NOT reverted, the caller decides. Returns the backup
// path (empty if no backup was made, e.g. file doesn't exist yet).
//
// This is the entry point for mutation paths that want a safety net before
// attempting a config reload: the backup survives so the caller can revert
// explicitly via RevertFile if the lifecycle or reloaders reject the change.
func (p *ConfigParser) ParseFileWithBackup(path string) (*ParseResult, string) {
	backupPath, err := BackupConfigFile(path, ConfigBackupMaxCount, ConfigBackupMaxAgeDays)
	if err != nil {
		// Backup failure is non-fatal, log and continue with parse.
		// The caller still gets the parse result; they just don't have a
		// safety net to revert to.
		result := p.ParseFile(path)
		if result.Err == nil {
			result.Warnings = append(result.Warnings,
				"pre-parse backup failed: "+err.Error())
		}
		return result, ""
	}
	result := p.ParseFile(path)
	return result, backupPath
}

// RevertFile restores a config file from a backup created by ParseFileWithBackup.
// If the backup file doesn't exist or can't be read, it reports the error without
// modifying the live file. Returns the path of the restored file on success.
func (p *ConfigParser) RevertFile(backupPath, targetPath string) (string, error) {
	if backupPath == "" {
		return "", fmt.Errorf("no backup path provided: cannot revert")
	}
	data, err := os.ReadFile(backupPath)
	if err != nil {
		if os.IsNotExist(err) {
			return "", fmt.Errorf("backup file %s does not exist: cannot revert", backupPath)
		}
		return "", fmt.Errorf("read backup %s: %w", backupPath, err)
	}
	if err := atomicWriteFile(targetPath, data, ConfigFilePerm); err != nil {
		return "", fmt.Errorf("revert config %s from backup %s: %w", targetPath, backupPath, err)
	}
	return targetPath, nil
}

// ParseFileForLifecycle loads a config file with boot-path parity (provider-pack +
// bundled provider merges, process env/flag overrides), validates, and normalizes,
// through the parser's pipeline so test-injected custom marshalers are respected.
//
// This is the method the lifecycle and config-service paths call to load a config
// from disk for hot-reload, guaranteeing the reloaded config has the same merged
// provider defaults the boot path established. Returns nil when the parse or
// validation fails (callers should inspect the error and emit the appropriate event).
func (p *ConfigParser) ParseFileForLifecycle(path string) (*Config, error) {
	result := p.ParseFile(path)
	if result.Failed() {
		return nil, result.Err
	}
	if err := result.Config.completeEffective(path); err != nil {
		return nil, err
	}
	return result.Config, nil
}

// completeEffective turns a parsed file config into the config the daemon runs on:
// provider-pack + bundled merges, then the process env/flag overrides, then Validate.
// Boot (LoadEffectiveConfigFromFile) and every reload (ParseFileForLifecycle) end here,
// so they cannot diverge (KOP-437).
func (cfg *Config) completeEffective(source string) error {
	// Apply provider-pack + bundled merges (boot-path parity so a reload cannot
	// strip merge-supplied behavior flags the running daemon was booted with).
	if err := cfg.MergeProviderPackFromFile(cfg.ProvidersFile); err != nil {
		return fmt.Errorf("apply provider pack %s: %w", cfg.ProvidersFile, err)
	}
	cfg.MergeBundledProviders()

	// Env and flag overrides of this process win over the file, on boot and on every
	// reload. Applied here only, never in ParseFile: see config_process_overrides.go.
	if err := applyProcessOverrides(cfg); err != nil {
		return err
	}

	// Validate again after provider merges (merged values may introduce their own
	// constraints, e.g. IsLocal flags that affect the rejection behavior).
	if err := cfg.Validate(); err != nil {
		return fmt.Errorf("validate config with provider merges %s: %w", source, err)
	}
	return nil
}

// ParseAndApply composes ParseFileForLifecycle with Lifecycle.ApplyParsed in one
// call. It is the single-entry convenience for external mutation paths that have a
// file path and a lifecycle but don't want to write the two-step themselves.
//
// Returns the error from the lifecycle's apply (which includes rollback+event
// emission). The caller does NOT need to emit additional events, they are already
// published through the hub and persisted through the change store.
func (p *ConfigParser) ParseAndApply(ctx context.Context, lifecycle *ConfigLifecycle, path string, source ConfigChangeSource) error {
	if lifecycle == nil {
		return fmt.Errorf("config parser: lifecycle is nil, cannot apply")
	}
	cfg, err := p.ParseFileForLifecycle(path)
	if err != nil {
		// Emit the validation-failed event through the lifecycle, since the
		// caller expects structured events for every failure mode.
		lifecycle.emitFailure(events.StageConfigParse, events.ConfigValidateFailed, events.ConfigChangePayload{
			Timestamp: time.Now().Unix(),
			Status:    events.StatusValidationFailed,
			Error:     err.Error(),
		}, source, path)
		return fmt.Errorf("parse config for lifecycle: %w", err)
	}
	return lifecycle.applyParsed(ctx, lifecycle.Current(), cfg, source, path)
}

// packageParser is the package-level ConfigParser instance that backs the
// legacy standalone functions (LoadConfigFromFile, etc.). Using a package-level
// instance rather than re-creating one per call means callers that inject a
// custom parser for tests see the same default behavior as production code.
var packageParser = NewConfigParser(nil, nil)
