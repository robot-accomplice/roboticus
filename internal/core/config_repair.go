package core

import (
	"fmt"
	"os"

	"github.com/rs/zerolog/log"
)

// ConfigRepair describes one persisted-config field whose on-disk value is
// invalid and the value the heal primitives would converge it onto. It is the
// unit the mechanic config-repairer proposes to the operator (prompt-first) and
// the unit the apply path rewrites.
type ConfigRepair struct {
	// Field is the dotted config path (e.g. "security.threat_caution_ceiling").
	Field string `json:"field"`
	// Current is the invalid value persisted in the TOML.
	Current string `json:"current"`
	// Proposed is the healed value the normalize primitive yields.
	Proposed string `json:"proposed"`
}

// configRepairBackupMaxCount and configRepairBackupMaxAgeDays bound the .bak
// retention the apply path keeps in the config backups/ dir. They mirror the
// BackupsConfig defaults (max_count=24) so config-repair backups age out the
// same way every other config backup does rather than accumulating forever.
const (
	configRepairBackupMaxCount   = 24
	configRepairBackupMaxAgeDays = 30
)

// rawPersistedConfig reads the on-disk TOML into a Config WITHOUT running the
// load-time heal primitives. LoadConfigFromFile self-heals
// threat_caution_ceiling and the claim-authority fields in memory before
// returning, which is exactly what makes the daemon boot clean — but it also
// means the healed values are the only thing a caller ever sees. The
// config-repairer must compare the RAW persisted values against what the heal
// would produce, so it reads the file directly here. Missing file -> no config
// present, so nothing to repair (returns ok=false).
func rawPersistedConfig(path string) (cfg Config, ok bool, err error) {
	path = selectedConfigPath(path)
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return Config{}, false, nil
		}
		return Config{}, false, fmt.Errorf("read config %s: %w", path, err)
	}
	cfg = DefaultConfig()
	if err := tomlUnmarshal(data, &cfg); err != nil {
		return Config{}, false, fmt.Errorf("parse config %s: %w", path, err)
	}
	return cfg, true, nil
}

// ProposedConfigRepairs inspects the config persisted at path and returns the
// list of fields whose stored value is invalid and would be healed, each with
// its current (invalid) and proposed (healed) value. It runs the SAME normalize
// primitives the load-time heal uses (NormalizeThreatCautionCeiling and the
// authority parse + per-field default) but does NOT mutate anything — it is a
// pure proposal so the mechanic can show it to the operator before any rewrite.
//
// This is the SINGLE SOURCE of config-repair detection. Future config-repair
// checks (e.g. dead provider/model references) add a detector below and append
// to the returned slice; both the CLI and the heartbeat report-only path consume
// this one function so they cannot drift.
//
// A nil/empty result means the persisted config is already valid (or absent).
func ProposedConfigRepairs(path string) ([]ConfigRepair, error) {
	cfg, ok, err := rawPersistedConfig(path)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, nil
	}
	return proposedConfigRepairsFor(cfg), nil
}

// proposedConfigRepairsFor computes the repair proposals for an already-loaded
// (raw, un-healed) Config. Split out so tests and the apply path can reuse the
// detection against an in-memory Config without re-reading the file.
func proposedConfigRepairsFor(cfg Config) []ConfigRepair {
	var repairs []ConfigRepair

	if healed, didHeal := NormalizeThreatCautionCeiling(cfg.Security.ThreatCautionCeiling); didHeal {
		repairs = append(repairs, ConfigRepair{
			Field:    "security.threat_caution_ceiling",
			Current:  cfg.Security.ThreatCautionCeiling,
			Proposed: healed,
		})
	}

	authorityFields := []struct {
		name string
		val  string
		def  string
	}{
		{"security.allowlist_authority", cfg.Security.AllowlistAuthority, "Peer"},
		{"security.trusted_authority", cfg.Security.TrustedAuthority, "Operator"},
		{"security.api_authority", cfg.Security.APIAuthority, "Operator"},
	}
	for _, f := range authorityFields {
		if f.val == "" {
			continue
		}
		if _, parseOK := ParseAuthorityLevel(f.val); parseOK {
			continue
		}
		repairs = append(repairs, ConfigRepair{
			Field:    f.name,
			Current:  f.val,
			Proposed: f.def,
		})
	}

	return repairs
}

// ApplyConfigRepairs heals the persisted config at path and rewrites it,
// prompt-first by contract: it writes ONLY when confirmed is true. On confirm it
// (1) backs up the current TOML to the config backups/ dir, (2) applies the heal
// primitives in memory, and (3) writes the validated, healed config back via the
// canonical TOML writer (MarshalTOML) so the on-disk file now passes Validate().
//
// It returns the repairs that were applied and the backup path. When confirmed
// is false it is a pure no-op (returns the would-be repairs with an empty backup
// path and writes nothing), so a decline leaves the TOML byte-for-byte
// unchanged. When there are no repairs it is a no-op regardless of confirmed.
//
// Rule 14: every outcome is logged — what was proposed, whether it was
// confirmed/declined, what was written, and the backup path.
//
// NOTE (comment preservation): MarshalTOML struct-serializes the Config, so any
// hand-authored comments or field ordering in the original TOML are NOT
// preserved by the rewrite. The operator accepted auto-rewrite, and the .bak
// captures the original verbatim, so the change is reversible. A
// comment-preserving (surgical, single-field) TOML writer is a follow-up.
func ApplyConfigRepairs(path string, confirmed bool) (applied []ConfigRepair, backupPath string, err error) {
	path = selectedConfigPath(path)
	cfg, ok, err := rawPersistedConfig(path)
	if err != nil {
		return nil, "", err
	}
	if !ok {
		return nil, "", nil
	}

	repairs := proposedConfigRepairsFor(cfg)
	if len(repairs) == 0 {
		return nil, "", nil
	}

	if !confirmed {
		log.Info().
			Int("proposed", len(repairs)).
			Str("path", path).
			Msg("config_repair: repairs proposed but declined/unconfirmed; no rewrite performed")
		return repairs, "", nil
	}

	backupPath, err = BackupConfigFile(path, configRepairBackupMaxCount, configRepairBackupMaxAgeDays)
	if err != nil {
		return nil, "", fmt.Errorf("backup config before repair: %w", err)
	}

	// Apply the heal primitives in memory (the same ones the load path uses), then
	// rewrite. healThreatCautionCeiling/healSecurityAuthorities log each change.
	cfg.healThreatCautionCeiling()
	cfg.healSecurityAuthorities()

	if err := cfg.Validate(); err != nil {
		return nil, backupPath, fmt.Errorf("healed config failed validation (refusing to write): %w", err)
	}

	tomlBytes, err := MarshalTOML(&cfg)
	if err != nil {
		return nil, backupPath, fmt.Errorf("marshal healed config: %w", err)
	}
	if err := os.WriteFile(path, tomlBytes, 0o600); err != nil {
		return nil, backupPath, fmt.Errorf("write healed config %s: %w", path, err)
	}

	log.Warn().
		Int("applied", len(repairs)).
		Str("path", path).
		Str("backup", backupPath).
		Msg("config_repair: confirmed; backed up original and rewrote healed config")

	return repairs, backupPath, nil
}
