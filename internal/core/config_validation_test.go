package core

import (
	"strings"
	"testing"
)

func TestConfig_Validate_DefaultPasses(t *testing.T) {
	cfg := DefaultConfig()
	if err := cfg.Validate(); err != nil {
		t.Fatalf("DefaultConfig() should pass validation, got: %v", err)
	}
}

// TestConfig_Validate_Wallet asserts the wallet RPC URL is validated. This matters
// because the dashboard config patch can now write wallet.rpc_url to disk, after
// which it is used to construct the chain client — so a non-RPC scheme (file://,
// javascript:, bare value) must be rejected, while real RPC URLs and an empty
// value (wallet disabled) pass.
func TestConfig_Validate_Wallet(t *testing.T) {
	tests := []struct {
		name        string
		rpc         string
		errContains string // "" means must pass
	}{
		{"https RPC passes", "https://mainnet.base.org", ""},
		{"http RPC passes", "http://localhost:8545", ""},
		{"wss RPC passes", "wss://base.example/ws", ""},
		{"empty disabled passes", "", ""},
		{"file scheme rejected", "file:///etc/passwd", "must use http(s) or ws(s)"},
		{"javascript scheme rejected", "javascript:alert(1)", "must use http(s) or ws(s)"},
		{"bare value rejected (no host)", "mainnet.base.org", "must use http(s) or ws(s)"},
		{"scheme without host rejected", "https://", "must include a host"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := DefaultConfig()
			cfg.Wallet.RPCURL = tt.rpc
			err := cfg.Validate()
			if tt.errContains == "" {
				if err != nil {
					t.Fatalf("expected pass, got: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.errContains) {
				t.Fatalf("expected error containing %q, got: %v", tt.errContains, err)
			}
		})
	}
}

// TestConfig_Validate_Yield asserts the yield protocol/chain validator accepts
// only IMPLEMENTED values (aave/base, internal/wallet/yield.go) and rejects the
// previously-offered but non-functional ones (compound/ethereum/polygon) and
// typos, with a clear message. Empty is allowed (resolves to the default).
func TestConfig_Validate_Yield(t *testing.T) {
	t.Run("implemented values pass", func(t *testing.T) {
		cfg := DefaultConfig()
		cfg.Yield.Protocol = "aave"
		cfg.Yield.Chain = "base"
		if err := cfg.Validate(); err != nil {
			t.Fatalf("aave/base should pass, got: %v", err)
		}
	})
	t.Run("empty allowed", func(t *testing.T) {
		cfg := DefaultConfig()
		cfg.Yield.Protocol = ""
		cfg.Yield.Chain = ""
		if err := cfg.Validate(); err != nil {
			t.Fatalf("empty yield protocol/chain should pass, got: %v", err)
		}
	})
	t.Run("unimplemented protocol rejected", func(t *testing.T) {
		cfg := DefaultConfig()
		cfg.Yield.Protocol = "compound"
		err := cfg.Validate()
		if err == nil {
			t.Fatal("unimplemented protocol 'compound' must be rejected (non-functional config), got nil")
		}
		if !strings.Contains(err.Error(), "yield.protocol") {
			t.Fatalf("error should name yield.protocol; got: %v", err)
		}
	})
	t.Run("unimplemented chain rejected", func(t *testing.T) {
		cfg := DefaultConfig()
		cfg.Yield.Chain = "ethereum"
		err := cfg.Validate()
		if err == nil {
			t.Fatal("unimplemented chain 'ethereum' must be rejected (non-functional config), got nil")
		}
		if !strings.Contains(err.Error(), "yield.chain") {
			t.Fatalf("error should name yield.chain; got: %v", err)
		}
	})
}

func TestConfig_Validate_MemoryBudgetMustSumTo100(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Memory.WorkingBudget = 50 // 50+25+20+15+10 = 120
	err := cfg.Validate()
	if err == nil {
		t.Fatal("expected validation error for memory budget sum != 100")
	}
	if !strings.Contains(err.Error(), "memory budgets must sum to 100") {
		t.Errorf("unexpected error message: %v", err)
	}
}

func TestConfig_Validate_MemoryBudgetExactly100(t *testing.T) {
	cfg := DefaultConfig()
	// Default is 30+25+20+15+10 = 100, should pass
	if err := cfg.Validate(); err != nil {
		t.Fatalf("expected pass with sum=100, got: %v", err)
	}
}

func TestConfig_Validate_MemoryBudgetTolerance(t *testing.T) {
	cfg := DefaultConfig()
	// Within 0.01 tolerance
	cfg.Memory.WorkingBudget = 30.005
	if err := cfg.Validate(); err != nil {
		t.Fatalf("expected pass within tolerance, got: %v", err)
	}
}

func TestConfig_Validate_TreasuryLimitsPositive(t *testing.T) {
	tests := []struct {
		name        string
		mutate      func(*Config)
		errContains string
	}{
		{
			"negative daily_cap",
			func(c *Config) { c.Treasury.DailyCap = -1.0 },
			"daily_cap must be >= 0",
		},
		{
			"negative per_payment_cap",
			func(c *Config) { c.Treasury.PerPaymentCap = -0.01 },
			"per_payment_cap must be > 0",
		},
		{
			"negative transfer_limit",
			func(c *Config) { c.Treasury.TransferLimit = -5.0 },
			"transfer_limit must be >= 0",
		},
		{
			"negative minimum_reserve",
			func(c *Config) { c.Treasury.MinimumReserve = -100.0 },
			"minimum_reserve must be >= 0",
		},
		{
			"zero values are fine",
			func(c *Config) {
				c.Treasury.DailyCap = 0
				c.Treasury.TransferLimit = 0
			},
			"",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := DefaultConfig()
			tt.mutate(&cfg)
			err := cfg.Validate()
			if tt.errContains == "" {
				if err != nil {
					t.Fatalf("expected no error, got: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatal("expected validation error")
			}
			if !strings.Contains(err.Error(), tt.errContains) {
				t.Errorf("expected error containing %q, got: %v", tt.errContains, err)
			}
		})
	}
}

func TestConfig_Validate_DenyOnEmptyAllowlistFalseAllowed(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Security.Filesystem.DenyOnEmptyAllowlist = false
	if err := cfg.Validate(); err != nil {
		t.Fatalf("deny_on_empty_allowlist=false is allowed (fail-open), got: %v", err)
	}
}

func TestConfig_Validate_AgencyAutonomyControls(t *testing.T) {
	cfg := DefaultConfig()
	if cfg.Agency.Enabled {
		t.Fatal("agency should default disabled until the operator opts in")
	}
	if cfg.Agency.AgencyLevel != AgencyLevelDisabled {
		t.Fatalf("agency_level = %q, want %q", cfg.Agency.AgencyLevel, AgencyLevelDisabled)
	}
	if cfg.Agency.AutonomyLevel != AutonomyLevelAlwaysAsk {
		t.Fatalf("autonomy_level = %q, want %q", cfg.Agency.AutonomyLevel, AutonomyLevelAlwaysAsk)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("default agency config should validate: %v", err)
	}

	tests := []struct {
		name        string
		mutate      func(*Config)
		errContains string
	}{
		{
			"invalid agency level",
			func(c *Config) { c.Agency.AgencyLevel = "reckless" },
			"agency.agency_level",
		},
		{
			"invalid autonomy level",
			func(c *Config) { c.Agency.AutonomyLevel = "do_anything" },
			"agency.autonomy_level",
		},
		{
			"zero cadence",
			func(c *Config) { c.Agency.CadenceMinutes = 0 },
			"agency.cadence_minutes",
		},
		{
			"too many concurrent tasks",
			func(c *Config) { c.Agency.MaxConcurrentTasks = 17 },
			"agency.max_concurrent_tasks",
		},
		{
			"invalid notification policy",
			func(c *Config) { c.Agency.NotificationPolicy = "spam" },
			"agency.notification_policy",
		},
		{
			"zero mechanic quarantine retention",
			func(c *Config) { c.Mechanic.QuarantineRetentionDays = 0 },
			"mechanic.quarantine_retention_days",
		},
		{
			// D5: a typo'd scope silently disables a provider scope today.
			"unknown allowed scope",
			func(c *Config) { c.Agency.AllowedScopes = append(c.Agency.AllowedScopes, "schduler") },
			"agency.allowed_scopes",
		},
		{
			// D5: an unknown action class is accepted today and then governs
			// real gating, giving false assurance.
			"unknown allowed action class",
			func(c *Config) { c.Agency.AllowedActionClasses = append(c.Agency.AllowedActionClasses, "exfiltrate") },
			"agency.allowed_action_classes",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := DefaultConfig()
			tt.mutate(&cfg)
			err := cfg.Validate()
			if err == nil {
				t.Fatal("expected validation error")
			}
			if !strings.Contains(err.Error(), tt.errContains) {
				t.Fatalf("expected error containing %q, got %v", tt.errContains, err)
			}
		})
	}
}

func TestConfig_Validate_AgencyKnownScopesAndClassesPass(t *testing.T) {
	// D5 control: every known scope and known action class validates, including
	// queue_scheduler_job which is a real provider-emitted class even though it
	// has no executor (the executor gate, not validation, handles that).
	cfg := DefaultConfig()
	cfg.Agency.AllowedScopes = []string{"scheduler", "tasks", "memory", "relationship", "vault"}
	cfg.Agency.AllowedActionClasses = []string{"observe", "summarize", "diagnose", "queue_scheduler_job"}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("known scopes/classes should validate: %v", err)
	}
}

