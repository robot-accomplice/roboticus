package security

// config.go — the security package OWNS its own configuration.
//
// These structs lived in internal/core, which made the god package hold every domain's config and
// forced any package wanting security settings to depend on core. The composer (core.Config) now
// embeds security.Config instead: dependencies point INTO the domain, not out of it. Callers are
// unaffected -- they reach these through cfg.Security.X field access, never by naming the type.

// FilesystemConfig holds fine-grained filesystem access control settings.
// Nested under SecurityConfig as the "filesystem" sub-section.
type FilesystemConfig struct {
	ToolAllowedPaths     []string `json:"tool_allowed_paths" toml:"tool_allowed_paths" mapstructure:"tool_allowed_paths"`
	ScriptAllowedPaths   []string `json:"script_allowed_paths" toml:"script_allowed_paths" mapstructure:"script_allowed_paths"`
	WorkspaceOnly        bool     `json:"workspace_only" toml:"workspace_only" mapstructure:"workspace_only"`
	DenyOnEmptyAllowlist bool     `json:"deny_on_empty_allowlist" toml:"deny_on_empty_allowlist" mapstructure:"deny_on_empty_allowlist"`
}

// Config holds filesystem and sandbox settings.
// NOTE: workspace_only and deny_on_empty_allowlist live ONLY in Filesystem sub-config.
// Top-level fields removed to eliminate contradictory dual-config.
type Config struct {
	AllowedPaths         []string `json:"allowed_paths" toml:"allowed_paths" mapstructure:"allowed_paths"`
	ProtectedPaths       []string `json:"protected_paths" toml:"protected_paths" mapstructure:"protected_paths"`
	ExtraProtectedPaths  []string `json:"extra_protected_paths,omitempty" toml:"extra_protected_paths" mapstructure:"extra_protected_paths"`
	InterpreterAllow     []string `json:"interpreter_allow" toml:"interpreter_allow" mapstructure:"interpreter_allow"`
	ScriptAllowedPaths   []string `json:"script_allowed_paths" toml:"script_allowed_paths" mapstructure:"script_allowed_paths"`
	ThreatCautionCeiling string   `json:"threat_caution_ceiling,omitempty" toml:"threat_caution_ceiling" mapstructure:"threat_caution_ceiling"`
	AllowlistAuthority   string   `json:"allowlist_authority,omitempty" toml:"allowlist_authority" mapstructure:"allowlist_authority"`
	TrustedAuthority     string   `json:"trusted_authority,omitempty" toml:"trusted_authority" mapstructure:"trusted_authority"`
	APIAuthority         string   `json:"api_authority,omitempty" toml:"api_authority" mapstructure:"api_authority"`
	SandboxRequired      bool     `json:"sandbox_required" toml:"sandbox_required" mapstructure:"sandbox_required"`
	ScriptFsConfinement  bool     `json:"script_fs_confinement" toml:"script_fs_confinement" mapstructure:"script_fs_confinement"` // Confine scripts to workspace directory
	// TrustedSenderIDs lists sender/chat IDs that receive Operator authority via
	// the SecurityClaim resolver's TrustedAuthority grant. Matches Rust's
	// channels.trusted_sender_ids configuration.
	TrustedSenderIDs []string `json:"trusted_sender_ids,omitempty" toml:"trusted_sender_ids" mapstructure:"trusted_sender_ids"`
	// OperatorSenderIDs lists the sender/chat IDs that ARE the operator (the
	// agent's owner), captured at onboarding. A match grants the top human
	// authority via the SecurityClaim resolver's operator-identity grant —
	// distinct from the manual trusted_sender_ids escape hatch and from the
	// allowlist (non-operator allowlisted peers stay Peer). This makes the
	// operator's own channel operator-level without manual wiring.
	OperatorSenderIDs []string `json:"operator_sender_ids,omitempty" toml:"operator_sender_ids" mapstructure:"operator_sender_ids"`
	// Filesystem is a nested security section for fine-grained filesystem access control.
	// Mirrors Rust's security.filesystem configuration.
	Filesystem FilesystemConfig `json:"filesystem" toml:"filesystem" mapstructure:"filesystem"`
}

// IsWorkspaceConfined returns true if filesystem workspace_only is set. It moved here with its
// type: a method belongs to the package that owns the receiver.
func (s Config) IsWorkspaceConfined() bool {
	return s.Filesystem.WorkspaceOnly
}
