package core

import (
	_ "embed"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/pelletier/go-toml/v2"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
)

// ParseLogLevel maps a config log_level string to a zerolog level, defaulting
// to info for empty/unknown values. Shared by the CLI boot path (cmd/root.go)
// and the config hot-reload logging reloader so both interpret
// agent.log_level identically.
func ParseLogLevel(s string) zerolog.Level {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "trace":
		return zerolog.TraceLevel
	case "debug":
		return zerolog.DebugLevel
	case "warn", "warning":
		return zerolog.WarnLevel
	case "error":
		return zerolog.ErrorLevel
	case "fatal":
		return zerolog.FatalLevel
	default:
		return zerolog.InfoLevel
	}
}

var (
	tomlUnmarshal = toml.Unmarshal
	tomlMarshal   = toml.Marshal
)

//go:embed bundled_providers.toml
var bundledProvidersTOML string

// LoadConfigFromFile reads and parses a TOML config file into a Config struct.
// It starts with DefaultConfig and overlays values from the file.
//
// v1.0.6: path fields are normalized (tilde-expanded) before return. Pre-fix,
// callers that used LoadConfigFromFile directly (bypassing
// cmdutil.LoadConfig's wrapper, which DID call NormalizePaths) got back
// literal "~/.roboticus/workspace" strings. That broke downstream
// os.Stat / os.Open calls silently — the firmware-migration path was
// the P1-G audit finding where a default config with
// `workspace = "~/.roboticus/workspace"` never matched any real file.
// Normalizing here means no caller can skip the step even if they don't
// realize it exists.
// LoadConfigOrSeed loads the config, returning normalized DEFAULTS when the file does not exist
// yet. It is the EXPLICIT opt-in for a genuine first run.
//
// Use it only where "no config yet" is a legitimate state to proceed from -- never on a path that
// then WRITES the result back, which is how a missing file turns into a wiped config.
func LoadConfigOrSeed(path string) (Config, error) {
	cfg, err := LoadConfigFromFile(path)
	if errors.Is(err, ErrNotFound) {
		return cfg, nil
	}
	return cfg, err
}

func LoadConfigFromFile(path string) (Config, error) {
	cfg := DefaultConfig()
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			// DefaultConfig carries literal "~/..." paths too — normalize so the
			// file-not-found branch matches the file-present branch.
			cfg.NormalizePaths()
			// Defaults are returned for a first run, but an ERROR is returned WITH them.
			//
			// This used to return (defaults, nil), which let a caller act on a fabricated config while
			// believing it had read the operator's. The worst case is not a bad write, it is a silent
			// SECURITY-POSTURE swap: a reader handed a path that does not resolve gets
			// security.network_allowed, the filesystem allowlist, and agency authority at their DEFAULTS,
			// and proceeds as if the operator had chosen them. 19 of the 21 callers in the tree only read.
			//
			// A loader cannot know whether a missing file means "first run, seed me" or "you were handed
			// the wrong path", so it must not decide. Callers that have established seeding is correct
			// call LoadConfigOrSeed and say so.
			return cfg, fmt.Errorf("%w: config file %s", ErrNotFound, path)
		}
		return cfg, fmt.Errorf("read config: %w", err)
	}
	if err := tomlUnmarshal(data, &cfg); err != nil {
		return cfg, fmt.Errorf("parse config %s: %w", path, err)
	}
	// Resolve roboticus alias: working_budget_pct overrides working_budget when set.
	if cfg.Memory.WorkingBudgetPct != 0 {
		cfg.Memory.WorkingBudget = cfg.Memory.WorkingBudgetPct
	}
	// Self-heal a bricked security.threat_caution_ceiling in-memory: an existing
	// TOML carrying a stale-schema value (e.g. the UI-offered "medium") would
	// otherwise fail Validate() forever, blocking every config save. Healing here
	// (the single load entrypoint) unbricks the daemon on next start without the
	// operator hand-editing TOML; the heal logs loudly what it changed.
	cfg.healThreatCautionCeiling()
	// Self-heal stored-but-invalid claim-authority strings (e.g. the phantom
	// "None" the old UI schema offered) so an existing TOML does not newly brick
	// Validate() now that these fields are parsed and enforced.
	cfg.healSecurityAuthorities()
	cfg.NormalizePaths()
	return cfg, nil
}

