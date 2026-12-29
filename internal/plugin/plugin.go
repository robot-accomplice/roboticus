package plugin

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"github.com/rs/zerolog/log"
)

// --- Plugin Registry ---

// PermissionPolicy controls what plugins are allowed to do.
type PermissionPolicy struct {
	StrictMode          bool     `json:"strict_mode"`
	Allowed             []string `json:"allowed"`
	AllowedInterpreters []string `json:"allowed_interpreters,omitempty"`
	MaxOutputBytes      int      `json:"max_output_bytes,omitempty"`
	SandboxEnv          bool     `json:"sandbox_env"`
	// MaxTimeoutSeconds is the operator's CEILING on how long a plugin script may run
	// (skills.script_timeout_seconds). It is a ceiling rather than a default because the timeout
	// was taken from the PLUGIN'S OWN manifest: a plugin declaring timeout_seconds = 86400 was
	// honored, and the operator's config could not bound it. A plugin may still ask for LESS.
	// 0 = no operator ceiling (the plugin's own value stands).
	MaxTimeoutSeconds int `json:"max_timeout_seconds,omitempty"`
	// Sandbox applies Config.ScriptSandboxApplier to the script child (no-op on macOS).
	// nil when sandbox.enabled is off. Not serialized: it is a live hook, and the operator's
	// sandbox settings are already reported from config.
	Sandbox func(*exec.Cmd) `json:"-"`
	// ConfineScripts limits script writes to the plugin dir, a private TMPDIR and
	// ScriptWritableRoots, and refuses to run a script when that is unavailable
	// (sandbox.confine_scripts). See core.ScriptExecConfig.Confine.
	ConfineScripts      bool     `json:"confine_scripts"`
	ScriptWritableRoots []string `json:"-"`
	// EnvPassthrough is sandbox.env_passthrough: names a script keeps beyond the child allowlist.
	EnvPassthrough []string `json:"-"`
	// ProtectedPaths are Config.ProtectedPaths: a confined script cannot read them (KOP-313).
	ProtectedPaths []string `json:"-"`
}

type pluginEntry struct {
	plugin Plugin
	status PluginStatus
}

// Registry manages plugins with allow/deny lists and permission enforcement.
type Registry struct {
	mu        sync.RWMutex
	plugins   map[string]*pluginEntry
	allowList map[string]bool
	denyList  map[string]bool
	policy    PermissionPolicy
}

// NewRegistry creates a plugin registry.
func NewRegistry(allowList, denyList []string, policy PermissionPolicy) *Registry {
	allow := make(map[string]bool, len(allowList))
	for _, name := range allowList {
		allow[name] = true
	}
	deny := make(map[string]bool, len(denyList))
	for _, name := range denyList {
		deny[name] = true
	}
	return &Registry{
		plugins:   make(map[string]*pluginEntry),
		allowList: allow,
		denyList:  deny,
		policy:    policy,
	}
}

var validPluginName = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)

// maxPluginNameLen bounds a plugin name; it is also a directory name under the plugins root.
const maxPluginNameLen = 128

// ValidName reports whether name is a valid plugin name: one path segment of letters, digits,
// '_' and '-', at most maxPluginNameLen bytes. Install uses the name as a directory under the
// plugins root, so this rule is also what keeps an install inside that root.
func ValidName(name string) bool {
	return validPluginName.MatchString(name) && len(name) <= maxPluginNameLen
}

