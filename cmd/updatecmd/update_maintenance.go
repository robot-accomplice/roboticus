// Code organization: this file is part of package updatecmd, split from
// update.go by responsibility to honor the ~500-line file cap.

package updatecmd

import (
	"fmt"
	"io"
	"roboticus/cmd/internal/cmdutil"
	"roboticus/internal/core"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/pelletier/go-toml/v2"
)

func printRepairActions(w io.Writer, actions []RepairAction, printed map[string]struct{}, includeRepaired bool) {
	if printed == nil {
		printed = map[string]struct{}{}
	}
	for _, action := range actions {
		if action.Status == "repaired" && !includeRepaired {
			continue
		}
		if action.Status != "repaired" && action.Status != "needs_manual_action" {
			continue
		}
		key := repairActionPrintKey(action)
		if _, ok := printed[key]; ok {
			continue
		}
		printed[key] = struct{}{}
		switch action.Status {
		case "repaired":
			_, _ = fmt.Fprintf(w, "Repair: %s repaired (%s)\n", action.Name, action.Detail)
		case "needs_manual_action":
			_, _ = fmt.Fprintf(w, "Repair: %s needs manual action (%s)\n", action.Name, action.Detail)
			if strings.TrimSpace(action.SuggestedCommand) != "" {
				_, _ = fmt.Fprintf(w, "Repair command: %s\n", action.SuggestedCommand)
			}
		}
	}
}

func repairActionPrintKey(action RepairAction) string {
	if action.Name == "stale_sidecars" && action.Status == "needs_manual_action" {
		return action.Name + "|" + action.Status
	}
	return strings.Join([]string{
		action.Name,
		action.Status,
		strings.TrimSpace(action.Detail),
		strings.TrimSpace(action.SuggestedCommand),
	}, "|")
}

// collectFirmwarePaths returns all candidate locations where FIRMWARE.toml
// might live for a given configPath, in priority order. The primary path
// is the configured agent workspace (where setup.go writes new firmware).
// The secondary path is filepath.Dir(configPath) — legacy pre-workspace
// installs left firmware there, and we still want to migrate those during
// a maintenance pass so stale firmware on disk doesn't break the runtime.
// Returns unique paths; deduplicates when workspace == parent-of-config.
func collectFirmwarePaths(configPath string) []string {
	seen := map[string]struct{}{}
	var out []string
	add := func(dir string) {
		if dir == "" {
			return
		}
		path := filepath.Join(dir, "FIRMWARE.toml")
		if _, dup := seen[path]; dup {
			return
		}
		seen[path] = struct{}{}
		out = append(out, path)
	}
	// Primary: configured workspace (operator intent).
	if cfg, err := core.LoadConfigFromFile(configPath); err == nil {
		add(cfg.Agent.Workspace)
	}
	// Secondary: legacy parent-of-config location.
	add(filepath.Dir(configPath))
	return out
}

func runUpdateMaintenance(configPath string) error {
	// Step 1: Create a backup before any modifications.
	backupPath, err := core.BackupConfigFile(configPath, 10, 30)
	if err != nil {
		fmt.Fprintf(os.Stderr, "warning: config backup failed: %v\n", err)
	} else if backupPath != "" {
		cmdutil.PrintNote("Config backed up to %s", backupPath)
	}

	// Step 2: Legacy config migrations. The ceiling heal runs FIRST: a config an
	// earlier updater bricked with threat_caution_ceiling="external" would fail the
	// canonical writer's validation and make the two migrations below skip.
	//
	// A migration error here means the write was REFUSED (the canonical writer
	// validates before writing) and the migration was skipped — deliberate
	// fail-closed: applying a splice on top of an already-invalid config compounds
	// the damage. Skipping must be LOUD and actionable, never a shrug the operator
	// scrolls past (the old raw writer applied migrations to any config, so a
	// silent skip here would be a silent regression).
	if err := applyThreatCeilingHealMigration(configPath); err != nil {
		fmt.Fprintf(os.Stderr, "MIGRATION SKIPPED -- config needs manual attention before migrations can apply: threat ceiling heal: %v\n", err)
	}
	if err := applyRemovedLegacyConfigMigration(configPath); err != nil {
		fmt.Fprintf(os.Stderr, "MIGRATION SKIPPED -- config needs manual attention before migrations can apply: legacy key removal: %v\n", err)
	}
	if err := applySecurityConfigMigration(configPath); err != nil {
		fmt.Fprintf(os.Stderr, "MIGRATION SKIPPED -- config needs manual attention before migrations can apply: security defaults: %v\n", err)
	}

	// Step 3: Firmware rules migration (TOML [[rules]] → [rules] table format).
	//
	// The personality setup flow writes FIRMWARE.toml to cfg.Agent.Workspace
	// (see cmd/configcmd/setup.go). Pre-v1.0.6 this maintenance path looked
	// for FIRMWARE.toml in filepath.Dir(configPath), which is the CONFIG
	// directory (~/.roboticus), not the WORKSPACE directory (typically
	// ~/.roboticus/workspace or operator-configured). That meant migration
	// silently skipped every operator who had a custom workspace — their
	// firmware stayed on the old [[rules]] format while the runtime moved
	// to [rules] table format.
	//
	// The fix is to resolve the workspace path from the loaded config. If
	// the config can't be loaded (e.g., first-time init or corrupt toml),
	// we fall back to the legacy parent-of-config path so pre-workspace
	// installs still migrate. As a safety net we ALSO attempt migration on
	// any stale FIRMWARE.toml that lingered in the config dir from older
	// versions — old file, new codebase should still migrate cleanly.
	for _, firmwarePath := range collectFirmwarePaths(configPath) {
		if _, err := os.Stat(firmwarePath); err != nil {
			continue
		}
		if migErr := migrateFirmwareRules(firmwarePath); migErr != nil {
			fmt.Fprintf(os.Stderr, "warning: firmware migration at %s: %v\n", firmwarePath, migErr)
		} else {
			cmdutil.PrintOK("Firmware rules migration OK (%s)", firmwarePath)
		}
	}
	if err := applyFirmwareApprovalsMigration(configPath, collectFirmwarePaths(configPath)); err != nil {
		fmt.Fprintf(os.Stderr, "MIGRATION SKIPPED -- config needs manual attention before migrations can apply: firmware approvals: %v\n", err)
	}

	// Step 4: Local config validation. Update maintenance must remain useful
	// even when the daemon is stopped or broken, so this deliberately avoids
	// daemon API health checks.
	if _, err := core.LoadConfigFromFile(configPath); err != nil {
		fmt.Fprintf(os.Stderr, "warning: post-update config validation: %v\n", err)
	} else {
		cmdutil.PrintOK("Post-update config validation OK")
	}

	return nil
}