// LoadEffectiveConfigFromFile loads a config file and applies the same
// provider-merge sequence as the boot path (cmdutil.LoadConfig): provider-pack
// overlay, then bundled provider defaults. The ConfigWatcher hot-reload path
// MUST use this rather than LoadConfigFromFile: bundled defaults carry
// behavior-critical flags (e.g. reject_required_tool_choice for local
// OpenAI-compat providers), and a reload that skips the merges would silently
// strip them, regressing behavior the boot config had.
//
// Boot-time viper env/flag overlays (ROBOTICUS_*) are intentionally not
// reproduced here: they are process-start inputs, and the file is the
// canonical live source once the daemon is running.
func LoadEffectiveConfigFromFile(path string) (Config, error) {
	cfg, err := LoadConfigFromFile(path)
	if err != nil {
		return cfg, err
	}
	if err := cfg.MergeProviderPackFromFile(cfg.ProvidersFile); err != nil {
		return cfg, err
	}
	cfg.MergeBundledProviders()
	return cfg, nil
}

// MarshalTOML serialises a Config as TOML bytes.
func MarshalTOML(cfg *Config) ([]byte, error) {
	return tomlMarshal(cfg)
}

// MergeBundledProviders adds embedded fallback provider configs for well-known
// services. User-defined providers and provider-pack entries take precedence.
func (c *Config) MergeBundledProviders() {
	c.mergeProviderDefaults(parseBundledProviders())
}

// MergeProviderPackFromFile merges refreshable provider metadata from
// providers.toml. Missing files are allowed: embedded bundled providers remain
// the fallback for fresh installs or fully user-managed configurations.
func (c *Config) MergeProviderPackFromFile(path string) error {
	path = strings.TrimSpace(path)
	if path == "" {
		return nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("read provider pack %s: %w", path, err)
	}
	c.mergeProviderDefaults(parseProvidersTOML(string(data)))
	return nil
}

func (c *Config) mergeProviderDefaults(defaults map[string]ProviderConfig) {
	if c.Providers == nil {
		c.Providers = make(map[string]ProviderConfig)
	}
	// Build disabled set for O(1) lookup.
	disabledSet := make(map[string]bool, len(c.DisabledBundledProviders))
	for _, d := range c.DisabledBundledProviders {
		disabledSet[strings.ToLower(strings.TrimSpace(d))] = true
	}

	for name, bcfg := range defaults {
		if disabledSet[strings.ToLower(name)] {
			continue
		}
		if existing, exists := c.Providers[name]; !exists {
			c.Providers[name] = bcfg
		} else {
			// Merge bundled defaults into user config for fields the user didn't set.
			if existing.URL == "" {
				existing.URL = bcfg.URL
			}
			if existing.Tier == "" {
				existing.Tier = bcfg.Tier
			}
			if existing.Format == "" {
				existing.Format = bcfg.Format
			}
			if existing.ChatPath == "" {
				existing.ChatPath = bcfg.ChatPath
			}
			if existing.BalancePath == "" {
				existing.BalancePath = bcfg.BalancePath
			}
			if existing.APIKeyRef == "" {
				existing.APIKeyRef = bcfg.APIKeyRef
			}
			if existing.Behavior.RequireReasoningContentForToolCalls == nil {
				existing.Behavior.RequireReasoningContentForToolCalls = bcfg.Behavior.RequireReasoningContentForToolCalls
			}
			if existing.Behavior.RejectImageContent == nil {
				existing.Behavior.RejectImageContent = bcfg.Behavior.RejectImageContent
			}
			if existing.Behavior.RejectRequiredToolChoice == nil {
				existing.Behavior.RejectRequiredToolChoice = bcfg.Behavior.RejectRequiredToolChoice
			}
			if !existing.IsLocal && bcfg.IsLocal {
				existing.IsLocal = true
			}
			// Embedding config must be backfilled too. Struct-serialized settings
			// (the norm) write every provider with empty embedding fields, which
			// otherwise shadow the embedding endpoint from the provider pack /
			// bundled defaults — silently degrading the semantic embedder to the
			// n-gram floor.
			if existing.EmbeddingPath == "" {
				existing.EmbeddingPath = bcfg.EmbeddingPath
			}
			if existing.EmbeddingModel == "" {
				existing.EmbeddingModel = bcfg.EmbeddingModel
			}
			if existing.EmbeddingDimensions == 0 {
				existing.EmbeddingDimensions = bcfg.EmbeddingDimensions
			}
			c.Providers[name] = existing
		}
	}
}

