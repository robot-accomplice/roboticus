package core

import (
	"os/exec"

	"roboticus/internal/security"
)

// SandboxConfig maps the operator's sandbox configuration onto the security
// package's SandboxConfig. The roboticus data dir (InstanceDir) is the writable
// workspace root so confined children can still reach state.db, the agent
// workspace, and provisioned artifacts (e.g. the bundled embedder GGUF), while
// the operator's sandbox.allowed_paths supply any additional writable roots.
// Under Landlock everything outside those (plus /tmp) becomes read+execute only.
func (c *Config) SandboxConfig() security.SandboxConfig {
	return security.SandboxConfig{
		Enabled:        c.Sandbox.Enabled,
		MaxMemoryBytes: c.Sandbox.MaxMemoryBytes,
		WorkspaceDir:   InstanceDir(c),
		AllowedPaths:   c.Sandbox.AllowedPaths,
	}
}

// SandboxApplier returns the proc.Options.Sandbox hook that confines a
// supervised child (MCP stdio server, browser, embedder sidecar) per this
// config, or nil when sandboxing is disabled so the proc seam installs no hook.
// It is the single construction point shared by every spawn site, keeping child
// confinement configured and applied in one place.
func (c *Config) SandboxApplier() func(*exec.Cmd) {
	if !c.Sandbox.Enabled {
		return nil
	}
	return security.Applier(security.NewSandbox(c.SandboxConfig()))
}