// TestConfig_Validate_RelationshipScopeKnown proves the new "relationship" scope
// (dormant-contact provider, proactive episodic recall) is a recognized scope
// that validates, while an unknown scope still fails. The scope is opt-in: it is
// NOT in DefaultConfig's AllowedScopes, so the operator must add it explicitly.
func TestConfig_Validate_RelationshipScopeKnown(t *testing.T) {
	if !IsKnownAgencyScope("relationship") {
		t.Fatal("relationship must be a known agency scope")
	}
	if IsKnownAgencyScope("relationsihp") {
		t.Fatal("an unknown scope must not be recognized")
	}

	// Opt-in: relationship is absent from the default allowed scopes.
	def := DefaultConfig()
	for _, s := range def.Agency.AllowedScopes {
		if s == "relationship" {
			t.Fatal("relationship must be OFF by default (opt-in)")
		}
	}

	cfg := DefaultConfig()
	cfg.Agency.AllowedScopes = append(cfg.Agency.AllowedScopes, "relationship")
	if err := cfg.Validate(); err != nil {
		t.Fatalf("relationship scope should validate: %v", err)
	}

	cfg = DefaultConfig()
	cfg.Agency.AllowedScopes = append(cfg.Agency.AllowedScopes, "relationsihp")
	if err := cfg.Validate(); err == nil {
		t.Fatal("unknown scope should fail validation")
	}
}

