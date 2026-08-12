package core

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/rs/zerolog/log"
)

// legacyBundledChatProvider is the pre-rename provider prefix some installs still
// carry in models.primary ("bundled-chat/bundled-local"). The bundled chat host's
// real provider is now bundled-llama.cpp (llm.BundledRuntimeName); the stale prefix no
// longer resolves, so RouteIsLocal reads the local primary as NON-local (which also
// bypasses the maintenance workspace-judge local-slot guard) and the Models UI shows
// "no data". currentBundledChatProvider is BundledChatRoutePrefix, not a second copy of it:
// the name has exactly one declaration (BundledRuntimeName) and everything else derives.
const (
	legacyBundledChatProvider = "bundled-chat/"
	// legacyBundledEngineValue is the retired bare token for memory.embedding_engine.
	// The canonical value is core.BundledRuntimeName ("bundled-llama.cpp"); the runtime
	// accepts the legacy token on read, and the mechanic offers to rewrite it (below).
	legacyBundledEngineValue   = "bundled"
	currentBundledChatProvider = BundledChatRoutePrefix
	// legacyBundledLocalModel is the RETIRED opaque model placeholder that used to stand
	// in for the bundled chat host's model in models.primary. It named no real GGUF, so
	// status/routing could not show what actually served turns; it is healed to
	// BundledChatCanonicalPrimary (the real packaged-floor route).
	legacyBundledLocalModel = "bundled-local"
)

// legacyDefaultToolSearchTopK is the pre-lean-base tool_search.top_k default (Rust parity: 15).
// An install created before the lean 3-tool base persisted an explicit top_k=15, which keeps
// ~15 full tool schemas in every prompt and defeats the lean base the responsiveness work
// established. We migrate ONLY this exact old-default value to the current default; a top_k the
// operator deliberately set to anything else is intentional tuning and is left untouched
// (advise, don't parent). Someone who genuinely wanted exactly 15 is indistinguishable from
// never-touched — the inherent limit of a default-drift migration, accepted here (#40).
const legacyDefaultToolSearchTopK = 15

// healLegacyToolSearchTopK converges the stale old-default top_k (15) onto the current default,
// leaving every other value (including 0 = "use default", and any operator custom) unchanged.
func healLegacyToolSearchTopK(current int) int {
	if current == legacyDefaultToolSearchTopK {
		return defaultToolSearchConfig().TopK
	}
	return current
}

// legacyInertAutonomyMaxReactTurns is the value agent.autonomy_max_react_turns shipped with while
// the knob was NEVER consumed: the loop used a hardcoded ceiling regardless. Its provenance was
// "Rust parity: 10 turns (was 25)" -- an inherited number, never measured and never observed in
// effect, so it encodes no operator intent and is indistinguishable from "never touched". The
// ceiling that IS measured is DefaultMaxReactTurns (a complex web workflow takes ~30 turns).
// Converging the inherited value onto 0 (auto) therefore RAISES the floor to the measured number
// rather than cutting live installs to a figure nobody chose. Any OTHER value is deliberate
// tuning and is left alone (advise, don't parent).
const legacyInertAutonomyMaxReactTurns = 10

// healLegacyAutonomyMaxReactTurns converges the stale inert default onto 0 (auto), leaving every
// other value -- including an operator's deliberate ceiling -- unchanged.
func healLegacyAutonomyMaxReactTurns(current int) int {
	if current == legacyInertAutonomyMaxReactTurns {
		return 0
	}
	return current
}

// migrateLegacyBundledChatModelID heals a stale bundled chat routing id to the current
// canonical form. Two heals: (1) the retired opaque "bundled-local" model placeholder —
// under EITHER the legacy "bundled-chat/" or current "bundled-llama.cpp/" prefix — becomes
// BundledChatCanonicalPrimary, so a healed models.primary names the REAL packaged-floor GGUF
// instead of an opaque token (a genuine pin is written by syncBundledChatPrimary, not here);
// (2) the legacy provider prefix on any other bundled id modernizes to bundled-llama.cpp,
// preserving a real pinned model name. Returns (id, false) unchanged for any non-bundled id.
func migrateLegacyBundledChatModelID(id string) (string, bool) {
	if id == legacyBundledChatProvider+legacyBundledLocalModel ||
		id == currentBundledChatProvider+legacyBundledLocalModel {
		return BundledChatCanonicalPrimary, true
	}
	if rest, ok := strings.CutPrefix(id, legacyBundledChatProvider); ok {
		return currentBundledChatProvider + rest, true
	}
	return id, false
}

// ConfigRepair describes one persisted-config field whose on-disk value is
// invalid and the value the heal primitives would converge it onto. It is the
// unit the mechanic config domain proposes to the operator (prompt-first, via
// `roboticus mechanic repair`) and the unit the apply path rewrites.
type ConfigRepair struct {
	// Field is the dotted config path (e.g. "security.threat_caution_ceiling").
	Field string `json:"field"`
	// Current is the invalid value persisted in the TOML.
	Current string `json:"current"`
	// Proposed is the healed value the normalize primitive yields.
	Proposed string `json:"proposed"`
	// Reason is an optional human-facing note (e.g. a deprecation statement) surfaced
	// with the proposal so the operator understands WHY the rewrite is offered.
	Reason string `json:"reason,omitempty"`
}

