package core

import (
	"fmt"
	"math"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/rs/zerolog/log"
)

// Validate checks the config for required fields and constraint violations.
func (c *Config) Validate() error {
	for _, validate := range []func() error{
		c.validateRequired,
		c.validateServer,
		c.validateAgent,
		c.validateMultimodalCamera,
		c.validateAgency,
		c.validateSession,
		c.validateContextBudget,
		c.validateMemory,
		c.validateTreasury,
		c.validateWallet,
		c.validateSecurityPaths,
		c.validateRouting,
		c.validateModelsCoherence,
		c.validateVoiceCoherence,
		c.validateYield,
		c.validateSecurityCeiling,
		c.validateSecurityAuthorities,
		c.validateHeartbeat,
		c.validateRevenue,
		c.validateCompaction,
	} {
		if err := validate(); err != nil {
			return err
		}
	}

	// Legacy E.164 validation removed — signal_account field is gone.

	// Educate, never forbid: a compliance-governed retention window set below its advisory floor
	// is HONORED and explained, not clamped or rejected. Runs after the validators because it
	// reports on a valid config rather than gating it.
	c.educateRetentionWindows()

	return nil
}

// validateRequired checks required top-level fields.
func (c *Config) validateRequired() error {
	if c.Models.Primary == "" {
		return fmt.Errorf("%w: models.primary is required", ErrConfig)
	}
	if c.Database.Path == "" {
		return fmt.Errorf("%w: database.path is required", ErrConfig)
	}
	return nil
}

// validateServer checks server constraints.
func (c *Config) validateServer() error {
	if c.Server.Port < 1 || c.Server.Port > 65535 {
		return fmt.Errorf("%w: server.port must be 1-65535, got %d", ErrConfig, c.Server.Port)
	}
	if c.Server.Bind != "" && c.Server.Bind != "localhost" {
		if net.ParseIP(c.Server.Bind) == nil {
			return fmt.Errorf("%w: server.bind must be a valid IP or 'localhost', got %q", ErrConfig, c.Server.Bind)
		}
	}
	if c.Server.CronMaxConcurrency < 1 || c.Server.CronMaxConcurrency > 16 {
		return fmt.Errorf("%w: server.cron_max_concurrency must be 1-16, got %d", ErrConfig, c.Server.CronMaxConcurrency)
	}
	return nil
}

// validateWallet checks wallet RPC/chain settings. The dashboard config patch
// can now write the wallet section to disk, so the RPC URL is validated to reject
// non-RPC schemes (file://, etc.) before it is used to construct the chain client.
func (c *Config) validateWallet() error {
	rpc := strings.TrimSpace(c.Wallet.RPCURL)
	if rpc == "" {
		return nil
	}
	u, err := url.Parse(rpc)
	if err != nil {
		return fmt.Errorf("%w: wallet.rpc_url is not a valid URL: %v", ErrConfig, err)
	}
	switch u.Scheme {
	case "http", "https", "ws", "wss":
	default:
		return fmt.Errorf("%w: wallet.rpc_url must use http(s) or ws(s), got %q", ErrConfig, u.Scheme)
	}
	if u.Host == "" {
		return fmt.Errorf("%w: wallet.rpc_url must include a host", ErrConfig)
	}
	return nil
}