// migrateFirmwareRules converts legacy [[rules]] TOML arrays to [rules] table format.
// This handles the firmware format change between Rust versions.
func migrateFirmwareRules(firmwarePath string) error {
	data, err := os.ReadFile(firmwarePath)
	if err != nil {
		return err
	}

	content := string(data)
	// Check if migration is needed: [[rules]] is the old format.
	if !strings.Contains(content, "[[rules]]") {
		return nil // Already in new format or no rules.
	}

	// Back up firmware before modification.
	backupPath := firmwarePath + ".bak." + time.Now().UTC().Format("20060102-150405")
	if err := os.WriteFile(backupPath, data, 0o644); err != nil {
		return fmt.Errorf("backup firmware: %w", err)
	}
	cmdutil.PrintNote("Firmware backed up to %s", backupPath)

	// Parse and re-serialize to normalize format.
	var parsed map[string]any
	if err := toml.Unmarshal(data, &parsed); err != nil {
		return fmt.Errorf("parse firmware TOML: %w", err)
	}

	// Re-marshal to normalize the format.
	out, err := toml.Marshal(parsed)
	if err != nil {
		return fmt.Errorf("re-serialize firmware: %w", err)
	}

	return os.WriteFile(firmwarePath, out, 0o644)
}

func applyRemovedLegacyConfigMigration(configPath string) error {
	data, err := os.ReadFile(configPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	lines := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	filtered := make([]string, 0, len(lines))
	changed := false
	for _, line := range lines {
		if strings.HasPrefix(strings.TrimSpace(line), "allowed_models") {
			changed = true
			continue
		}
		filtered = append(filtered, line)
	}
	if !changed {
		return nil
	}
	return writeMigratedConfig(configPath, []byte(strings.Join(filtered, "\n")))
}

// writeMigratedConfig lands a maintenance migration's rewrite of the LIVE config
// through the canonical raw writer: validated before writing (a bad splice is
// refused, never written exit-0), snapshot to backups/ first, atomic rename, 0600.
// ConfirmUnsafe is deliberate — the migration runs unattended inside `roboticus
// update` and only preserves settings already live in the operator's config, so
// pre-existing unsafe-filesystem settings must not fail the update closed. For the same reason it
// may write security and approvals (AllowAuthoritySurface): a migration moves the operator's own
// values, and an agency change still fails it.
func writeMigratedConfig(configPath string, content []byte) error {
	_, err := core.WriteConfigRawToPathWithOptions(configPath, content, core.ConfigPatchOptions{
		ConfirmUnsafe:         true,
		BackupExisting:        true,
		AllowAuthoritySurface: true,
	})
	return err
}

// applyThreatCeilingHealMigration durably repairs a security.threat_caution_ceiling
// value the validator rejects (an earlier version of the security migration wrote
// lowercase "external"). The loader already self-heals it IN MEMORY with a WARN on
// every boot; this writes the healed value back so the file stops being bricked —
// and so the canonical writer's validation stops refusing the sibling migrations.
func applyThreatCeilingHealMigration(configPath string) error {
	data, err := os.ReadFile(configPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	lines := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	changed := false
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, "threat_caution_ceiling") {
			continue
		}
		_, rest, ok := strings.Cut(line, "=")
		current := strings.Trim(strings.TrimSpace(rest), `"`)
		if !ok || current == "" {
			continue
		}
		healed, didHeal := core.NormalizeThreatCautionCeiling(current)
		if !didHeal {
			continue
		}
		key := line[:strings.Index(line, "threat_caution_ceiling")] + "threat_caution_ceiling"
		lines[i] = key + " = \"" + healed + "\""
		changed = true
	}
	if !changed {
		return nil
	}
	return writeMigratedConfig(configPath, []byte(strings.Join(lines, "\n")))
}

func applySecurityConfigMigration(configPath string) error {
	data, err := os.ReadFile(configPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	content := strings.ReplaceAll(string(data), "\r\n", "\n")
	if strings.Contains(content, "\n[security]\n") || strings.HasPrefix(content, "[security]\n") {
		return nil
	}

	// "External" must be the CANONICAL casing from ValidThreatCautionCeilings():
	// this migration used to write "external", which the validator rejects and the
	// loader self-heals with a WARN on every boot — the migration was planting the
	// exact bricked value the heal path exists to recover from. The canonical
	// writer's validation now refuses such a write outright.
	section := "\n" +
		"# Security defaults added during update migration.\n" +
		"[security]\n" +
		"deny_on_empty_allowlist = true\n" +
		"workspace_only = true\n" +
		"threat_caution_ceiling = \"External\"\n"

	if !strings.HasSuffix(content, "\n") {
		content += "\n"
	}
	return writeMigratedConfig(configPath, []byte(content+section))
}
