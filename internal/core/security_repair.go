package core

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/rs/zerolog/log"
)

// SecurityRepair describes one persisted security-config posture issue whose
// stored value can be safely NORMALIZED or TIGHTENED, and the change the apply
// path would write. It is the security analogue of ConfigRepair: the unit the
// mechanic security domain proposes (prompt-first) and the unit the apply path
// rewrites.
//
// SAFETY: a SecurityRepair only ever NORMALIZES (removes a blank/empty entry) or
// TIGHTENS posture (fails a permissive sandbox closed). It NEVER loosens posture
// — that is the operator's manual decision, surfaced separately and never
// auto-applied. proposedSecurityRepairsFor below is the single place that
// enforces this invariant, so it cannot drift across callers.
type SecurityRepair struct {
	// Field is the dotted config path being normalized/tightened
	// (e.g. "security.protected_paths" or
	// "security.filesystem.deny_on_empty_allowlist").
	Field string `json:"field"`
	// Detail describes the safe change in operator terms.
	Detail string `json:"detail"`
	// Kind is "normalize" (remove blank entry) or "tighten" (fail closed). It
	// exists so reports can prove no repair loosens posture.
	Kind string `json:"kind"`
}

// SecurityRepair kinds. normalize = remove a meaningless (blank) entry; tighten
// = move to a stricter (fail-closed) posture on an EXISTING key; enable = turn a
// safety subsystem ON (set a protection bool true, inserting the key/table if the
// operator never wrote it). All three only ever hold or raise posture — there is
// deliberately no "loosen".
const (
	SecurityRepairNormalize = "normalize"
	SecurityRepairTighten   = "tighten"
	SecurityRepairEnable    = "enable"
)

// Seed values for a from-scratch rate-limit enable. The per-IP HTTP limiter
// (internal/api/ratelimit.go) treats requests_per_window <= 0 as OFF, so enabling
// the flag without a positive limit would be silent theater; when the operator
// never set a limit we seed these canonical defaults (matching defaultServerConfig)
// so "enabled" actually enforces. An explicit operator value is never overwritten.
const (
	defaultRateLimitRequestsPerWindow = 100
	defaultRateLimitWindowSeconds     = 60
)

// ProposedSecurityRepairs inspects the config persisted at path and returns the
// list of REPAIRABLE security posture issues (blank path entries, a permissive
// fail-open sandbox) each with the safe normalize/tighten change the apply path
// would write. It runs against the RAW persisted TOML (not the load-healed
// in-memory config) for the same reason the config-repairer does: the apply path
// rewrites the on-disk file, so detection must see what is actually stored.
//
// MANUAL findings (keystore health, non-absolute paths, overbroad "/" allowlists)
// are NOT returned here — they need operator judgment and are never auto-applied.
// The security domain surfaces those separately from the loaded runtime config.
//
// A nil/empty result means there is nothing safe to auto-repair (or the config is
// absent).
func ProposedSecurityRepairs(path string) ([]SecurityRepair, error) {
	cfg, ok, err := rawPersistedConfig(path)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, nil
	}
	return proposedSecurityRepairsFor(cfg), nil
}

