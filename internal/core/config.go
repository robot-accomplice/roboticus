package core

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
)

// Config is the top-level application configuration, loaded from TOML.
//
// It is a struct of structs (56 of 59 fields are typed sections), and internal/core is a shared
// config+primitives LEAF that ~60 packages import. That shape has been raised as a god package
// (audit 2026-07-16, H2: "72 files, imported by 59") and the premise was measured and rejected;
// recorded here so it is not re-raised:
//
//   - Of the 60 importers, only TWO need a sub-config type. 35 take the whole *Config, and 50 need
//     primitives (errors/logging/ctx). Relocating sub-structs into domain packages -- the obvious
//     "fix" -- therefore addresses 2 of 60, while making core's dependency CONE bigger. It was
//     tried and reverted (security, wallet); the wallet attempt pulled net/http into core and
//     tripped TestArchitecture_CoreDoesNotDependOnNetHTTP.
//   - It is also anti-idiomatic: it pushes TOML tags INTO domains. The Go answer, which this
//     codebase already demonstrates in internal/mail + internal/mailruntime, is the reverse: the
//     DOMAIN owns a tag-free config describing what it needs, an adapter translates, and the
//     composition root wires. See internal/browserruntime for the second instance.
//   - So the real target is not this struct. It is the 35 packages that take the whole *Config as
//     a parameter -- the widest possible interface, every domain seeing every other domain's
//     settings. Each one converted to the mailruntime shape is one fewer.
//
// The remaining blocker is recorded in Release Truth: agency's types cannot leave core until
// internal/agency stops importing internal/db (db -> agency -> db), which is H9, not H2.
type Config struct {
	Agent     AgentConfig               `json:"agent" toml:"agent" mapstructure:"agent"`
	Server    ServerConfig              `json:"server" toml:"server" mapstructure:"server"`
	Database  DatabaseConfig            `json:"database" toml:"database" mapstructure:"database"`
	Models    ModelsConfig              `json:"models" toml:"models" mapstructure:"models"`
	Providers map[string]ProviderConfig `json:"providers" toml:"providers" mapstructure:"providers"`
	// ProvidersFile points at the refreshable provider metadata pack.
	// Operator config wins over this pack; the pack wins over embedded defaults.
	ProvidersFile string              `json:"providers_file,omitempty" toml:"providers_file" mapstructure:"providers_file"`
	Memory        MemoryConfig        `json:"memory" toml:"memory" mapstructure:"memory"`
	Cache         CacheConfig         `json:"cache" toml:"cache" mapstructure:"cache"`
	Treasury      TreasuryConfig      `json:"treasury" toml:"treasury" mapstructure:"treasury"`
	Channels      ChannelsConfig      `json:"channels" toml:"channels" mapstructure:"channels"`
	Security      SecurityConfig      `json:"security" toml:"security" mapstructure:"security"`
	Skills        SkillsConfig        `json:"skills" toml:"skills" mapstructure:"skills"`
	Session       SessionConfig       `json:"session" toml:"session" mapstructure:"session"`
	Wallet        WalletConfig        `json:"wallet" toml:"wallet" mapstructure:"wallet"`
	Plugins       PluginsConfig       `json:"plugins" toml:"plugins" mapstructure:"plugins"`
	Apps          AppsConfig          `json:"apps" toml:"apps" mapstructure:"apps"`
	Approvals     ApprovalsConfig     `json:"approvals" toml:"approvals" mapstructure:"approvals"`
	Abuse         AbuseConfig         `json:"abuse" toml:"abuse" mapstructure:"abuse"`
	RateLimit     RateLimitConfig     `json:"rate_limit" toml:"rate_limit" mapstructure:"rate_limit"`
	Agency        AgencyConfig        `json:"agency" toml:"agency" mapstructure:"agency"`
	MCP           MCPConfig           `json:"mcp" toml:"mcp" mapstructure:"mcp"`
	Matrix        MatrixChannelConfig `json:"matrix" toml:"matrix" mapstructure:"matrix"`
	Sandbox       SandboxCfg          `json:"sandbox" toml:"sandbox" mapstructure:"sandbox"`
	Retention     RetentionConfig     `json:"retention" toml:"retention" mapstructure:"retention"`
	Sessions      SessionsConfig      `json:"sessions" toml:"sessions" mapstructure:"sessions"`
	Classifier    ClassifierConfig    `json:"classifier" toml:"classifier" mapstructure:"classifier"`
	Planner       PlannerConfig       `json:"planner" toml:"planner" mapstructure:"planner"`
	Themes        ThemesConfig        `json:"themes" toml:"themes" mapstructure:"themes"`
	DKIM          DKIMConfig          `json:"dkim" toml:"dkim" mapstructure:"dkim"`
	CORS          CORSConfig          `json:"cors" toml:"cors" mapstructure:"cors"`
	Revenue       RevenueConfig       `json:"revenue" toml:"revenue" mapstructure:"revenue"`
	Heartbeat     HeartbeatConfig     `json:"heartbeat" toml:"heartbeat" mapstructure:"heartbeat"`

	// New roboticus-compatible sections.
	CircuitBreaker           CircuitBreakerConfig `json:"circuit_breaker" toml:"circuit_breaker" mapstructure:"circuit_breaker"`
	SelfFunding              SelfFundingConfig    `json:"self_funding" toml:"self_funding" mapstructure:"self_funding"`
	Yield                    YieldConfig          `json:"yield" toml:"yield" mapstructure:"yield"`
	A2A                      A2AConfig            `json:"a2a" toml:"a2a" mapstructure:"a2a"`
	Context                  ContextConfig        `json:"context" toml:"context" mapstructure:"context"`
	Browser                  BrowserConfig        `json:"browser" toml:"browser" mapstructure:"browser"`
	Daemon                   DaemonConfig         `json:"daemon" toml:"daemon" mapstructure:"daemon"`
	Update                   UpdateConfig         `json:"update" toml:"update" mapstructure:"update"`
	TierAdapt                TierAdaptConfig      `json:"tier_adapt" toml:"tier_adapt" mapstructure:"tier_adapt"`
	Personality              PersonalityConfig    `json:"personality" toml:"personality" mapstructure:"personality"`
	Digest                   DigestConfig         `json:"digest" toml:"digest" mapstructure:"digest"`
	Compaction               CompactionConfig     `json:"compaction" toml:"compaction" mapstructure:"compaction"`
	Learning                 LearningConfig       `json:"learning" toml:"learning" mapstructure:"learning"`
	Multimodal               MultimodalConfig     `json:"multimodal" toml:"multimodal" mapstructure:"multimodal"`
	Voice                    VoiceRuntimeConfig   `json:"voice" toml:"voice" mapstructure:"voice"`
	Listen                   ListenConfig         `json:"listen" toml:"listen" mapstructure:"listen"`
	Camera                   CameraConfig         `json:"camera" toml:"camera" mapstructure:"camera"`
	Knowledge                KnowledgeConfig      `json:"knowledge" toml:"knowledge" mapstructure:"knowledge"`
	Workspace                WorkspaceCfg         `json:"workspace" toml:"workspace" mapstructure:"workspace"`
	Devices                  DeviceConfig         `json:"devices" toml:"devices" mapstructure:"devices"`
	Discovery                DiscoveryConfig      `json:"discovery" toml:"discovery" mapstructure:"discovery"`
	Obsidian                 ObsidianConfig       `json:"obsidian" toml:"obsidian" mapstructure:"obsidian"`
	Backups                  BackupsConfig        `json:"backups" toml:"backups" mapstructure:"backups"`
	Mechanic                 MechanicConfig       `json:"mechanic" toml:"mechanic" mapstructure:"mechanic"`
	ContextBudget            ContextBudgetConfig  `json:"context_budget" toml:"context_budget" mapstructure:"context_budget"`
	ToolSearch               ToolSearchConfig     `json:"tool_search" toml:"tool_search" mapstructure:"tool_search"`
	WebTools                 WebToolsConfig       `json:"web_tools" toml:"web_tools" mapstructure:"web_tools"`
	DisabledBundledProviders []string             `json:"disabled_bundled_providers" toml:"disabled_bundled_providers" mapstructure:"disabled_bundled_providers"`
}

