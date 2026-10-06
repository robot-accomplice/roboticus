// Code organization: part of package core, split from config_repair.go (~500-line cap).
//
// This file owns the SURGICAL WRITE half of config repair: the Set* ACT primitives the
// autonomic mechanic calls to change one setting, and the comment-preserving
// read->edit->write->validate cycle they share. config_repair.go keeps the other half,
// which decides WHICH repairs to propose and applies them as a batch.
package core

import (
	"context"
	"fmt"
	"os"

	"github.com/rs/zerolog/log"
)

// SetConfigSkillsDirectory comment-preservingly rewrites [skills].directory at
// path to value, backing up the original and validating the result (restoring on
// failure, like every config repair). An empty value clears the override so the
// loader falls back to the canonical instance skills directory. Used by the
// mechanic's skills-dir alignment repair, which must not strip the operator's
// config comments the way a struct-marshal rewrite would.
func SetConfigSkillsDirectory(path, value string) (backupPath string, err error) {
	path = selectedConfigPath(path)
	backupPath, err = BackupConfigFile(path, configRepairBackupMaxCount, configRepairBackupMaxAgeDays)
	if err != nil {
		return "", fmt.Errorf("backup config before skills-dir repair: %w", err)
	}
	edit := func(lines []string) ([]string, error) {
		return setScalarValue(lines, "skills", "directory", quoteTOML(value))
	}
	if err := surgicalRewriteConfig(path, backupPath, edit); err != nil {
		return backupPath, err
	}
	log.Warn().
		Str("path", path).
		Str("skills_directory", value).
		Str("backup", backupPath).
		Msg("config: surgically rewrote [skills].directory (comments preserved)")
	return backupPath, nil
}

// SetLocalChatHostCtxSize comment-preservingly rewrites [local_chat_host].ctx_size at
// path to ctxSize (an integer scalar, written bare — not quoted), backing up the
// original and validating the result (restoring on failure, like every config repair).
// It is the ACT primitive for the autonomic mechanic's memory-pressure repair: pinning
// an explicit, lower context window on a RAM-tight host that is swap-thrashing on the
// AUTO-sized window. The change takes effect on the next chat-sidecar restart.
func SetLocalChatHostCtxSize(path string, ctxSize int) (backupPath string, err error) {
	path = selectedConfigPath(path)
	backupPath, err = BackupConfigFile(path, configRepairBackupMaxCount, configRepairBackupMaxAgeDays)
	if err != nil {
		return "", fmt.Errorf("backup config before ctx_size repair: %w", err)
	}
	edit := func(lines []string) ([]string, error) {
		// Upsert: ctx_size is commonly UNSET (AUTO) on the hosts this repair targets, so
		// it must be inserted, not only replaced. The field lives under [models.local_chat_host].
		return setOrInsertScalarValue(lines, "models.local_chat_host", "ctx_size", fmt.Sprintf("%d", ctxSize))
	}
	if err := surgicalRewriteConfig(path, backupPath, edit); err != nil {
		return backupPath, err
	}
	log.Warn().
		Str("path", path).
		Int("ctx_size", ctxSize).
		Str("backup", backupPath).
		Msg("config: surgically rewrote [models.local_chat_host].ctx_size (comments preserved)")
	return backupPath, nil
}

// SetToolSearchTopK comment-preservingly rewrites [tool_search].top_k at path to topK (an
// integer scalar, written bare), backing up the original and validating the result
// (restoring on failure). It is the ACT primitive for the autonomic mechanic's tool-bloat
// repair: reducing an inflated tool_search.top_k back toward the lean base shrinks the tool
// schema carried in every prompt (the dominant prompt-latency driver). Takes effect on the
// next turn (tool selection reads config live).
func SetToolSearchTopK(path string, topK int) (backupPath string, err error) {
	path = selectedConfigPath(path)
	backupPath, err = BackupConfigFile(path, configRepairBackupMaxCount, configRepairBackupMaxAgeDays)
	if err != nil {
		return "", fmt.Errorf("backup config before tool_search.top_k repair: %w", err)
	}
	edit := func(lines []string) ([]string, error) {
		return setOrInsertScalarValue(lines, "tool_search", "top_k", fmt.Sprintf("%d", topK))
	}
	if err := surgicalRewriteConfig(path, backupPath, edit); err != nil {
		return backupPath, err
	}
	log.Warn().
		Str("path", path).
		Int("top_k", topK).
		Str("backup", backupPath).
		Msg("config: surgically rewrote [tool_search].top_k (comments preserved)")
	return backupPath, nil
}