// proposedSecurityRepairsFor computes the safe security repairs for an
// already-loaded (raw, un-healed) Config. This is the SINGLE SOURCE of safe
// security-repair detection: both the propose path and the apply path consume it
// so they cannot drift. Every repair it emits is a normalize or a tighten; it
// emits no loosening change by construction.
func proposedSecurityRepairsFor(cfg Config) []SecurityRepair {
	var repairs []SecurityRepair

	pathLists := []struct {
		field string
		paths []string
	}{
		{"security.protected_paths", cfg.Security.ProtectedPaths},
		{"security.filesystem.script_allowed_paths", cfg.Security.Filesystem.ScriptAllowedPaths},
		{"security.filesystem.tool_allowed_paths", cfg.Security.Filesystem.ToolAllowedPaths},
	}
	for _, pl := range pathLists {
		if countBlankPathEntries(pl.paths) > 0 {
			repairs = append(repairs, SecurityRepair{
				Field:  pl.field,
				Detail: "remove blank/empty entries",
				Kind:   SecurityRepairNormalize,
			})
		}
	}

	// Fail-open sandbox: enabled with an empty allowlist and deny_on_empty=false
	// is permissive. Setting deny_on_empty=true fails closed — strictly a TIGHTEN.
	if cfg.Sandbox.Enabled && len(cfg.Sandbox.AllowedPaths) == 0 && !cfg.Security.Filesystem.DenyOnEmptyAllowlist {
		repairs = append(repairs, SecurityRepair{
			Field:  "security.filesystem.deny_on_empty_allowlist",
			Detail: "set deny_on_empty_allowlist=true (fail closed: sandbox enabled with empty allowlist)",
			Kind:   SecurityRepairTighten,
		})
	}

	// Disabled OS process sandbox: enabling it is a strict TIGHTEN. On Linux the
	// landlock shim confines spawned children to read+execute everywhere but write
	// only to /tmp, the workspace, and the allowlist — so an empty allowlist never
	// bricks them; on macOS/Windows it is a documented no-op. Off -> on only ever
	// adds confinement, never removes access.
	if !cfg.Sandbox.Enabled {
		repairs = append(repairs, SecurityRepair{
			Field:  "sandbox.enabled",
			Detail: "enable OS process sandboxing (confine spawned child processes)",
			Kind:   SecurityRepairEnable,
		})
	}

	// Disabled per-IP HTTP rate limiting: enabling it is a TIGHTEN. The apply seeds
	// a positive limit when unset so the flag actually enforces (see the seed consts).
	if !cfg.RateLimit.Enabled {
		repairs = append(repairs, SecurityRepair{
			Field:  "rate_limit.enabled",
			Detail: "enable per-IP HTTP rate limiting (seeds a default limit if unset)",
			Kind:   SecurityRepairEnable,
		})
	}

	// NO dkim.require_valid REPAIR. It used to be offered here with the detail
	// "require valid DKIM signatures (reject unsigned/invalid mail)", which told the
	// operator that confirming it closed the inbound-mail authentication hole.
	// Nothing rejected anything: internal/channel/dkim.go's verifier has no
	// production caller, and its canonicalization is self-admittedly wrong anyway.
	// A repair that claims a fix it does not perform is worse than no repair, because
	// the operator stops looking. Restore it when dkim.go is actually wired; the
	// posture report names the gap in the meantime.

	return repairs
}

// countBlankPathEntries returns how many entries in a path list are blank after
// trimming. Used both to detect a needed normalize and to drive the apply.
func countBlankPathEntries(paths []string) int {
	n := 0
	for _, p := range paths {
		if strings.TrimSpace(p) == "" {
			n++
		}
	}
	return n
}