// ConfigDir returns the roboticus configuration directory.
// configFilePathOverride, when set, is the config file the process actually loaded
// (--config / ROBOTICUS_CONFIG / --profile / search), recorded once at startup so every
// config WRITE (ApplyConfigPatch and all callers built on ConfigFilePath) targets the
// running instance's config instead of the hardcoded ~/.roboticus default. Normally set
// once before the server serves and read by later request goroutines, but a background
// worker (the dashboard OAuth flow) can read it concurrently with a test/next-process
// override, so it is an atomic to keep that access data-race-free.
var configFilePathOverride atomic.Pointer[string]

// SetConfigFilePathOverride records the resolved config file the process loaded. Pass
// "" to clear (tests). Called once at startup by the CLI root after the config loads.
func SetConfigFilePathOverride(path string) {
	trimmed := strings.TrimSpace(path)
	configFilePathOverride.Store(&trimmed)
}

// ConfigDir returns the configuration directory OF THE RUNNING INSTANCE: the directory of the
// config file the process actually loaded (--config / ROBOTICUS_CONFIG / --profile), falling back
// to ~/.roboticus when no override was recorded (the plain single-instance case).
//
// WHY this must follow the loaded config rather than hardcode ~/.roboticus: this directory is the
// parent of operative, instance-OWNED state — keystore.enc (SECRETS), machine-id, wallet.json,
// and the plugin/skill/profile/theme roots. Hardcoded, a `--config ~/.roboticus-dev` run wrote
// its secrets and plugin state straight into the operator's PRODUCTION instance: an eval box
// silently mutating prod. Deriving it from the loaded config makes every one of those callers
// instance-aware at once, instead of asking each of them to remember.
func ConfigDir() string {
	if p := configFilePathOverride.Load(); p != nil && *p != "" {
		return filepath.Dir(*p)
	}
	return filepath.Join(homeDir(), ".roboticus")
}