// parseBundledProviders decodes the embedded bundled_providers.toml.
func parseBundledProviders() map[string]ProviderConfig {
	return parseProvidersTOML(bundledProvidersTOML)
}

// parseProvidersTOML decodes the simple provider pack shape used by bundled
// providers and registry-refreshable providers.toml.
func parseProvidersTOML(data string) map[string]ProviderConfig {
	var pack struct {
		Providers map[string]ProviderConfig `toml:"providers"`
	}
	if err := tomlUnmarshal([]byte(data), &pack); err == nil && len(pack.Providers) > 0 {
		return pack.Providers
	} else if err != nil {
		log.Warn().Err(err).Msg("config: provider pack TOML decode failed, trying legacy parser")
	}
	return parseProvidersTOMLLegacy(data)
}

func parseProvidersTOMLLegacy(data string) map[string]ProviderConfig {
	result := make(map[string]ProviderConfig)

	var current string     // e.g. "ollama"
	var extraTarget string // non-empty when inside [providers.<name>.extra_headers]
	var cfg ProviderConfig
	for _, line := range strings.Split(data, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "[providers.") {
			// Flush the previous provider.
			if current != "" {
				result[current] = cfg
			}
			inner := strings.TrimPrefix(line, "[providers.")
			inner = strings.TrimSuffix(inner, "]")
			// Check for sub-table like "anthropic.extra_headers".
			if strings.HasSuffix(inner, ".extra_headers") {
				provName := strings.TrimSuffix(inner, ".extra_headers")
				extraTarget = provName
				// Retrieve the already-stored provider to attach headers.
				if prev, ok := result[provName]; ok {
					current = provName
					cfg = prev
				}
			} else {
				extraTarget = ""
				current = inner
				cfg = ProviderConfig{}
			}
			continue
		}
		if current == "" {
			continue
		}
		parts := strings.SplitN(line, "=", 2)
		if len(parts) != 2 {
			continue
		}
		key := strings.TrimSpace(parts[0])
		val := strings.TrimSpace(parts[1])
		val = strings.Trim(val, "\"")

		// If we are inside an extra_headers sub-table, store as header.
		if extraTarget != "" {
			if cfg.ExtraHeaders == nil {
				cfg.ExtraHeaders = make(map[string]string)
			}
			cfg.ExtraHeaders[key] = val
			continue
		}

		switch key {
		case "url":
			cfg.URL = val
		case "tier":
			cfg.Tier = val
		case "format":
			cfg.Format = val
		case "chat_path":
			cfg.ChatPath = val
		case "balance_path":
			cfg.BalancePath = val
		case "api_key_env":
			// Ignored — keys come from keystore, not env vars.
		case "api_key_ref":
			cfg.APIKeyRef = val
		case "is_local":
			cfg.IsLocal = val == "true"
		case "auth_header":
			cfg.AuthHeader = val
		case "embedding_path":
			cfg.EmbeddingPath = val
		case "embedding_model":
			cfg.EmbeddingModel = val
		case "embedding_dimensions":
			if _, err := fmt.Sscanf(val, "%d", &cfg.EmbeddingDimensions); err != nil {
				log.Warn().Err(err).Str("key", "embedding_dimensions").Str("val", val).Msg("config: invalid integer")
			}
		case "cost_per_input_token":
			if _, err := fmt.Sscanf(val, "%f", &cfg.CostPerInputToken); err != nil {
				log.Warn().Err(err).Str("key", "cost_per_input_token").Str("val", val).Msg("config: invalid float")
			}
		case "cost_per_output_token":
			if _, err := fmt.Sscanf(val, "%f", &cfg.CostPerOutputToken); err != nil {
				log.Warn().Err(err).Str("key", "cost_per_output_token").Str("val", val).Msg("config: invalid float")
			}
		}
	}
	if current != "" {
		result[current] = cfg
	}
	return result
}