// validateAgent checks agent constraints.
func (c *Config) validateAgent() error {
	if c.Agent.ID == "" {
		return fmt.Errorf("%w: agent.id is required", ErrConfig)
	}
	if c.Agent.Name == "" {
		return fmt.Errorf("%w: agent.name is required", ErrConfig)
	}
	if c.Agent.AutonomyMaxReactTurns < 0 {
		return fmt.Errorf("%w: agent.autonomy_max_react_turns must be >= 0 (0 = auto)", ErrConfig)
	}
	// Its sibling had no check at all: a negative was accepted at load and only
	// survived because continuationBudget() reads max <= 0 as "use the default".
	// That is a runtime fallback silently absorbing a typo, not validation — the
	// operator who wrote -1 meaning "unlimited" got the default and no word about it.
	if c.Agent.AutonomyMaxTurnContinuations < 0 {
		return fmt.Errorf("%w: agent.autonomy_max_turn_continuations must be >= 0 (0 = auto)", ErrConfig)
	}
	if c.Agent.AutonomyMaxTurnDurationSecs <= 0 {
		return fmt.Errorf("%w: agent.autonomy_max_turn_duration_seconds must be > 0", ErrConfig)
	}
	// Enum fields validate against their single-source sets (config_enums.go), the
	// same sets knownEnums offers in the UI. Empty is allowed: an omitted field
	// resolves to its DefaultConfig value, so a non-bricking unset passes here
	// while a non-empty typo fails loud (these had no validator before — adding a
	// strict empty-reject would newly brick a TOML that left them blank).
	if c.Agent.CompositionPolicy != "" && !ValidCompositionPolicy(c.Agent.CompositionPolicy) {
		return fmt.Errorf("%w: agent.composition_policy must be one of %s; got %q",
			ErrConfig, strings.Join(ValidCompositionPolicies(), ", "), c.Agent.CompositionPolicy)
	}
	if c.Agent.SkillCreationRigor != "" && !ValidSkillCreationRigor(c.Agent.SkillCreationRigor) {
		return fmt.Errorf("%w: agent.skill_creation_rigor must be one of %s; got %q",
			ErrConfig, strings.Join(ValidSkillCreationRigors(), ", "), c.Agent.SkillCreationRigor)
	}
	if c.Agent.OutputValidationPolicy != "" && !ValidOutputValidationPolicy(c.Agent.OutputValidationPolicy) {
		return fmt.Errorf("%w: agent.output_validation_policy must be one of %s; got %q",
			ErrConfig, strings.Join(ValidOutputValidationPolicies(), ", "), c.Agent.OutputValidationPolicy)
	}
	return nil
}

// validateContextBudget checks the channel-minimum tier names a known layer. Empty
// is allowed (resolves to the DefaultConfig value). Settable values come from the
// single source ValidChannelMinimums(), mirrored by a SQL CHECK and guarded by a
// configstate DB-CHECK coherency test.
func (c *Config) validateContextBudget() error {
	v := c.ContextBudget.ChannelMinimum
	if v != "" && !ValidChannelMinimum(v) {
		return fmt.Errorf("%w: context_budget.channel_minimum must be one of %s; got %q",
			ErrConfig, strings.Join(ValidChannelMinimums(), ", "), v)
	}
	return nil
}

// validateMultimodalCamera checks multimodal and camera constraints.
func (c *Config) validateMultimodalCamera() error {
	if c.Multimodal.MaxImageSizeBytes < 0 {
		return fmt.Errorf("%w: multimodal.max_image_size_bytes must be >= 0, got %d", ErrConfig, c.Multimodal.MaxImageSizeBytes)
	}
	if c.Multimodal.MaxAudioSizeBytes < 0 {
		return fmt.Errorf("%w: multimodal.max_audio_size_bytes must be >= 0, got %d", ErrConfig, c.Multimodal.MaxAudioSizeBytes)
	}
	if c.Multimodal.MaxVideoSizeBytes < 0 {
		return fmt.Errorf("%w: multimodal.max_video_size_bytes must be >= 0, got %d", ErrConfig, c.Multimodal.MaxVideoSizeBytes)
	}
	if c.Multimodal.MaxDocumentSizeBytes < 0 {
		return fmt.Errorf("%w: multimodal.max_document_size_bytes must be >= 0, got %d", ErrConfig, c.Multimodal.MaxDocumentSizeBytes)
	}
	if c.Camera.MaxCaptureBytes <= 0 {
		return fmt.Errorf("%w: camera.max_capture_bytes must be > 0, got %d", ErrConfig, c.Camera.MaxCaptureBytes)
	}
	if !validCameraRetention(c.Camera.DefaultRetention) {
		return fmt.Errorf("%w: camera.default_retention must be one of unknown, ephemeral, persisted, redacted, got %q", ErrConfig, c.Camera.DefaultRetention)
	}
	return nil
}

