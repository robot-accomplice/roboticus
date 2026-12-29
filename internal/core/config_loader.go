package core

import (
	_ "embed"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"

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

// LoadConfigOrSeed loads the config, returning normalized DEFAULTS when the file does not exist
// yet. It is the EXPLICIT opt-in for a genuine first run.
//
// Use it only where "no config yet" is a legitimate state to proceed from -- never on a path that
// then WRITES the result back, which is how a missing file turns into a wiped config.
//
// Deprecated: prefer ConfigParser.ParseFile(). The new parser returns a
// structured ParseResult that distinguishes file-not-found, parse, and validation
// failures without string-matching error text. This function exists for backward
// compatibility during the migration.
func LoadConfigOrSeed(path string) (Config, error) {
	cfg, err := LoadConfigFromFile(path)
	if errors.Is(err, ErrNotFound) {
		return cfg, nil
	}
	return cfg, err
}

// LoadConfigFromFile reads and parses a TOML config file into a Config struct.
// It starts with DefaultConfig and overlays values from the file. Validation
// and path normalization are applied before returning.
//
// Deprecated: prefer ConfigParser.ParseFile(). The new parser returns a
// structured ParseResult with content hash, timing, and explicit stage errors.
// This function delegates to the package-level parser for backward compatibility
// during the migration.
func LoadConfigFromFile(path string) (Config, error) {
	result := packageParser.ParseFile(path)
	if result.Config == nil {
		return Config{}, result.Err
	}
	return *result.Config, result.Err
}

// LoadEffectiveConfigFromFile returns the config the daemon runs on: the file, the
// provider merges, and the process env/flag overrides (SetProcessConfigOverrides),
// validated. It is the boot decoder (cmdutil.LoadConfig) and it shares
// ParseFileForLifecycle with every hot reload, so boot and reload cannot produce
// different configs from the same file (KOP-437). Bundled defaults carry
// behavior-critical flags (e.g. reject_required_tool_choice for local OpenAI-compat
// providers), so no daemon path may load through plain LoadConfigFromFile.
//
// An empty path means the CLI found no config file: the result starts from the
// built-in defaults and still gets the merges and the overrides.
func LoadEffectiveConfigFromFile(path string) (Config, error) {
	if path == "" {
		// Same order as ParseBytes: heal aliases, then normalize paths.
		cfg := DefaultConfig()
		cfg.HealAliases()
		cfg.NormalizePaths()
		if err := cfg.completeEffective("built-in defaults"); err != nil {
			return cfg, err
		}
		return cfg, nil
	}
	cfg, err := packageParser.ParseFileForLifecycle(path)
	if err != nil {
		return Config{}, err
	}
	return *cfg, nil
}

// MarshalTOML serialises a Config as TOML bytes. Delegates to the package-level
// parser's marshal function so custom marshalers wired in tests are respected.
func MarshalTOML(cfg *Config) ([]byte, error) {
	return packageParser.Marshal(cfg)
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
			c.Providers[name] = mergeProviderConfig(existing, bcfg)
		}
	}
}

func mergeProviderConfig(existing, bcfg ProviderConfig) ProviderConfig {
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
	// Per-model temperature conformance is backfilled per MODEL, not per map. A
	// user who pins one model must keep the bundled entries for the others, or
	// those models stay unconformed and the provider rejects the request. Omitting
	// this backfill when #435 landed made the conformance inert on every config
	// that already declared the provider, which is every config in the field.
	if len(bcfg.Behavior.FixedTemperatureModels) > 0 {
		existing.Behavior.FixedTemperatureModels = mergeFixedTemperatureModels(existing.Behavior.FixedTemperatureModels, bcfg.Behavior.FixedTemperatureModels)
	}
	if !existing.IsLocal && bcfg.IsLocal {
		existing.IsLocal = true
	}
	// Embedding config must be backfilled too. Struct-serialized settings
	// (the norm) write every provider with empty embedding fields, which
	// otherwise shadow the embedding endpoint from the provider pack /
	// bundled defaults, silently degrading the semantic embedder to the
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
	return existing
}

func mergeFixedTemperatureModels(existing, defaults map[string]float64) map[string]float64 {
	merged := make(map[string]float64, len(defaults)+len(existing))
	for model, temp := range defaults {
		merged[model] = temp
	}
	// The user's explicit pin wins, and is applied last so it does.
	for model, temp := range existing {
		merged[model] = temp
	}
	return merged
}

// parseBundledProviders decodes the embedded bundled_providers.toml.
func parseBundledProviders() map[string]ProviderConfig {
	return parseProvidersTOML(bundledProvidersTOML)
}

var (
	bundledProvidersOnce   sync.Once
	bundledProvidersCached map[string]ProviderConfig
)

// DefaultModelForProvider returns the default model declared for provider in
// bundled_providers.toml (KOP-216). Returns "" when the provider has no
// declared default model.
func DefaultModelForProvider(provider string) string {
	bundledProvidersOnce.Do(func() {
		bundledProvidersCached = parseBundledProviders()
	})
	p, ok := bundledProvidersCached[strings.ToLower(strings.TrimSpace(provider))]
	if !ok {
		return ""
	}
	return strings.TrimSpace(p.DefaultModel)
}

// DefaultPrimaryModel returns the default primary model declared in
// bundled_providers.toml (KOP-216).
func DefaultPrimaryModel() string {
	return DefaultModelForProvider("anthropic")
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
			if current != "" {
				result[current] = cfg
			}
			current, extraTarget, cfg = parseLegacyProviderHeader(line, result)
			continue
		}
		if current == "" {
			continue
		}
		key, val, ok := splitLegacyKeyValue(line)
		if !ok {
			continue
		}
		if extraTarget != "" {
			if cfg.ExtraHeaders == nil {
				cfg.ExtraHeaders = make(map[string]string)
			}
			cfg.ExtraHeaders[key] = val
			continue
		}
		applyLegacyProviderField(&cfg, key, val)
	}
	if current != "" {
		result[current] = cfg
	}
	return result
}

func parseLegacyProviderHeader(line string, result map[string]ProviderConfig) (string, string, ProviderConfig) {
	inner := strings.TrimSuffix(strings.TrimPrefix(line, "[providers."), "]")
	if strings.HasSuffix(inner, ".extra_headers") {
		provName := strings.TrimSuffix(inner, ".extra_headers")
		if prev, ok := result[provName]; ok {
			return provName, provName, prev
		}
		return "", provName, ProviderConfig{}
	}
	return inner, "", ProviderConfig{}
}

func splitLegacyKeyValue(line string) (string, string, bool) {
	parts := strings.SplitN(line, "=", 2)
	if len(parts) != 2 {
		return "", "", false
	}
	key := strings.TrimSpace(parts[0])
	val := strings.Trim(strings.TrimSpace(parts[1]), "\"")
	return key, val, true
}

func applyLegacyProviderField(cfg *ProviderConfig, key, val string) {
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
		// Ignored, keys come from keystore, not env vars.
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
	case "cost_per_input_token", "cost_per_output_token":
		// Retired in favour of the pricing catalog. Existing configs carry these keys (every
		// serialized instance does, at 0.0), so they are accepted and ignored rather than
		// treated as unknown -- but they no longer set anything. See pricing.toml.
		log.Debug().Str("key", key).Msg("config: per-token rates now come from pricing.toml; this key is ignored")
	case "unmetered_reason":
		cfg.UnmeteredReason = val
	}
}
