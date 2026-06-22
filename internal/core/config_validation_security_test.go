package core

import (
	"strings"
	"testing"
)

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
