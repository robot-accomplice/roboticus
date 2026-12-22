package core

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/rs/zerolog/log"
)

// ApplyConfigSection applies one mutable config section through the canonical
// patch path. Section ownership lives here rather than in HTTP/CLI connectors.
func ApplyConfigSection(ctx context.Context, store DBExecer, section string, values map[string]any, opts ConfigPatchOptions) (string, error) {
	return ApplyConfigSectionAtPath(ctx, store, ConfigFilePath(), section, values, opts)
}

// ApplyConfigSectionAtPath applies one mutable config section to the selected
// runtime config file. First-party runtime surfaces must pass the effective
// config path so isolated/test instances cannot mutate the operator default.
func ApplyConfigSectionAtPath(ctx context.Context, store DBExecer, path string, section string, values map[string]any, opts ConfigPatchOptions) (string, error) {
	section = strings.TrimSpace(section)
	if !isMutableConfigSection(section) {
		return selectedConfigPath(path), &InvalidConfigSectionError{Section: section}
	}
	return ApplyConfigPatchAtPathWithOptions(ctx, store, path, map[string]any{section: values}, opts)
}

func isMutableConfigSection(section string) bool {
	switch section {
	case "agent", "agency", "server", "models", "memory", "cache", "skills", "channels", "wallet":
		return true
	default:
		return false
	}
}

// ApplyConfigPatch loads the config from disk, merges the patch via JSON
// round-trip, validates the result, writes valid TOML back to disk, and
// persists an audit trail entry. This is the canonical config mutation path.
//
// Ownership: This function lives in core (not routes) because config mutation
// is business logic that affects shared behavior (architecture_rules.md §4.2).
// Route handlers call this; they do not implement config persistence.
func ApplyConfigPatch(ctx context.Context, store DBExecer, patch map[string]any) (string, error) {
	return ApplyConfigPatchWithOptions(ctx, store, patch, ConfigPatchOptions{})
}

// ApplyConfigPatchWithOptions is ApplyConfigPatch with explicit confirmation
// controls for valid-but-unsafe operator choices.
func ApplyConfigPatchWithOptions(ctx context.Context, store DBExecer, patch map[string]any, opts ConfigPatchOptions) (string, error) {
	return ApplyConfigPatchAtPathWithOptions(ctx, store, ConfigFilePath(), patch, opts)
}

// ApplyConfigPatchAtPathWithOptions applies a structured config patch to the
// selected runtime config file. This keeps first-party controls on the same
// runtime instance they booted, instead of silently falling back to ~/.kopos.
// The load->merge->write cycle is serialized against every other config writer
// (see config_writer.go) so concurrent writers cannot lose each other's updates.
func ApplyConfigPatchAtPathWithOptions(ctx context.Context, store DBExecer, path string, patch map[string]any, opts ConfigPatchOptions) (string, error) {
	var outPath string
	err := RunSerializedConfigWrite(ctx, func() error {
		p, e := applyConfigPatchAtPathLocked(ctx, store, path, patch, opts)
		outPath = p
		return e
	})
	return outPath, err
}