// validateAgency checks agency/autonomy controls, mechanic, and email security.
func (c *Config) validateAgency() error {
	if !ValidAgencyLevel(c.Agency.AgencyLevel) {
		return fmt.Errorf("%w: agency.agency_level must be one of disabled, conservative, balanced, proactive, aggressive, got %q", ErrConfig, c.Agency.AgencyLevel)
	}
	if !ValidAutonomyLevel(c.Agency.AutonomyLevel) {
		return fmt.Errorf("%w: agency.autonomy_level must be one of always_ask, ask_for_writes, ask_for_sensitive_actions, ask_only_on_policy_escalation, never_ask_not_recommended, got %q", ErrConfig, c.Agency.AutonomyLevel)
	}
	if c.Agency.CadenceMinutes < 1 {
		return fmt.Errorf("%w: agency.cadence_minutes must be > 0", ErrConfig)
	}
	if c.Agency.MaxConcurrentTasks < 1 || c.Agency.MaxConcurrentTasks > 16 {
		return fmt.Errorf("%w: agency.max_concurrent_tasks must be 1-16, got %d", ErrConfig, c.Agency.MaxConcurrentTasks)
	}
	if c.Agency.CloudTokenDailyLimit < 0 {
		return fmt.Errorf("%w: agency.cloud_token_daily_limit must be >= 0, got %d", ErrConfig, c.Agency.CloudTokenDailyLimit)
	}
	if !ValidAgencyNotificationPolicy(c.Agency.NotificationPolicy) {
		return fmt.Errorf("%w: agency.notification_policy must be one of summary_only, every_action, silent_audit, got %q", ErrConfig, c.Agency.NotificationPolicy)
	}
	for _, scope := range c.Agency.AllowedScopes {
		if !IsKnownAgencyScope(scope) {
			return fmt.Errorf("%w: agency.allowed_scopes contains unknown scope %q; must be one of %s", ErrConfig, scope, strings.Join(KnownAgencyScopes, ", "))
		}
	}
	for _, class := range c.Agency.AllowedActionClasses {
		if !IsKnownAgencyActionClass(class) {
			return fmt.Errorf("%w: agency.allowed_action_classes contains unknown class %q; must be one of %s", ErrConfig, class, strings.Join(KnownAgencyActionClasses, ", "))
		}
	}
	if c.Mechanic.QuarantineRetentionDays < 1 {
		return fmt.Errorf("%w: mechanic.quarantine_retention_days must be > 0", ErrConfig)
	}
	if c.Channels.Email != nil {
		if !validMailSecurity(c.Channels.Email.IMAPSecurity) {
			return fmt.Errorf("%w: channels.email.imap_security must be one of auto, tls, plain, starttls, got %q", ErrConfig, c.Channels.Email.IMAPSecurity)
		}
		if !validMailSecurity(c.Channels.Email.SMTPSecurity) {
			return fmt.Errorf("%w: channels.email.smtp_security must be one of auto, tls, plain, starttls, got %q", ErrConfig, c.Channels.Email.SMTPSecurity)
		}
		if !validMailSecurity(c.Channels.Email.POP3Security) {
			return fmt.Errorf("%w: channels.email.pop3_security must be one of auto, tls, plain, starttls, got %q", ErrConfig, c.Channels.Email.POP3Security)
		}
	}
	return nil
}

// validateSession checks the session scope mode against the single source
// ValidSessionScopeModes() (the same set knownEnums and operator.scopeModes use).
func (c *Config) validateSession() error {
	if !ValidSessionScopeMode(c.Session.ScopeMode) {
		return fmt.Errorf("%w: session.scope_mode must be one of %s; got %q",
			ErrConfig, strings.Join(ValidSessionScopeModes(), ", "), c.Session.ScopeMode)
	}
	return nil
}

