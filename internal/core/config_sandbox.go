package core

import (
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/rs/zerolog/log"

	"roboticus/internal/security"
)

// SandboxCfg holds OS-level process confinement settings.
type SandboxCfg struct {
	// Enabled is OS-level process confinement. (gates applier)
	Enabled bool `json:"enabled" toml:"enabled" mapstructure:"enabled"`
	// MaxMemoryBytes is memory ceiling for confined children. (with `enabled`)
	MaxMemoryBytes int64 `json:"max_memory_bytes" toml:"max_memory_bytes" mapstructure:"max_memory_bytes"`
	// AllowedPaths is extra writable roots under confinement. (with `enabled`)
	AllowedPaths []string `json:"allowed_paths" toml:"allowed_paths" mapstructure:"allowed_paths"`
	// ConfineBash confines every agent bash command to its workspace, allowed paths and
	// allowed_paths above, with a private TMPDIR; bash refuses when confinement is unavailable.
	// Independent of `enabled`: bash text is model-written, so it is confined unless the operator
	// opts out. (default true)
	ConfineBash bool `json:"confine_bash" toml:"confine_bash" mapstructure:"confine_bash"`
	// ConfineScripts confines every plugin script: it may write only its plugin directory, a
	// private TMPDIR, skills.workspace_dir and allowed_paths; a script refuses to run when
	// confinement is unavailable. Independent of `enabled`: a plugin script is third-party code.
	// (default true)
	ConfineScripts bool `json:"confine_scripts" toml:"confine_scripts" mapstructure:"confine_scripts"`
	// EnvPassthrough names environment variables a bash, script or MCP child keeps beyond the
	// allowlist (PATH, HOME, USER, LANG, TERM, SHELL, TMPDIR), for example GITHUB_TOKEN. A
	// ROBOTICUS_ name never passes. Each passed name is logged; the value is not. (default empty)
	EnvPassthrough []string `json:"env_passthrough" toml:"env_passthrough" mapstructure:"env_passthrough"`
}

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
// instance dir is deliberately absent: it holds state.db, roboticus.toml and the keystore.
func (c *Config) ScriptWritableRoots() []string {
	var roots []string
	if dir := strings.TrimSpace(c.Skills.WorkspaceDir); dir != "" {
		roots = append(roots, dir)
	}
	return append(roots, c.Sandbox.AllowedPaths...)
}

// ProtectedPaths are the files a confined bash command or plugin script must not read: the
// keystore and its machine-id key file in the instance dir and in the config dir (they differ
// under --profile or --config), and the database with its WAL and shared-memory files, which hold
// rows not yet in the main file. Every credential and every conversation is in them (KOP-313).
func (c *Config) ProtectedPaths() []string {
	inst := InstanceDir(c)
	paths := []string{
		filepath.Join(inst, "keystore.enc"), filepath.Join(inst, "machine-id"),
		filepath.Join(ConfigDir(), "keystore.enc"), MachineIDPath(),
	}
	if db := strings.TrimSpace(c.Database.Path); db != "" {
		paths = append(paths, db, db+"-wal", db+"-shm")
	}
	slices.Sort(paths)
	return slices.Compact(paths)
}

// PathAccessRequest carries the caller context required by CheckPathAccess
// (rule access-decisions-one-owner-fail-closed, KOP-212). Missing required
// fields fail closed rather than permitting access.
type PathAccessRequest struct {
	Surface              string   // calling surface, e.g. "tool", "script", "sandbox"
	Target               string   // filesystem path being accessed
	WorkspaceRoot        string   // confined workspace root
	AllowedPaths         []string // extra allowed roots from canonical security.allowed_paths
	DenyOnEmptyAllowlist bool
}

// PathAccessDecision is the single-owner verdict returned by CheckPathAccess.
type PathAccessDecision struct {
	Allowed bool
	Reason  string
}

// CheckPathAccess is the canonical fail-closed path-access decision function
// (KOP-212). Insufficient caller context (empty surface, target, or workspace
// root) always denies.
func CheckPathAccess(req PathAccessRequest) PathAccessDecision {
	if strings.TrimSpace(req.Surface) == "" {
		return PathAccessDecision{Allowed: false, Reason: "missing caller surface"}
	}
	if strings.TrimSpace(req.Target) == "" {
		return PathAccessDecision{Allowed: false, Reason: "missing target path"}
	}
	if strings.TrimSpace(req.WorkspaceRoot) == "" {
		return PathAccessDecision{Allowed: false, Reason: "missing workspace root"}
	}
	if IsPathAllowed(req.Target, req.WorkspaceRoot, req.AllowedPaths) {
		return PathAccessDecision{Allowed: true, Reason: "path within workspace or allowed_paths"}
	}
	if req.DenyOnEmptyAllowlist && len(req.AllowedPaths) == 0 {
		return PathAccessDecision{Allowed: false, Reason: "path outside workspace with empty allowlist"}
	}
	return PathAccessDecision{Allowed: false, Reason: "path outside workspace and allowed_paths"}
}

func appendUniquePath(dst []string, p string) []string {
	if p == "" {
		return dst
	}
	for _, existing := range dst {
		if existing == p {
			return dst
		}
	}
	return append(dst, p)
}

// normalizeSecurityAllowedPaths expands and consolidates all allowed-path config keys
// into the single authoritative security.allowed_paths owner (KOP-212), logging loud
// deprecation warnings when legacy [security.filesystem] alias keys carry entries so
// no access-control key can be silently inert.
func normalizeSecurityAllowedPaths(c *Config) {
	for i, p := range c.Security.AllowedPaths {
		c.Security.AllowedPaths[i] = expandTilde(p)
	}
	for i, p := range c.Security.ScriptAllowedPaths {
		c.Security.ScriptAllowedPaths[i] = expandTilde(p)
	}
	if len(c.Security.Filesystem.ToolAllowedPaths) > 0 {
		log.Warn().
			Int("count", len(c.Security.Filesystem.ToolAllowedPaths)).
			Msg("config: security.filesystem.tool_allowed_paths is a deprecated alias; folding entries into security.allowed_paths (move them to [security] allowed_paths)")
		for i, p := range c.Security.Filesystem.ToolAllowedPaths {
			expanded := expandTilde(p)
			c.Security.Filesystem.ToolAllowedPaths[i] = expanded
			c.Security.AllowedPaths = appendUniquePath(c.Security.AllowedPaths, expanded)
		}
	}
	if len(c.Security.Filesystem.ScriptAllowedPaths) > 0 {
		log.Warn().
			Int("count", len(c.Security.Filesystem.ScriptAllowedPaths)).
			Msg("config: security.filesystem.script_allowed_paths is a deprecated alias; folding entries into security.script_allowed_paths (move them to [security] script_allowed_paths)")
		for i, p := range c.Security.Filesystem.ScriptAllowedPaths {
			expanded := expandTilde(p)
			c.Security.Filesystem.ScriptAllowedPaths[i] = expanded
			c.Security.ScriptAllowedPaths = appendUniquePath(c.Security.ScriptAllowedPaths, expanded)
		}
	}
	if c.Obsidian.VaultPath != "" {
		c.Security.AllowedPaths = appendUniquePath(c.Security.AllowedPaths, expandTilde(c.Obsidian.VaultPath))
	}
	for _, sp := range c.Security.ScriptAllowedPaths {
		c.Security.AllowedPaths = appendUniquePath(c.Security.AllowedPaths, sp)
	}
}