// Register adds a plugin to the registry.
func (r *Registry) Register(p Plugin) error {
	name := p.Name()

	if !ValidName(name) {
		return fmt.Errorf("plugin: invalid name: %s", name)
	}
	if r.denyList[name] {
		return fmt.Errorf("plugin: %s is denied", name)
	}
	if len(r.allowList) > 0 && !r.allowList[name] {
		return fmt.Errorf("plugin: %s not in allow list", name)
	}

	// Validate risk levels against known constants.
	for _, tool := range p.Tools() {
		if tool.RiskLevel != "" && !ValidRiskLevels[tool.RiskLevel] {
			return fmt.Errorf("plugin: %s tool %q has invalid risk_level %q (must be safe, caution, or high)", name, tool.Name, tool.RiskLevel)
		}
	}

	// Validate permissions in strict mode.
	if r.policy.StrictMode {
		for _, tool := range p.Tools() {
			for _, perm := range tool.Permissions {
				if !r.isPermissionAllowed(perm) {
					return fmt.Errorf("plugin: %s requires undeclared permission: %s", name, perm)
				}
			}
		}
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	r.plugins[name] = &pluginEntry{
		plugin: p,
		status: StatusLoaded,
	}
	log.Info().Str("plugin", name).Str("version", p.Version()).Msg("plugin registered")
	return nil
}

// LoadDirectory loads a manifest-backed plugin from a directory into the live registry.
// If a plugin with the same name already exists, it is replaced atomically and the old
// instance is shut down after the new one is installed.
func (r *Registry) LoadDirectory(dir string) (PluginInfo, error) {
	manifest, err := LoadManifestDir(dir)
	if err != nil {
		return PluginInfo{}, err
	}

	sp := NewScriptPlugin(*manifest, dir).WithPolicy(r.policy)
	if err := r.replace(sp); err != nil {
		return PluginInfo{}, err
	}
	if err := sp.Init(); err != nil {
		r.setStatus(sp.Name(), StatusError)
		return PluginInfo{}, err
	}
	r.setStatus(sp.Name(), StatusActive)
	return r.info(sp.Name())
}

// InitAll initializes all registered plugins.
func (r *Registry) InitAll() []error {
	r.mu.Lock()
	defer r.mu.Unlock()

	var errs []error
	for name, entry := range r.plugins {
		if err := entry.plugin.Init(); err != nil {
			entry.status = StatusError
			errs = append(errs, fmt.Errorf("%s: %w", name, err))
			log.Warn().Str("plugin", name).Err(err).Msg("plugin init failed")
		} else {
			entry.status = StatusActive
		}
	}
	return errs
}

// ExecuteTool finds and executes a tool across all active plugins.
func (r *Registry) ExecuteTool(ctx context.Context, toolName string, input json.RawMessage) (*ToolResult, error) {
	r.mu.RLock()
	for _, entry := range r.plugins {
		if entry.status != StatusActive {
			continue
		}
		for _, tool := range entry.plugin.Tools() {
			if tool.Name == toolName {
				p := entry.plugin
				r.mu.RUnlock()
				return p.ExecuteTool(ctx, toolName, input)
			}
		}
	}
	r.mu.RUnlock()
	return nil, fmt.Errorf("plugin: tool %q not found", toolName)
}

// PluginInfo describes a registered plugin.
type PluginInfo struct {
	Name    string       `json:"name"`
	Version string       `json:"version"`
	Status  PluginStatus `json:"status"`
	Tools   []string     `json:"tools"`
}

// List returns info for all registered plugins.
func (r *Registry) List() []PluginInfo {
	r.mu.RLock()
	defer r.mu.RUnlock()

	var result []PluginInfo
	for _, entry := range r.plugins {
		info := PluginInfo{
			Name:    entry.plugin.Name(),
			Version: entry.plugin.Version(),
			Status:  entry.status,
		}
		for _, t := range entry.plugin.Tools() {
			info.Tools = append(info.Tools, t.Name)
		}
		result = append(result, info)
	}
	return result
}

// AllTools returns tool definitions from all active plugins.
func (r *Registry) AllTools() []ToolDef {
	r.mu.RLock()
	defer r.mu.RUnlock()

	var tools []ToolDef
	for _, entry := range r.plugins {
		if entry.status == StatusActive {
			tools = append(tools, entry.plugin.Tools()...)
		}
	}
	return tools
}

// PluginTools returns the tool set for a named plugin, regardless of status.
func (r *Registry) PluginTools(name string) []ToolDef {
	r.mu.RLock()
	defer r.mu.RUnlock()

	entry, ok := r.plugins[name]
	if !ok {
		return nil
	}
	tools := entry.plugin.Tools()
	out := make([]ToolDef, len(tools))
	copy(out, tools)
	return out
}

func (r *Registry) replace(p Plugin) error {
	name := p.Name()

	if !ValidName(name) {
		return fmt.Errorf("plugin: invalid name: %s", name)
	}
	if r.denyList[name] {
		return fmt.Errorf("plugin: %s is denied", name)
	}
	if len(r.allowList) > 0 && !r.allowList[name] {
		return fmt.Errorf("plugin: %s not in allow list", name)
	}

	for _, tool := range p.Tools() {
		if tool.RiskLevel != "" && !ValidRiskLevels[tool.RiskLevel] {
			return fmt.Errorf("plugin: %s tool %q has invalid risk_level %q (must be safe, caution, or high)", name, tool.Name, tool.RiskLevel)
		}
	}
	if r.policy.StrictMode {
		for _, tool := range p.Tools() {
			for _, perm := range tool.Permissions {
				if !r.isPermissionAllowed(perm) {
					return fmt.Errorf("plugin: %s requires undeclared permission: %s", name, perm)
				}
			}
		}
	}

	var old Plugin
	r.mu.Lock()
	if existing, ok := r.plugins[name]; ok {
		old = existing.plugin
	}
	r.plugins[name] = &pluginEntry{
		plugin: p,
		status: StatusLoaded,
	}
	r.mu.Unlock()

	if old != nil {
		if err := old.Shutdown(); err != nil {
			log.Warn().Str("plugin", name).Err(err).Msg("plugin shutdown failed during replacement")
		}
	}
	log.Info().Str("plugin", name).Str("version", p.Version()).Msg("plugin loaded from directory")
	return nil
}

func (r *Registry) setStatus(name string, status PluginStatus) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if entry, ok := r.plugins[name]; ok {
		entry.status = status
	}
}