// quoteTOML renders a string as a TOML double-quoted scalar. The repaired
// authority/ceiling values are simple identifiers (no quotes/backslashes), so a
// plain double-quote wrap is exact; %q would also escape correctly if they ever
// contained specials.
func quoteTOML(v string) string {
	return fmt.Sprintf("%q", v)
}

// surgicalRewriteConfig reads the raw config at path, applies edit to its lines
// (a comment-preserving in-place transform), writes the result, then re-parses +
// Validates it. If the rewritten file is unparseable or fails Validate(), it is
// restored from backupPath and a loud error is returned — a broken config is
// never left on disk. backupPath must already contain the original bytes.
// surgicalRewriteConfig serializes its whole read->edit->write->validate cycle through
// the single config writer (config_writer.go): it is the shared read-modify-write for
// the [config] repair + Set* ACT primitives, so serializing it here covers that whole
// family against concurrent config writers without wrapping each caller. Its callers are
// never themselves serialized, so there is no re-entry.
func surgicalRewriteConfig(path, backupPath string, edit func([]string) ([]string, error)) error {
	return RunSerializedConfigWrite(context.Background(), func() error {
		return surgicalRewriteConfigLocked(path, backupPath, edit)
	})
}

func surgicalRewriteConfigLocked(path, backupPath string, edit func([]string) ([]string, error)) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read config for surgical rewrite %s: %w", path, err)
	}
	lines, trailingNewline := splitConfigLines(data)
	edited, err := edit(lines)
	if err != nil {
		return fmt.Errorf("surgical edit: %w", err)
	}
	out := joinConfigLines(edited, trailingNewline)
	// atomicWriteFile, not os.WriteFile: this rewrites the LIVE config, so a crash or disk-full
	// mid-write would truncate it. It is also the chokepoint that refuses to write a real user
	// file from a test.
	if err := atomicWriteFile(path, out, ConfigFilePerm); err != nil {
		return fmt.Errorf("write surgically edited config %s: %w", path, err)
	}

	// Re-parse + Validate the rewritten file. The heal primitives run on load to
	// normalize before Validate, mirroring the daemon boot path.
	reparsed := DefaultConfig()
	if perr := tomlUnmarshal(out, &reparsed); perr != nil {
		return restoreFromBackup(path, backupPath, fmt.Errorf("surgical edit produced unparseable TOML: %w", perr))
	}
	reparsed.HealAliases()
	if verr := reparsed.Validate(); verr != nil {
		return restoreFromBackup(path, backupPath, fmt.Errorf("surgically edited config failed validation: %w", verr))
	}
	return nil
}

// restoreFromBackup copies backupPath back over path and returns cause wrapped
// with the restore outcome, so the caller fails loud and the on-disk config is
// the known-good original rather than the broken edit.
func restoreFromBackup(path, backupPath string, cause error) error {
	backup, rerr := os.ReadFile(backupPath)
	if rerr != nil {
		return fmt.Errorf("%w; AND failed to read backup %s for restore: %v", cause, backupPath, rerr)
	}
	if werr := atomicWriteFile(path, backup, ConfigFilePerm); werr != nil {
		return fmt.Errorf("%w; AND failed to restore backup %s: %v", cause, backupPath, werr)
	}
	log.Error().
		Err(cause).
		Str("path", path).
		Str("backup", backupPath).
		Msg("config_repair: surgical edit invalid; restored original from backup")
	return fmt.Errorf("%w (restored original from %s)", cause, backupPath)
}