// configRepairBackupMaxCount and configRepairBackupMaxAgeDays bound the .bak
// retention the apply path keeps in the config backups/ dir. They mirror the
// BackupsConfig defaults (max_count=24) so config-repair backups age out the
// same way every other config backup does rather than accumulating forever.
const (
	configRepairBackupMaxCount   = ConfigBackupMaxCount
	configRepairBackupMaxAgeDays = ConfigBackupMaxAgeDays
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

	// Stale bundled chat-host provider rename ("bundled-chat/…" -> "bundled-llama.cpp/…").
	// An install that pinned the local chat host before the provider rename carries an id
	// that no longer resolves: the Models routing shows "no data" and RouteIsLocal reads
	// it as non-local. Migrate models.primary to the current provider on repair/upgrade.
	if migrated, changed := migrateLegacyBundledChatModelID(cfg.Models.Primary); changed {
		// Pin-aware heal: when the retired placeholder healed to the packaged-floor route
		// but this config actually pins a local_chat_host GGUF, name THAT model instead so
		// the healed primary matches what the bundled host really serves (not the floor).
		if migrated == BundledChatCanonicalPrimary {
			if f := strings.TrimSpace(cfg.Models.LocalChatHost.GGUF.File); f != "" {
				migrated = currentBundledChatProvider + f
			}
		}
		repairs = append(repairs, ConfigRepair{
			Field:    "models.primary",
			Current:  cfg.Models.Primary,
			Proposed: migrated,
		})
	}

	// Stale pre-lean-base tool_search.top_k default (15 -> the lean 3-tool base). See
	// legacyDefaultToolSearchTopK: only the exact old default migrates; custom values are left.
	if healed := healLegacyAutonomyMaxReactTurns(cfg.Agent.AutonomyMaxReactTurns); healed != cfg.Agent.AutonomyMaxReactTurns {
		repairs = append(repairs, ConfigRepair{
			Field:    "agent.autonomy_max_react_turns",
			Current:  fmt.Sprintf("%d", cfg.Agent.AutonomyMaxReactTurns),
			Proposed: fmt.Sprintf("%d", healed),
		})
	}
	if healed := healLegacyToolSearchTopK(cfg.ToolSearch.TopK); healed != cfg.ToolSearch.TopK {
		repairs = append(repairs, ConfigRepair{
			Field:    "tool_search.top_k",
			Current:  fmt.Sprintf("%d", cfg.ToolSearch.TopK),
			Proposed: fmt.Sprintf("%d", healed),
		})
	}

	// Retired embedding-engine token: the bare "bundled" is accepted on read but the
	// canonical runtime name is bundled-llama.cpp -- there is exactly one bundled sidecar
	// provider and the bare token is deprecated. Offer the prompt-first rewrite so a config
	// stops carrying it. See rule bundled-llama-cpp-is-the-only-bundled-runtime-name.
	if strings.TrimSpace(cfg.Memory.EmbeddingEngine) == legacyBundledEngineValue {
		repairs = append(repairs, ConfigRepair{
			Field:    "memory.embedding_engine",
			Current:  cfg.Memory.EmbeddingEngine,
			Proposed: BundledRuntimeName,
			Reason:   "\"bundled\" is deprecated terminology; the bundled runtime is named " + BundledRuntimeName,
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
// COMMENT PRESERVATION (follow-up 3, 2026-06-18): the rewrite is now a SURGICAL,
// comment-preserving edit that changes ONLY the touched keys (via the helpers in
// toml_surgical_edit.go), leaving every operator comment, field ordering, and
// unrelated key byte-identical. The .bak still captures the original verbatim,
// and after the surgical edit the result is re-parsed + Validated; if the edit
// somehow produced invalid TOML it is restored from the .bak and the call fails
// loud rather than persisting a broken config.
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

	// Surgically heal each repaired field in the raw file text. Each repair maps
	// to a single scalar SET; healing logs are emitted via the heal primitives'
	// counterparts here so the change record matches the in-memory heal path.
	edit := func(lines []string) ([]string, error) {
		for _, r := range repairs {
			switch r.Field {
			case "security.threat_caution_ceiling":
				lines, err = setScalarValue(lines, "security", "threat_caution_ceiling", quoteTOML(r.Proposed))
			case "security.allowlist_authority":
				lines, err = setScalarValue(lines, "security", "allowlist_authority", quoteTOML(r.Proposed))
			case "security.trusted_authority":
				lines, err = setScalarValue(lines, "security", "trusted_authority", quoteTOML(r.Proposed))
			case "security.api_authority":
				lines, err = setScalarValue(lines, "security", "api_authority", quoteTOML(r.Proposed))
			case "models.primary":
				lines, err = setScalarValue(lines, "models", "primary", quoteTOML(r.Proposed))
			case "tool_search.top_k":
				// Integer scalar: write the bare number, not a quoted string.
				lines, err = setScalarValue(lines, "tool_search", "top_k", r.Proposed)
			case "memory.embedding_engine":
				lines, err = setScalarValue(lines, "memory", "embedding_engine", quoteTOML(r.Proposed))
			default:
				return nil, fmt.Errorf("config_repair: no surgical edit for field %q", r.Field)
			}
			if err != nil {
				return nil, err
			}
			log.Warn().
				Str("field", r.Field).
				Str("from", r.Current).
				Str("to", r.Proposed).
				Msgf("config: surgically healed %s %q -> %q", r.Field, r.Current, r.Proposed)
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
		Msg("config_repair: confirmed; backed up original and surgically rewrote healed config (comments preserved)")

	return repairs, backupPath, nil
}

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
	reparsed.healAliases()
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
