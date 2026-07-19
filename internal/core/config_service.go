package core

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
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
// runtime instance they booted, instead of silently falling back to ~/.roboticus.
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

	for k, v := range patch {
		baseMap[k] = v
	}
	normalizeLegacySecurityPatch(baseMap)

	// Coerce string values to []string for known array fields that the
	// frontend may send as flat strings (e.g., "path1\npath2" or "path1").
	coerceArrayFields(baseMap)

	patchedJSON, err := json.Marshal(baseMap)
	if err != nil {
		return path, fmt.Errorf("failed to marshal patched config: %w", err)
	}

	// json.Unmarshal MERGES into existing maps — it overwrites/adds keys but never deletes
	// keys absent from the JSON. That is correct for partial struct patches (a partial
	// `agency` object must keep the fields it omits, e.g. agency_level) but WRONG for a map
	// the patch fully specifies: a provider the operator deleted from `providers` was
	// resurrected from the pre-loaded map, which is exactly why "Remove provider" never
	// stuck. For such replace-semantics maps, clear the field before the merge so the
	// patch's set wins verbatim (deletions honored); struct fields still merge-preserve.
	if _, ok := patch["providers"]; ok {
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
	if warnings := authorityWarningsFromConfigChange(before.Agency, merged.Agency); len(warnings) > 0 && !opts.AllowAuthorityMutation {
		return path, &AuthorityConfigChangeError{Warnings: warnings}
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

	// Write the validated config as TOML.
	tomlBytes, err := MarshalTOML(&merged)
	if err != nil {
		return path, fmt.Errorf("failed to marshal TOML: %w", err)
	}

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return path, fmt.Errorf("failed to create config dir: %w", err)
	}
	if err := atomicWriteFile(path, tomlBytes, ConfigFilePerm); err != nil {
		return path, fmt.Errorf("failed to write config file: %w", err)
	}

	// Notify the daemon lifecycle so hot-reloaders fire immediately and
	// structured change events are emitted, instead of waiting for the
	// next watcher poll (up to 5 second latency).
	if lc := daemonLifecycle; lc != nil {
		// Best-effort hot-reload notify: a failure here must not fail the config
		// write that already succeeded, and any rollback is emitted via event.
		_ = lc.ApplyFromFile(context.Background(), path)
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

func authorityWarningsFromConfigChange(before AgencyConfig, after AgencyConfig) []string {
	if reflect.DeepEqual(before, after) {
		return nil
	}
	var warnings []string
	if !before.Enabled && after.Enabled {
		warnings = append(warnings, "agency.enabled=true turns on proactive runtime agency and requires an authority-control surface")
	}
	if levelRank(after.AgencyLevel, agencyLevelRanks()) > levelRank(before.AgencyLevel, agencyLevelRanks()) {
		warnings = append(warnings, fmt.Sprintf("agency.agency_level increases from %s to %s and requires an authority-control surface", before.AgencyLevel, after.AgencyLevel))
	}
	if levelRank(after.AutonomyLevel, autonomyLevelRanks()) > levelRank(before.AutonomyLevel, autonomyLevelRanks()) {
		warnings = append(warnings, fmt.Sprintf("agency.autonomy_level increases from %s to %s and requires an authority-control surface", before.AutonomyLevel, after.AutonomyLevel))
	}
	if after.MaxConcurrentTasks > before.MaxConcurrentTasks {
		warnings = append(warnings, fmt.Sprintf("agency.max_concurrent_tasks increases from %d to %d and requires an authority-control surface", before.MaxConcurrentTasks, after.MaxConcurrentTasks))
	}
	if after.CloudTokenDailyLimit > before.CloudTokenDailyLimit {
		if before.CloudTokenDailyLimit == 0 {
			// 0 -> N ENABLES autonomous cloud spend. The default (0) keeps agency on the
			// free local route with no cloud fallback; this turns on real-money autonomous
			// charges, so the warning is COST-focused (educate, don't forbid).
			warnings = append(warnings, fmt.Sprintf("agency.cloud_token_daily_limit %d -> %d ENABLES AUTONOMOUS CLOUD SPEND: the agency will make PAID cloud API calls on its own (up to ~%d tokens/day, repeating every agency cadence) -- this costs REAL MONEY with no per-call confirmation. The default (0) keeps agency on the free local route. Confirm only if you accept recurring autonomous cloud charges.", before.CloudTokenDailyLimit, after.CloudTokenDailyLimit, after.CloudTokenDailyLimit))
		} else {
			warnings = append(warnings, fmt.Sprintf("agency.cloud_token_daily_limit raises the autonomous cloud-spend cap from %d to %d tokens/day -- the agency may make MORE paid cloud calls on its own, increasing real-money spend per day.", before.CloudTokenDailyLimit, after.CloudTokenDailyLimit))
		}
	}
	if before.CadenceMinutes > 0 && after.CadenceMinutes > 0 && after.CadenceMinutes < before.CadenceMinutes {
		warnings = append(warnings, fmt.Sprintf("agency.cadence_minutes decreases from %d to %d and requires an authority-control surface", before.CadenceMinutes, after.CadenceMinutes))
	}
	if hasNewString(after.AllowedScopes, before.AllowedScopes) {
		warnings = append(warnings, "agency.allowed_scopes expands the runtime agency inspection surface and requires an authority-control surface")
	}
	if hasNewString(after.AllowedActionClasses, before.AllowedActionClasses) {
		warnings = append(warnings, "agency.allowed_action_classes expands the runtime agency action surface and requires an authority-control surface")
	}
	if notificationRank(after.NotificationPolicy) > notificationRank(before.NotificationPolicy) {
		warnings = append(warnings, fmt.Sprintf("agency.notification_policy changes from %s to %s and reduces operator visibility", before.NotificationPolicy, after.NotificationPolicy))
	}
	return warnings
}

func agencyLevelRanks() map[string]int {
	return map[string]int{
		AgencyLevelDisabled:     0,
		AgencyLevelConservative: 1,
		AgencyLevelBalanced:     2,
		AgencyLevelProactive:    3,
		AgencyLevelAggressive:   4,
	}
}

func autonomyLevelRanks() map[string]int {
	return map[string]int{
		AutonomyLevelAlwaysAsk:             0,
		AutonomyLevelAskForWrites:          1,
		AutonomyLevelAskForSensitive:       2,
		AutonomyLevelAskOnPolicyEscalation: 3,
		AutonomyLevelNeverAsk:              4,
	}
}

func levelRank(level string, ranks map[string]int) int {
	if rank, ok := ranks[level]; ok {
		return rank
	}
	return -1
}

func notificationRank(policy string) int {
	switch policy {
	case AgencyNotificationEveryAction:
		return 0
	case AgencyNotificationSummaryOnly:
		return 1
	case AgencyNotificationSilentAudit:
		return 2
	default:
		return -1
	}
}

func hasNewString(after []string, before []string) bool {
	seen := map[string]bool{}
	for _, value := range before {
		seen[strings.TrimSpace(value)] = true
	}
	for _, value := range after {
		if !seen[strings.TrimSpace(value)] {
			return true
		}
	}
	return false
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
		"security": {"allowed_paths", "protected_paths", "extra_protected_paths",
			"interpreter_allow", "script_allowed_paths", "trusted_sender_ids"},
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

// WriteConfigRaw writes raw TOML content directly to the config file.
func WriteConfigRaw(content []byte) (string, error) {
	return WriteConfigRawWithOptions(content, ConfigPatchOptions{})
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
	parsed, err := safeUnmarshalConfig(content)
	if err != nil {
		return path, &ConfigValidationError{Message: fmt.Sprintf("invalid config: %v", err), Err: err}
	}
	if err := parsed.Validate(); err != nil {
		return path, &ConfigValidationError{Message: fmt.Sprintf("validation failed: %v", err), Err: err}
	}

	if warnings := authorityWarningsFromRawAtPath(path, content); len(warnings) > 0 && !opts.AllowAuthorityMutation {
		return path, &AuthorityConfigChangeError{Warnings: warnings}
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

func authorityWarningsFromRawAtPath(path string, content []byte) []string {
	before, err := LoadConfigFromFile(path)
	if err != nil {
		before = DefaultConfig()
	}
	after := before
	if err := tomlUnmarshal(content, &after); err != nil {
		return nil
	}
	return authorityWarningsFromConfigChange(before.Agency, after.Agency)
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

// WritePluginFile writes a plugin script to the given directory.
func WritePluginFile(pluginsDir, name, content string) (string, error) {
	if err := os.MkdirAll(pluginsDir, 0o755); err != nil {
		return "", fmt.Errorf("create plugins dir: %w", err)
	}
	path := pluginsDir + "/" + name + ".lua"
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		return "", fmt.Errorf("write plugin: %w", err)
	}
	return path, nil
}