// ApplySecurityRepairs applies the safe (normalize/tighten) security repairs to
// the persisted config at path and rewrites it, prompt-first by contract: it
// writes ONLY when confirmed is true. On confirm it (1) backs up the current
// TOML to the config backups/ dir, (2) applies the safe changes in memory
// (remove blank path entries; fail the sandbox closed), and (3) writes the
// validated config back via the canonical TOML writer so the on-disk file still
// passes Validate().
//
// It returns the repairs that were applied and the backup path. When confirmed
// is false it is a pure no-op (returns the would-be repairs with an empty backup
// path and writes nothing). When there are no safe repairs it is a no-op
// regardless of confirmed.
//
// SAFETY: it only ever removes blank entries (normalize) or sets
// deny_on_empty_allowlist=true (tighten). It never removes a non-blank entry,
// never broadens an allowlist, and never clears a deny — there is no code path
// that loosens posture.
//
// Rule 14: every outcome is logged — what was proposed, whether it was
// confirmed/declined, what was written, and the backup path.
func ApplySecurityRepairs(path string, confirmed bool) (applied []SecurityRepair, backupPath string, err error) {
	path = selectedConfigPath(path)
	cfg, ok, err := rawPersistedConfig(path)
	if err != nil {
		return nil, "", err
	}
	if !ok {
		return nil, "", nil
	}

	repairs := proposedSecurityRepairsFor(cfg)
	if len(repairs) == 0 {
		return nil, "", nil
	}

	if !confirmed {
		log.Info().
			Int("proposed", len(repairs)).
			Str("path", path).
			Msg("security_repair: safe repairs proposed but declined/unconfirmed; no rewrite performed")
		return repairs, "", nil
	}

	backupPath, err = BackupConfigFile(path, configRepairBackupMaxCount, configRepairBackupMaxAgeDays)
	if err != nil {
		return nil, "", fmt.Errorf("backup config before security repair: %w", err)
	}

	// Surgically apply each safe change in the raw file text — normalize blank
	// path entries (REMOVE blank array elements) and tighten the fail-open sandbox
	// (SET deny_on_empty_allowlist=true) — preserving comments + unrelated keys.
	// These mirror exactly what proposedSecurityRepairsFor detected; nothing here
	// can loosen posture.
	fieldTables := map[string]struct{ table, key string }{
		"security.protected_paths":                    {"security", "protected_paths"},
		"security.filesystem.script_allowed_paths":    {"security.filesystem", "script_allowed_paths"},
		"security.filesystem.tool_allowed_paths":      {"security.filesystem", "tool_allowed_paths"},
		"security.filesystem.deny_on_empty_allowlist": {"security.filesystem", "deny_on_empty_allowlist"},
		"sandbox.enabled":                             {"sandbox", "enabled"},
		"rate_limit.enabled":                          {"rate_limit", "enabled"},
		"dkim.require_valid":                          {"dkim", "require_valid"},
	}
	edit := func(lines []string) ([]string, error) {
		for _, r := range repairs {
			loc, ok := fieldTables[r.Field]
			if !ok {
				return nil, fmt.Errorf("security_repair: no surgical edit for field %q", r.Field)
			}
			switch r.Kind {
			case SecurityRepairNormalize:
				lines, err = removeBlankArrayElements(lines, loc.table, loc.key)
			case SecurityRepairTighten:
				lines, err = setScalarValue(lines, loc.table, loc.key, "true")
			case SecurityRepairEnable:
				// Insert the key/table when the operator never wrote it (a disabled
				// subsystem is often simply absent from the TOML).
				lines, err = setOrInsertScalarValue(lines, loc.table, loc.key, "true")
				if err == nil && r.Field == "rate_limit.enabled" {
					lines, err = seedRateLimitDefaults(lines, cfg)
				}
			default:
				return nil, fmt.Errorf("security_repair: unexpected kind %q for %q", r.Kind, r.Field)
			}
			if err != nil {
				return nil, err
			}
			log.Warn().
				Str("field", r.Field).
				Str("kind", r.Kind).
				Msgf("security: surgically applied %s repair to %s (%s)", r.Kind, r.Field, r.Detail)
		}
		return lines, nil
	}

	if err := surgicalRewriteConfig(path, backupPath, edit); err != nil {
		return nil, backupPath, err
	}

	log.Warn().
		Int("applied", len(repairs)).
		Str("path", path).
		Str("backup", backupPath).
		Msg("security_repair: confirmed; backed up original and surgically rewrote tightened/normalized config (comments preserved)")

	return repairs, backupPath, nil
}

// seedRateLimitDefaults inserts positive requests_per_window / window_seconds into
// [rate_limit] when the operator never set them, so that enabling the flag actually
// enforces (the HTTP limiter no-ops on a non-positive request budget). An explicit
// operator value is preserved — only an unset (0) field is seeded, so this never
// loosens an existing, tighter limit.
func seedRateLimitDefaults(lines []string, cfg Config) ([]string, error) {
	var err error
	if cfg.RateLimit.RequestsPerWindow <= 0 {
		if lines, err = setOrInsertScalarValue(lines, "rate_limit", "requests_per_window", strconv.Itoa(defaultRateLimitRequestsPerWindow)); err != nil {
			return nil, err
		}
	}
	if cfg.RateLimit.WindowSeconds <= 0 {
		if lines, err = setOrInsertScalarValue(lines, "rate_limit", "window_seconds", strconv.Itoa(defaultRateLimitWindowSeconds)); err != nil {
			return nil, err
		}
	}
	return lines, nil
}
