package core

// DKIM settings live in their own file because config_subsystems.go is already past
// the oversized-file ratchet's frozen ceiling, and a file past the cap may not grow.
// Raising the ratchet number instead of splitting would be a lie in the same commit
// that claims the fix.

// DKIMConfig holds DKIM verification settings. NOT IMPLEMENTED: no verifier runs.
//
// These doc comments are the generator input for docs/CONFIG.md, which is embedded and
// served by the product-knowledge tool as source-backed truth, so describing the intent
// here made the agent tell an operator that a control works when it does not. Inbound
// mail is capped below operator authority (core.CapUnauthenticatedSenderChannel) BECAUSE
// this is missing.
type DKIMConfig struct {
	// Enabled is stored but INERT: DKIM verification is not implemented, no signature is
	// checked, and the security posture reports this as a warning. Restrict inbound mail
	// with channels.email.allowed_senders instead.
	Enabled bool `json:"enabled" toml:"enabled" mapstructure:"enabled"`
	// RequireValid is stored but INERT: nothing verifies a signature, so nothing rejects
	// mail on one. Not implemented.
	RequireValid bool `json:"require_valid" toml:"require_valid" mapstructure:"require_valid"`
}
