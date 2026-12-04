// Code organization: part of package core, split from config_defaults.go (~500-line cap).
package core

// defaultSecurityConfig returns the default SecurityConfig sub-struct.
func defaultSecurityConfig() SecurityConfig {
	return SecurityConfig{
		AllowlistAuthority: "Peer",
		TrustedAuthority:   "Operator",
		// The HTTP API is the least-authenticated surface the product exposes: it cannot be
		// authenticated at all today (KOP-202 (#450)), it admits any loopback caller, and it is reachable
		// by anything on the network whenever server.bind is widened. Shipping it at Operator
		// gave the weakest surface the strongest authority, so a package postinstall script or a
		// compromised local process reached bash, config_set and wallet spend with no credential
		// and no approval. Peer keeps read and reasoning work intact while dangerous tools
		// require a surface that actually establishes who is asking -- the CLI, TUI and the
		// dashboard's control channel all resolve through AuthorityControlSurface and are
		// unaffected. An operator who wants the old behavior sets security.api_authority
		// explicitly; the default no longer decides it for them.
		APIAuthority: "Peer",
		// Mail, web pages and Slack messages are hostile input (EA design 6.1). The gate is on
		// unless an agent turns it off, and boot warns when one does (KOP-311).
		UntrustedTaint: true,
		Filesystem: FilesystemSecurityConfig{
			WorkspaceOnly:        true,
			DenyOnEmptyAllowlist: true,
		},
	}
}

// defaultSandboxConfig returns the default SandboxCfg. The child sandbox is opt-in (Enabled false),
// but bash and plugin scripts are confined unless the operator opts out. Bash command text is
// model-written, and on 2026-09-30 an unconfined cron-turn command deleted the agent's own
// instance home. A plugin script is third-party code (KOP-423).
func defaultSandboxConfig() SandboxCfg {
	return SandboxCfg{ConfineBash: true, ConfineScripts: true}
}