// validateMemory checks that memory budgets sum to 100 (±0.01).
func (c *Config) validateMemory() error {
	budgetSum := c.Memory.WorkingBudget + c.Memory.EpisodicBudget +
		c.Memory.SemanticBudget + c.Memory.ProceduralBudget + c.Memory.RelationshipBudget
	if math.Abs(budgetSum-100.0) > 0.01 {
		return fmt.Errorf("%w: memory budgets must sum to 100, got %.2f", ErrConfig, budgetSum)
	}
	return nil
}

// validateTreasury checks treasury limits are non-negative.
// validateSecurityPaths checks that script_allowed_paths entries are absolute.
func (c *Config) validateSecurityPaths() error {
	for _, p := range c.Security.ScriptAllowedPaths {
		if !filepath.IsAbs(p) {
			return fmt.Errorf("%w: security.script_allowed_paths entries must be absolute, got %q", ErrConfig, p)
		}
	}
	return nil
}

// validateRouting checks model routing constraints.
func (c *Config) validateRouting() error {
	r := c.Models.Routing
	// Empty is tolerated (unset -> default strategy); a non-empty mode must name a
	// known strategy from the single source ValidRoutingModes() (the same set
	// knownEnums offers in the UI).
	if r.Mode != "" && !ValidRoutingMode(r.Mode) {
		return fmt.Errorf("%w: models.routing.mode must be one of %s; got %q",
			ErrConfig, strings.Join(ValidRoutingModes(), ", "), r.Mode)
	}
	if r.ConfidenceThreshold < 0 || r.ConfidenceThreshold > 1 {
		return fmt.Errorf("%w: models.routing.confidence_threshold must be [0,1]", ErrConfig)
	}
	if r.AccuracyFloor < 0 || r.AccuracyFloor > 1 {
		return fmt.Errorf("%w: models.routing.accuracy_floor must be [0,1]", ErrConfig)
	}
	if r.LatencyBudgetFraction < 0 {
		return fmt.Errorf("%w: models.routing.latency_budget_fraction must be >= 0", ErrConfig)
	}
	if r.CanaryFraction < 0 || r.CanaryFraction > 1 {
		return fmt.Errorf("%w: models.routing.canary_fraction must be [0,1]", ErrConfig)
	}
	if r.CanaryFraction > 0 && r.CanaryModel == "" {
		return fmt.Errorf("%w: models.routing.canary_model required when canary_fraction > 0", ErrConfig)
	}
	if r.CanaryModel != "" && r.CanaryFraction == 0 {
		return fmt.Errorf("%w: models.routing.canary_fraction must be > 0 when canary_model is set", ErrConfig)
	}
	for _, bm := range r.BlockedModels {
		if bm == "" {
			return fmt.Errorf("%w: models.routing.blocked_models entries must be non-empty", ErrConfig)
		}
		if bm == r.CanaryModel {
			return fmt.Errorf("%w: canary_model %q must not appear in blocked_models", ErrConfig, bm)
		}
	}
	if r.PerProviderTimeoutSecs < 5 {
		return fmt.Errorf("%w: models.routing.per_provider_timeout_seconds must be >= 5, got %d", ErrConfig, r.PerProviderTimeoutSecs)
	}
	if r.AccuracyMinObs != 0 && r.AccuracyMinObs <= 0 {
		return fmt.Errorf("%w: models.routing.accuracy_min_obs must be > 0 when set", ErrConfig)
	}
	if r.MaxFallbackAttempts > 0 && r.MaxFallbackAttempts < 1 {
		return fmt.Errorf("%w: models.routing.max_fallback_attempts must be >= 1", ErrConfig)
	}
	if r.EstimatedOutputTokens > 0 && r.EstimatedOutputTokens < 1 {
		return fmt.Errorf("%w: models.routing.estimated_output_tokens must be >= 1 if set", ErrConfig)
	}
	return nil
}