// TestConfig_Validate_VaultScopeKnown proves the new "vault" scope (vault
// provider, proactive episodic recall: relate an open loop to an Obsidian note)
// is a recognized scope that validates, while an unknown scope still fails. The
// scope is opt-in: it is NOT in DefaultConfig's AllowedScopes, so the operator
// must add it explicitly.
func TestConfig_Validate_VaultScopeKnown(t *testing.T) {
	if !IsKnownAgencyScope("vault") {
		t.Fatal("vault must be a known agency scope")
	}
	if IsKnownAgencyScope("valt") {
		t.Fatal("an unknown scope must not be recognized")
	}

	// Opt-in: vault is absent from the default allowed scopes.
	def := DefaultConfig()
	for _, s := range def.Agency.AllowedScopes {
		if s == "vault" {
			t.Fatal("vault must be OFF by default (opt-in)")
		}
	}

	cfg := DefaultConfig()
	cfg.Agency.AllowedScopes = append(cfg.Agency.AllowedScopes, "vault")
	if err := cfg.Validate(); err != nil {
		t.Fatalf("vault scope should validate: %v", err)
	}

	cfg = DefaultConfig()
	cfg.Agency.AllowedScopes = append(cfg.Agency.AllowedScopes, "valt")
	if err := cfg.Validate(); err == nil {
		t.Fatal("unknown scope should fail validation")
	}
}