func (r *Registry) info(name string) (PluginInfo, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	entry, ok := r.plugins[name]
	if !ok {
		return PluginInfo{}, fmt.Errorf("plugin: %s not found", name)
	}
	info := PluginInfo{
		Name:    entry.plugin.Name(),
		Version: entry.plugin.Version(),
		Status:  entry.status,
	}
	for _, t := range entry.plugin.Tools() {
		info.Tools = append(info.Tools, t.Name)
	}
	return info, nil
}

// Enable activates a disabled plugin.
func (r *Registry) Enable(name string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	entry, ok := r.plugins[name]
	if !ok {
		return fmt.Errorf("plugin: %s not found", name)
	}
	entry.status = StatusActive
	return nil
}

// Disable deactivates a plugin.
func (r *Registry) Disable(name string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	entry, ok := r.plugins[name]
	if !ok {
		return fmt.Errorf("plugin: %s not found", name)
	}
	entry.status = StatusDisabled
	return nil
}

func (r *Registry) isPermissionAllowed(perm string) bool {
	lower := strings.ToLower(perm)
	for _, allowed := range r.policy.Allowed {
		if strings.ToLower(allowed) == lower {
			return true
		}
	}
	return false
}

// QuarantineSubdir is the directory name (a sibling under the plugins dir) into
// which the mechanic moves dead/unloadable plugins. It lives INSIDE the scanned
// plugins tree, so ScanDirectory must skip it: a quarantined plugin is out of
// service and must not be re-registered. Single source of truth — the mechanic's
// plugins/skills domain references this same constant for the dir it moves to.
const QuarantineSubdir = "mechanic-quarantine"

// ScanDirectory walks a directory and auto-registers plugins found via manifest files.
func (r *Registry) ScanDirectory(dir string) (int, error) {
	if dir == "" {
		return 0, nil
	}

	count := 0
	err := filepath.Walk(dir, func(path string, info os.FileInfo, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if info.IsDir() {
			// Never descend into the mechanic's quarantine subtree. A plugin the
			// mechanic quarantined (dead/unloadable — e.g. a strict-mode-blocked
			// permission) must stay OUT of service; re-registering it here would fail
			// on every scan/heartbeat (log spam) and never actually load. The
			// quarantine dir is inside the scanned tree, so skip it explicitly.
			if info.Name() == QuarantineSubdir {
				return filepath.SkipDir
			}
			return nil
		}
		base := strings.ToLower(info.Name())
		if base != "manifest.toml" && base != "manifest.yaml" && base != "manifest.yml" && base != "plugin.toml" && base != "plugin.yaml" && base != "plugin.yml" {
			return nil
		}

		manifest, readErr := loadManifestFile(path)
		if readErr != nil {
			log.Warn().Err(readErr).Str("path", path).Msg("plugin manifest parse failed")
			return nil
		}

		pluginDir := filepath.Dir(path)
		sp := NewScriptPlugin(*manifest, pluginDir).WithPolicy(r.policy)
		if err := r.Register(sp); err != nil {
			log.Warn().Err(err).Str("plugin", manifest.Name).Msg("plugin registration failed")
			return nil
		}
		count++
		return nil
	})

	return count, err
}