// applyConfigPatchAtPathLocked is the serialized body of ApplyConfigPatchAtPathWithOptions;
// invoke ONLY through that wrapper (never re-enter RunSerializedConfigWrite).
func applyConfigPatchAtPathLocked(ctx context.Context, store DBExecer, path string, patch map[string]any, opts ConfigPatchOptions) (string, error) {
	path = selectedConfigPath(path)

	// Load the existing config from disk (falls back to defaults if absent).
	// LoadConfigOrSeed, not LoadConfigFromFile: path was resolved by selectedConfigPath above and
	// is BOTH the read and the write target, so a missing file means "first run, create it" -- not
	// "the operator's config is elsewhere and about to be overwritten with defaults". Seeding is
	// stated here rather than assumed by the loader, because only this caller knows the write lands
	// on the same file it just failed to read.
	merged, err := LoadConfigOrSeed(path)
	if err != nil {
		return path, fmt.Errorf("failed to load config: %w", err)
	}
	before := merged
	beforeSurface := authoritySurface(merged)

	// Apply the patch: marshal the current config to JSON, overlay the patch
	// keys, then unmarshal back into the Config struct. This ensures only
	// known fields are accepted and types are enforced.
	base, err := json.Marshal(merged)
	if err != nil {
		return path, fmt.Errorf("failed to marshal config: %w", err)
	}

	var baseMap map[string]any
	if err := json.Unmarshal(base, &baseMap); err != nil {
		return path, fmt.Errorf("failed to parse config: %w", err)
	}

	if opts.MergeMapSections {
		mergePatchMaps(baseMap, patch)
	} else {
		for k, v := range patch {
			baseMap[k] = v
		}
	}
	normalizeLegacySecurityPatch(baseMap)

	// Coerce string values to []string for known array fields that the
	// frontend may send as flat strings (e.g., "path1\npath2" or "path1").
	coerceArrayFields(baseMap)

	patchedJSON, err := json.Marshal(baseMap)
	if err != nil {
		return path, fmt.Errorf("failed to marshal patched config: %w", err)
	}

	// json.Unmarshal MERGES into existing maps, it overwrites/adds keys but never deletes
	// keys absent from the JSON. That is correct for partial struct patches (a partial
	// `agency` object must keep the fields it omits, e.g. agency_level) but WRONG for a map
	// the patch fully specifies: a provider the operator deleted from `providers` was
	// resurrected from the pre-loaded map, which is exactly why "Remove provider" never
	// stuck. For such replace-semantics maps, clear the field before the merge so the
	// patch's set wins verbatim (deletions honored); struct fields still merge-preserve.
	if _, ok := patch["providers"]; ok && !opts.MergeMapSections {
		merged.Providers = nil
	}
	if err := json.Unmarshal(patchedJSON, &merged); err != nil {
		msg := fmt.Sprintf("patch produced invalid config: %v", err)
		return path, &ConfigValidationError{Message: msg, Err: err}
	}

	// Validate the merged config.
	if err := merged.Validate(); err != nil {
		msg := fmt.Sprintf("validation failed: %v", err)
		return path, &ConfigValidationError{Message: msg, Err: err}
	}
	if err := authorityCheck(before, merged, beforeSurface, opts); err != nil {
		return path, err
	}
	if warnings := unsafeFilesystemWarningsFromPatch(patch); len(warnings) > 0 && !opts.ConfirmUnsafe {
		return path, &UnsafeConfigChangeError{Warnings: warnings}
	}
	WarnEmptyFilesystemAllowlistFailureOpen(&merged)

	// Persist patch to identity table for audit trail.
	if store != nil {
		auditJSON, _ := json.Marshal(map[string]any{
			"patch":                      patch,
			"authority_mutation_allowed": opts.AllowAuthorityMutation,
			"unsafe_confirmed":           opts.ConfirmUnsafe,
		})
		if _, err := store.ExecContext(ctx,
			`INSERT INTO identity (key, value) VALUES ('config_patch:latest', ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`,
			string(auditJSON)); err != nil {
			log.Warn().Err(err).Msg("config_service: audit trail persist failed")
		}
	}

	// Pre-write backup: a HISTORY copy of the operator's config before this patch
	// changes it. It is not the rollback mechanism. Non-fatal if the file does not
	// exist yet (first run); the write and lifecycle notify still proceed.
	_, _ = BackupConfigFile(path, ConfigBackupMaxCount, ConfigBackupMaxAgeDays)

	// Write only the operator's existing TOML keys plus the patched keys, so a small
	// patch (e.g. `kopos channels connect telegram`) never materializes hundreds of
	// default fields into the operator's file (KOP-490).
	tomlBytes, err := marshalPatchedConfigTOML(path, patch, opts)
	if err != nil {
		return path, fmt.Errorf("failed to marshal TOML: %w", err)
	}

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return path, fmt.Errorf("failed to create config dir: %w", err)
	}
	if err := atomicWriteFile(path, tomlBytes, ConfigFilePerm); err != nil {
		return path, fmt.Errorf("failed to write config file: %w", err)
	}

	// Notify the daemon lifecycle so hot-reloaders fire immediately with
	// rollback and structured change events, instead of waiting for the
	// next watcher poll (up to 5 second latency).
	//
	// Using NotifyFileChanged instead of ApplyFromFile avoids re-reading a
	// file the service just wrote: NotifyFileChanged re-reads the file through
	// the parser (with boot-path provider merges), validates, then applies
	// reloaders with rollback and event emission. On rejection the lifecycle
	// writes its last-good config back over this patch, so the file and the
	// running process agree again.
	//
	// This path used to rename the backup over the target as a safety net. That was
	// not a net: the lifecycle's own revert was a no-op here (it snapshotted the file
	// AFTER this function had already written the patch to it), so the rename was the
	// only thing restoring anything, and it consumed the history copy to do so. The
	// lifecycle now reverts from its in-memory last-good config, which cannot be
	// stale, and the backup stays a backup.
	if lc := daemonLifecycle; lc != nil {
		if err := lc.NotifyFileChanged(context.Background(), path, SourceHTTPPatch); err != nil {
			return path, fmt.Errorf("hot-reload rejected patch: %w", err)
		}
	}

	return path, nil
}

