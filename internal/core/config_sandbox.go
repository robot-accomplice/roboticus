package core

import (
	"os/exec"
	"strings"

	"kopos/internal/security"
)

// SandboxConfig maps the operator's sandbox configuration onto the security
// package's SandboxConfig. The kopos data dir (InstanceDir) is the writable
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

// ScriptSandboxApplier returns the confinement hook for a repository-owned script
// child (plugin scripts run via ExecuteScript), or nil when sandboxing is disabled.
//
// Scripts are the highest-risk child the daemon spawns — arbitrary repo-owned code
// under an interpreter — yet they were the one spawn path that never reached
// SandboxApplier: ExecuteScript builds its child through ProcessRunner rather than
// the proc seam, so an operator who enabled sandbox.enabled silently got confinement
// for the MCP/browser/embedder children and NOT for scripts.
//
// It differs from SandboxApplier only in the memory ceiling: skills.script_max_memory_bytes
// is the operator's per-script cap, so it overrides the daemon-wide sandbox.max_memory_bytes
// here. (0 leaves the daemon-wide value, per the config-wide 0=auto convention.)
func (c *Config) ScriptSandboxApplier() func(*exec.Cmd) {
	if !c.Sandbox.Enabled {
		return nil
	}
	return security.Applier(security.NewSandbox(c.ScriptSandboxConfig()))
}

// ScriptSandboxConfig is the confinement a script child runs under: the daemon-wide
// sandbox config, with skills.script_max_memory_bytes overriding the memory ceiling
// when the operator set one. Split out from ScriptSandboxApplier so the ceiling that
// actually reaches the child is assertable — an applier is an opaque func.
func (c *Config) ScriptSandboxConfig() security.SandboxConfig {
	sbCfg := c.SandboxConfig()
	if c.Skills.ScriptMaxMemoryBytes > 0 {
		sbCfg.MaxMemoryBytes = c.Skills.ScriptMaxMemoryBytes
	}
	// skills.workspace_dir is the operator's writable root FOR SCRIPTS. Without this it had no
	// reader at all: an operator could point scripts at a scratch directory and the confinement
	// still granted them the whole instance dir.
	if dir := strings.TrimSpace(c.Skills.WorkspaceDir); dir != "" {
		sbCfg.WorkspaceDir = dir
	}
	return sbCfg
}

// ScriptWritableRoots are the writable roots a confined plugin script gets beyond its own
// plugin directory and private TMPDIR: skills.workspace_dir and sandbox.allowed_paths. The
// instance dir is deliberately absent: it holds state.db, kopos.toml and the keystore.
func (c *Config) ScriptWritableRoots() []string {
	var roots []string
	if dir := strings.TrimSpace(c.Skills.WorkspaceDir); dir != "" {
		roots = append(roots, dir)
	}
	return append(roots, c.Sandbox.AllowedPaths...)
}