func TestConfig_Validate_CameraPolicy(t *testing.T) {
	tests := []struct {
		name        string
		mutate      func(*Config)
		errContains string
	}{
		{
			name:        "valid default",
			mutate:      func(*Config) {},
			errContains: "",
		},
		{
			name:        "zero max capture",
			mutate:      func(c *Config) { c.Camera.MaxCaptureBytes = 0 },
			errContains: "camera.max_capture_bytes",
		},
		{
			name:        "negative max capture",
			mutate:      func(c *Config) { c.Camera.MaxCaptureBytes = -1 },
			errContains: "camera.max_capture_bytes",
		},
		{
			name:        "invalid retention",
			mutate:      func(c *Config) { c.Camera.DefaultRetention = "forever" },
			errContains: "camera.default_retention",
		},
		{
			name:        "valid redacted retention",
			mutate:      func(c *Config) { c.Camera.DefaultRetention = CameraRetentionRedacted },
			errContains: "",
		},
		{
			name:        "negative image size",
			mutate:      func(c *Config) { c.Multimodal.MaxImageSizeBytes = -1 },
			errContains: "multimodal.max_image_size_bytes",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := DefaultConfig()
			tt.mutate(&cfg)
			err := cfg.Validate()
			if tt.errContains == "" {
				if err != nil {
					t.Fatalf("expected valid config, got %v", err)
				}
				return
			}
			if err == nil {
				t.Fatal("expected validation error")
			}
			if !strings.Contains(err.Error(), tt.errContains) {
				t.Fatalf("expected error containing %q, got %v", tt.errContains, err)
			}
		})
	}
}

func TestConfig_Validate_MailSecurityPolicy(t *testing.T) {
	tests := []struct {
		name        string
		email       *EmailConfig
		errContains string
	}{
		{
			name:        "unset is valid",
			email:       &EmailConfig{Enabled: true},
			errContains: "",
		},
		{
			name:        "plain bridge endpoints are valid",
			email:       &EmailConfig{Enabled: true, IMAPSecurity: MailSecurityPlain, POP3Security: MailSecurityPlain},
			errContains: "",
		},
		{
			name:        "starttls bridge endpoints are valid",
			email:       &EmailConfig{Enabled: true, IMAPSecurity: MailSecurityStartTLS, SMTPSecurity: MailSecurityStartTLS},
			errContains: "",
		},
		{
			name:        "invalid imap security",
			email:       &EmailConfig{Enabled: true, IMAPSecurity: "ssl"},
			errContains: "channels.email.imap_security",
		},
		{
			name:        "invalid pop3 security",
			email:       &EmailConfig{Enabled: true, POP3Security: "maybe"},
			errContains: "channels.email.pop3_security",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := DefaultConfig()
			cfg.Channels.Email = tt.email
			err := cfg.Validate()
			if tt.errContains == "" {
				if err != nil {
					t.Fatalf("expected valid config, got %v", err)
				}
				return
			}
			if err == nil {
				t.Fatal("expected validation error")
			}
			if !strings.Contains(err.Error(), tt.errContains) {
				t.Fatalf("expected error containing %q, got %v", tt.errContains, err)
			}
		})
	}
}