// ConfigFilePath returns the config file the running instance loaded, falling back to
// the default ~/.roboticus/roboticus.toml when no override was recorded (the common
// single-instance case — unchanged behavior). This is the write target for config
// patches, so honoring the loaded path keeps writes inside the running instance.
func ConfigFilePath() string {
	if p := configFilePathOverride.Load(); p != nil && *p != "" {
		return *p
	}
	return filepath.Join(ConfigDir(), "roboticus.toml")
}

// InstanceDir returns the runtime home implied by a loaded config. It is used
// for derived artifacts that must follow an explicit --config test instance
// instead of falling back to the operator's default ~/.roboticus directory.
func InstanceDir(cfg *Config) string {
	dir, _ := InstanceDirExplicit(cfg)
	return dir
}

// InstanceDirExplicit returns the instance dir AND whether the config actually
// NAMED it, rather than the caller landing on the process-wide fallback.
//
// The fallback fails OPEN to the operator's real ~/.roboticus, and that is how a
// unit test deleted 9 GB of production model weights: it passed an empty
// &Config{}, InstanceDir silently resolved to the live instance, and under an
// empty config nothing is a "referenced" weight, so every GGUF there read as an
// orphan and the reclaim removed it. Every safety property downstream worked
// correctly; they were simply pointed at the wrong instance.
//
// A read-only caller may keep using InstanceDir. Anything DESTRUCTIVE must
// require ok: "I could not tell which instance this is" and "delete the contents
// of this instance" must never combine into a guess.
func InstanceDirExplicit(cfg *Config) (string, bool) {
	if cfg != nil {
		dbPath := strings.TrimSpace(cfg.Database.Path)
		if dbPath != "" && filepath.IsAbs(dbPath) {
			return filepath.Dir(filepath.Clean(dbPath)), true
		}
	}
	return ConfigDir(), false
}

// SkillsDir returns the configured skills directory or the instance-local
// default. Prefer this over ConfigDir when a loaded config is available.
func SkillsDir(cfg *Config) string {
	if cfg != nil {
		if configured := strings.TrimSpace(cfg.Skills.Directory); configured != "" {
			return configured
		}
	}
	return filepath.Join(InstanceDir(cfg), "skills")
}

// expandTilde replaces a leading ~ with the user's home directory.
func expandTilde(path string) string {
	if !strings.HasPrefix(path, "~") {
		return path
	}
	return filepath.Join(homeDir(), strings.TrimPrefix(path, "~"))
}

// homeDirOverride pins the resolved home directory platform-agnostically.
//
// HOME (POSIX) and USERPROFILE (Windows) are ANALOGS of one concept, and homeDir below is the only
// place that knows which one this platform reads. Without a single override, every caller that
// needs to redirect the home -- above all tests -- has to know that mapping and set BOTH names, and
// setting only the POSIX one FAILS SILENTLY on Windows: homeDir returns USERPROFILE and the caller
// keeps resolving the REAL user home while believing it was redirected.
//
// That is not hypothetical. `go test ./internal/core/` on a Windows box DESTROYED an operator's
// live 21KB config on 2026-07-16: the tests isolated with t.Setenv("HOME", t.TempDir()), which is
// inert here, so ConfigFilePath resolved to the real C:\Users\<user>\.roboticus\roboticus.toml
// and the config writers overwrote it with defaults. It passed CI, because a fresh Windows runner
// has no config to destroy.
//
// So the override is the platform-agnostic seam: say WHERE home is, never which env var holds it.
// Atomic for the same reason as configFilePathOverride -- concurrent readers vs a test override.
var homeDirOverride atomic.Pointer[string]

// SetHomeDirOverride pins the home directory every home-derived path resolves from, on every OS.
// Pass "" to clear. Prefer testutil.SetHome, which also exports HOME/USERPROFILE for child
// processes that resolve their own home.
func SetHomeDirOverride(path string) {
	trimmed := strings.TrimSpace(path)
	homeDirOverride.Store(&trimmed)
}

// homeDir resolves the user's home directory. It is the SINGLE place in the tree that maps the
// concept "home" onto this platform's env var; nothing else may reimplement that mapping.
func homeDir() string {
	if p := homeDirOverride.Load(); p != nil && *p != "" {
		return *p
	}
	if runtime.GOOS == "windows" {
		if h := os.Getenv("USERPROFILE"); h != "" {
			return h
		}
	}
	if h := os.Getenv("HOME"); h != "" {
		return h
	}
	return "."
}