// validateSecurityCeiling checks the threat_caution_ceiling names a known
// authority strictly below the top (Operator) authority. The settable values
// come from the single source ValidThreatCautionCeilings(); the top authority
// (Operator and its legacy alias Creator) is a recognized name but rejected
// because a ceiling cannot cap at the top.
func (c *Config) validateSecurityCeiling() error {
	v := c.Security.ThreatCautionCeiling
	if v == "" {
		return nil
	}
	level, known := threatCeilingAuthority[v]
	if !known {
		return fmt.Errorf("%w: security.threat_caution_ceiling must be one of %s; got %q",
			ErrConfig, strings.Join(ValidThreatCautionCeilings(), ", "), v)
	}
	if level >= AuthorityOperator {
		return fmt.Errorf("%w: security.threat_caution_ceiling %q must be below Operator authority; valid values: %s",
			ErrConfig, v, strings.Join(ValidThreatCautionCeilings(), ", "))
	}
	return nil
}

// validateSecurityAuthorities checks the three claim-authority config strings
// (security.allowlist_authority / trusted_authority / api_authority) each name a
// known authority. Settable names come from the single source
// ValidAuthorityNames(); unlike the ceiling, the top authority (Operator) is
// allowed here. Empty (unset) fields pass — they default to the hardcoded levels
// at resolve time. Unknown values that survive into Validate() fail loud rather
// than being silently coerced; the load path heals legacy values first (see
// healSecurityAuthorities) so existing TOMLs do not newly brick.
func (c *Config) validateSecurityAuthorities() error {
	fields := []struct {
		name  string
		value string
	}{
		{"allowlist_authority", c.Security.AllowlistAuthority},
		{"trusted_authority", c.Security.TrustedAuthority},
		{"api_authority", c.Security.APIAuthority},
	}
	for _, f := range fields {
		if f.value == "" {
			continue
		}
		if _, ok := ParseAuthorityLevel(f.value); !ok {
			return fmt.Errorf("%w: security.%s must be one of %s; got %q",
				ErrConfig, f.name, strings.Join(ValidAuthorityNames(), ", "), f.value)
		}
	}
	return nil
}

// validateHeartbeat checks the heartbeat interval.
func (c *Config) validateHeartbeat() error {
	if c.Heartbeat.IntervalSeconds > 0 && c.Heartbeat.IntervalSeconds < 30 {
		return fmt.Errorf("%w: heartbeat.interval_seconds must be >= 30 if set, got %d", ErrConfig, c.Heartbeat.IntervalSeconds)
	}
	return nil
}

// validateCompaction validates the runtime compaction wiring. UseDigest is a
// plain soak-gated bool defaulting false; it is always a well-defined value, so
// validation is a no-op today. The validator exists so the flag is covered by
// Config.Validate() (and so future cross-checks have a home).
func (c *Config) validateCompaction() error {
	return nil
}

// validateRevenue checks revenue config when enabled.
// WarnEmptyFilesystemAllowlistFailureOpen logs when deny_on_empty_allowlist is false
// (fail-open: an empty allowlist does not deny all paths). Default remains true.
func WarnEmptyFilesystemAllowlistFailureOpen(c *Config) {
	if c == nil || c.Security.Filesystem.DenyOnEmptyAllowlist {
		return
	}
	log.Warn().Msg("security.filesystem.deny_on_empty_allowlist=false: empty tool allowlist will not deny all paths (fail-open); confirm security.filesystem settings are intentional")
}

func validCameraRetention(value string) bool {
	switch strings.TrimSpace(value) {
	case CameraRetentionUnknown, CameraRetentionEphemeral, CameraRetentionPersisted, CameraRetentionRedacted:
		return true
	default:
		return false
	}
}