func TestConfig_DefaultValues_NewFields(t *testing.T) {
	cfg := DefaultConfig()

	// Skills config depth
	if cfg.Skills.ScriptTimeoutSeconds != 30 {
		t.Errorf("expected ScriptTimeoutSeconds=30, got %d", cfg.Skills.ScriptTimeoutSeconds)
	}
	if cfg.Skills.ScriptMaxOutputBytes != 1<<20 {
		t.Errorf("expected ScriptMaxOutputBytes=1MiB, got %d", cfg.Skills.ScriptMaxOutputBytes)
	}
	if len(cfg.Skills.AllowedInterpreters) != 8 {
		t.Errorf("expected 8 allowed interpreters, got %d", len(cfg.Skills.AllowedInterpreters))
	}
	if cfg.Skills.ScriptMaxMemoryBytes != 256<<20 {
		t.Errorf("expected ScriptMaxMemoryBytes=256MiB, got %d", cfg.Skills.ScriptMaxMemoryBytes)
	}

	// Learning config depth
	if cfg.Learning.MinSuccessRatio != 0.7 {
		t.Errorf("expected MinSuccessRatio=0.7, got %f", cfg.Learning.MinSuccessRatio)
	}
	if cfg.Learning.PriorityBoostOnSuccess != 5 {
		t.Errorf("expected PriorityBoostOnSuccess=5, got %d", cfg.Learning.PriorityBoostOnSuccess)
	}
	if cfg.Learning.PriorityDecayOnFailure != 10 {
		t.Errorf("expected PriorityDecayOnFailure=10 (2:1 asymmetry), got %d", cfg.Learning.PriorityDecayOnFailure)
	}
	if cfg.Learning.MaxLearnedSkills != 100 {
		t.Errorf("expected MaxLearnedSkills=100, got %d", cfg.Learning.MaxLearnedSkills)
	}

	// Digest config depth
	if cfg.Digest.MaxTokens != 512 {
		t.Errorf("expected MaxTokens=512, got %d", cfg.Digest.MaxTokens)
	}
	if cfg.Digest.DecayHalfLifeDays != 7.0 {
		t.Errorf("expected DecayHalfLifeDays=7.0, got %f", cfg.Digest.DecayHalfLifeDays)
	}

	// Multimodal size limits
	if cfg.Multimodal.MaxImageSizeBytes != 10<<20 {
		t.Errorf("expected MaxImageSizeBytes=10MiB, got %d", cfg.Multimodal.MaxImageSizeBytes)
	}
	if cfg.Multimodal.MaxAudioSizeBytes != 25<<20 {
		t.Errorf("expected MaxAudioSizeBytes=25MiB, got %d", cfg.Multimodal.MaxAudioSizeBytes)
	}
	if cfg.Voice.STTBackend != DefaultVoiceSTTBackend {
		t.Errorf("expected Voice.STTBackend=openai, got %q", cfg.Voice.STTBackend)
	}
	if cfg.Voice.SampleRate != DefaultVoiceSampleRate {
		t.Errorf("expected Voice.SampleRate=16000, got %d", cfg.Voice.SampleRate)
	}
	if cfg.Camera.RequireConsent != DefaultCameraRequireConsent {
		t.Errorf("expected Camera.RequireConsent=true")
	}
	if cfg.Camera.DefaultRetention != DefaultCameraRetention {
		t.Errorf("expected Camera.DefaultRetention=ephemeral, got %q", cfg.Camera.DefaultRetention)
	}

	// Heartbeat per-domain intervals
	if cfg.Heartbeat.TreasuryIntervalSeconds != 300 {
		t.Errorf("expected TreasuryIntervalSeconds=300, got %d", cfg.Heartbeat.TreasuryIntervalSeconds)
	}
	if cfg.Heartbeat.YieldIntervalSeconds != 600 {
		t.Errorf("expected YieldIntervalSeconds=600, got %d", cfg.Heartbeat.YieldIntervalSeconds)
	}
	if cfg.Heartbeat.MemoryIntervalSeconds != 60 {
		t.Errorf("expected MemoryIntervalSeconds=60, got %d", cfg.Heartbeat.MemoryIntervalSeconds)
	}
}