func selectedConfigPath(path string) string {
	if strings.TrimSpace(path) == "" {
		return ConfigFilePath()
	}
	return path
}

func normalizeLegacySecurityPatch(m map[string]any) {
	sec, ok := m["security"].(map[string]any)
	if !ok {
		return
	}
	moveLegacyBoolToFilesystem(sec, "deny_on_empty_allowlist")
	moveLegacyBoolToFilesystem(sec, "workspace_only")
}

func moveLegacyBoolToFilesystem(sec map[string]any, key string) {
	v, exists := sec[key]
	if !exists {
		return
	}
	if _, ok := v.(bool); !ok {
		return
	}
	fs, _ := sec["filesystem"].(map[string]any)
	if fs == nil {
		fs = map[string]any{}
		sec["filesystem"] = fs
	}
	if _, exists := fs[key]; !exists {
		fs[key] = v
	}
	delete(sec, key)
}

func unsafeFilesystemWarningsFromPatch(patch map[string]any) []string {
	sec, ok := patch["security"].(map[string]any)
	if !ok {
		return nil
	}
	if isBoolFalse(sec["deny_on_empty_allowlist"]) {
		return failOpenFilesystemWarnings()
	}
	fs, ok := sec["filesystem"].(map[string]any)
	if !ok {
		return nil
	}
	if isBoolFalse(fs["deny_on_empty_allowlist"]) {
		return failOpenFilesystemWarnings()
	}
	return nil
}

func isBoolFalse(v any) bool {
	b, ok := v.(bool)
	return ok && !b
}

func failOpenFilesystemWarnings() []string {
	return []string{
		"security.filesystem.deny_on_empty_allowlist=false makes empty filesystem allowlists fail open; confirm this unsafe action before saving",
	}
}

// splitConfigArrayString splits a newline-separated config string into a
// trimmed []string, dropping empty entries. It always returns a non-nil
// slice so an all-empty input coerces to [] rather than null.
func splitConfigArrayString(s string) []string {
	result := []string{}
	for _, p := range strings.Split(s, "\n") {
		p = strings.TrimSpace(p)
		if p != "" {
			result = append(result, p)
		}
	}
	return result
}

// coerceArrayFields walks a config map and converts string values to []string
// for fields that the Config struct declares as []string. This prevents JSON
// unmarshal failures when the frontend sends a flat string instead of an array.
func coerceArrayFields(m map[string]any) {
	// Known array field paths (section → field names).
	arrayFields := map[string][]string{
		"security": {"allowed_paths", "interpreter_allow", "script_allowed_paths",
			"trusted_sender_ids"},
		"skills": {"allowed_interpreters"},
		"models": {"fallback", "fallbacks"},
	}
	for section, fields := range arrayFields {
		sub, ok := m[section].(map[string]any)
		if !ok {
			continue
		}
		for _, f := range fields {
			v, exists := sub[f]
			if !exists {
				continue
			}
			if s, isStr := v.(string); isStr {
				// Split newline-separated or comma-separated strings into arrays.
				sub[f] = splitConfigArrayString(s)
			}
		}
	}
	// Also handle nested security.filesystem array fields.
	if sec, ok := m["security"].(map[string]any); ok {
		if fs, ok := sec["filesystem"].(map[string]any); ok {
			for _, f := range []string{"tool_allowed_paths", "script_allowed_paths"} {
				if s, isStr := fs[f].(string); isStr {
					fs[f] = splitConfigArrayString(s)
				}
			}
		}
	}

	// Handle top-level array fields.
	topLevelArrays := []string{"disabled_bundled_providers"}
	for _, f := range topLevelArrays {
		v, exists := m[f]
		if !exists {
			continue
		}
		if s, isStr := v.(string); isStr {
			m[f] = splitConfigArrayString(s)
		} else if v == nil {
			m[f] = []string{}
		} else if _, isMap := v.(map[string]any); isMap {
			// Dashboard may send {} (empty object) instead of [] (empty array).
			m[f] = []string{}
		}
	}
}