func validMailSecurity(value string) bool {
	switch strings.TrimSpace(value) {
	case "", MailSecurityAuto, MailSecurityTLS, MailSecurityPlain, MailSecurityStartTLS:
		return true
	default:
		return false
	}
}

// NormalizePaths expands ~ in all path-valued fields.
func (c *Config) NormalizePaths() {
	c.Database.Path = expandTilde(c.Database.Path)
	c.Agent.Workspace = expandTilde(c.Agent.Workspace)
	c.ProvidersFile = expandTilde(c.ProvidersFile)
	c.Server.LogDir = expandTilde(c.Server.LogDir)
	c.Skills.Directory = expandTilde(c.Skills.Directory)
	c.Wallet.Path = expandTilde(c.Wallet.Path)
	c.Plugins.Dir = expandTilde(c.Plugins.Dir)
	c.Personality.OSPath = expandTilde(c.Personality.OSPath)
	c.Personality.FirmwarePath = expandTilde(c.Personality.FirmwarePath)
	c.Personality.OperatorPath = expandTilde(c.Personality.OperatorPath)
	c.Knowledge.SourcesDir = expandTilde(c.Knowledge.SourcesDir)
	c.Obsidian.VaultPath = expandTilde(c.Obsidian.VaultPath)
	c.Daemon.PIDFile = expandTilde(c.Daemon.PIDFile)

	if c.Obsidian.Enabled && strings.TrimSpace(c.Obsidian.VaultPath) == "" {
		if detected := detectWorkspaceObsidianVault(c.Agent.Workspace, c.Obsidian.AutoDetectPaths); detected != "" {
			c.Obsidian.VaultPath = detected
		}
	}

	for i, p := range c.Security.AllowedPaths {
		c.Security.AllowedPaths[i] = expandTilde(p)
	}
	for i, p := range c.Security.ProtectedPaths {
		c.Security.ProtectedPaths[i] = expandTilde(p)
	}
	for i, p := range c.Security.ScriptAllowedPaths {
		c.Security.ScriptAllowedPaths[i] = expandTilde(p)
	}

	// Rust-aligned: auto-populate allowed_paths from Obsidian vault_path.
	if c.Obsidian.VaultPath != "" {
		vaultPath := expandTilde(c.Obsidian.VaultPath)
		found := false
		for _, ap := range c.Security.AllowedPaths {
			if ap == vaultPath {
				found = true
				break
			}
		}
		if !found {
			c.Security.AllowedPaths = append(c.Security.AllowedPaths, vaultPath)
		}
	}

	// Merge script_allowed_paths into allowed_paths.
	for _, sp := range c.Security.ScriptAllowedPaths {
		found := false
		for _, ap := range c.Security.AllowedPaths {
			if ap == sp {
				found = true
				break
			}
		}
		if !found {
			c.Security.AllowedPaths = append(c.Security.AllowedPaths, sp)
		}
	}
}

func detectWorkspaceObsidianVault(workspace string, extraCandidates []string) string {
	var candidates []string
	if strings.TrimSpace(workspace) != "" {
		candidates = append(candidates,
			filepath.Join(workspace, "Vault"),
			filepath.Join(workspace, "vault"),
			filepath.Join(workspace, "Obsidian"),
			filepath.Join(workspace, "obsidian"),
		)
	}
	for _, raw := range extraCandidates {
		if path := strings.TrimSpace(expandTilde(raw)); path != "" {
			candidates = append(candidates, path)
		}
	}

	seen := make(map[string]struct{}, len(candidates))
	for _, candidate := range candidates {
		if _, dup := seen[candidate]; dup || candidate == "" {
			continue
		}
		seen[candidate] = struct{}{}

		info, err := os.Stat(candidate)
		if err != nil || !info.IsDir() {
			continue
		}
		if marker, err := os.Stat(filepath.Join(candidate, ".obsidian")); err == nil && marker.IsDir() {
			return candidate
		}
	}
	return ""
}
