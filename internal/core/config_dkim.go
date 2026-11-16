package core

// DKIM settings live in their own file because config_subsystems.go is already past
// the oversized-file ratchet's frozen ceiling, and a file past the cap may not grow.
// Raising the ratchet number instead of splitting would be a lie in the same commit
// that claims the fix.

// DKIMConfig holds DKIM verification settings for inbound email.
//
// These doc comments are the generator input for docs/CONFIG.md, which is embedded and
// served by the product-knowledge tool as source-backed truth, so they state what the code
// does and no more.
//
// Inbound email is capped at Peer authority (core.CapUnauthenticatedSenderChannel) unless the
// sender is authenticated. A sender is authenticated only when BOTH checks pass: the receiving
// provider's own Authentication-Results header (primary check, selected by
// channels.email.authserv_id) reports DMARC pass with alignment, AND local DKIM verification
// (second check, enabled here) finds a valid signature whose domain aligns with the From
// domain. The sender must also match a configured identity.
type DKIMConfig struct {
	// Enabled turns on local DKIM verification of each inbound email's DKIM-Signature headers,
	// the second of the two sender checks. The first and primary check is the provider's
	// Authentication-Results header, read only when channels.email.authserv_id is set. When this
	// is off, local verification reports no result, so no sender is authenticated and inbound
	// email stays capped at Peer authority. The check looks up public keys in DNS.
	Enabled bool `json:"enabled" toml:"enabled" mapstructure:"enabled"`
	// RequireValid is stored but INERT: nothing reads it. Mail that fails sender authentication is
	// not rejected; it is delivered with its authority capped at Peer.
	RequireValid bool `json:"require_valid" toml:"require_valid" mapstructure:"require_valid"`
}