// ReadConfigRaw reads the raw TOML config file content.
func ReadConfigRaw() ([]byte, error) {
	return ReadConfigRawFromPath("")
}

// ReadConfigRawFromPath reads raw TOML content from a selected config file.
func ReadConfigRawFromPath(path string) ([]byte, error) {
	return os.ReadFile(selectedConfigPath(path))
}

// WriteConfigRawWithOptions writes raw TOML content to the config file after
// applying the same unsafe-save confirmation contract as structured patches.
func WriteConfigRawWithOptions(content []byte, opts ConfigPatchOptions) (string, error) {
	path := ConfigFilePath()
	return WriteConfigRawToPathWithOptions(path, content, opts)
}

// WriteConfigRawToPathWithOptions writes raw TOML content to a specific config
// path after applying the canonical unsafe and authority mutation contracts.
func WriteConfigRawToPathWithOptions(path string, content []byte, opts ConfigPatchOptions) (string, error) {
	path = selectedConfigPath(path)

	// Parse + validate BEFORE writing: a type-invalid or structurally malformed raw
	// config must be REJECTED, never written exit-0 and left to brick the next load.
	// safeUnmarshalConfig also recovers a decoder panic (a table where a scalar
	// belongs, which a dotted `config set` can produce) into an error.
	parsed, err := safeUnmarshalConfigForDir(content, instanceDirForConfigPath(path))
	if err != nil {
		return path, &ConfigValidationError{Message: fmt.Sprintf("invalid config: %v", err), Err: err}
	}
	if err := parsed.Validate(); err != nil {
		return path, &ConfigValidationError{Message: fmt.Sprintf("validation failed: %v", err), Err: err}
	}

	if err := authorityCheckRawAtPath(path, content, opts); err != nil {
		return path, err
	}
	if warnings := unsafeFilesystemWarningsFromRaw(content); len(warnings) > 0 && !opts.ConfirmUnsafe {
		return path, &UnsafeConfigChangeError{Warnings: warnings}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return path, fmt.Errorf("create config dir: %w", err)
	}
	// Snapshot BEFORE replacing, for callers that overwrite wholesale. Taken here rather than in
	// each wizard/importer so there is one backup discipline for every config write in the tree.
	// A no-op when the file does not exist yet, which is the ordinary first run.
	if opts.BackupExisting {
		if _, err := BackupConfigFile(path, ConfigBackupMaxCount, ConfigBackupMaxAgeDays); err != nil {
			return path, fmt.Errorf("back up existing config before replacing it: %w", err)
		}
	}
	if err := atomicWriteFile(path, content, ConfigFilePerm); err != nil {
		return path, fmt.Errorf("write config: %w", err)
	}
	return path, nil
}

func unsafeFilesystemWarningsFromRaw(content []byte) []string {
	var raw map[string]any
	if err := tomlUnmarshal(content, &raw); err == nil && unsafeFilesystemWarningsFromPatch(raw) != nil {
		return failOpenFilesystemWarnings()
	}

	cfg := DefaultConfig()
	if err := tomlUnmarshal(content, &cfg); err != nil {
		return nil
	}
	if !cfg.Security.Filesystem.DenyOnEmptyAllowlist {
		return failOpenFilesystemWarnings()
	}
	return nil
}

// mergePatchMaps recursively overlays src onto dst so partial map-typed patches
// (such as providers.<name>.<field>) preserve sibling map keys and sibling fields.
func mergePatchMaps(dst, src map[string]any) {
	for k, v := range src {
		if v == nil {
			delete(dst, k)
			continue
		}
		srcMap, srcIsMap := v.(map[string]any)
		dstMap, dstIsMap := dst[k].(map[string]any)
		if srcIsMap && dstIsMap {
			mergePatchMaps(dstMap, srcMap)
			continue
		}
		dst[k] = v
	}
}

// marshalPatchedConfigTOML applies patch onto the raw TOML tree currently on disk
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
