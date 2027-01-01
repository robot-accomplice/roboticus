// Package pluginstate builds plugin inventory projections from local
// configuration. It is the shared producer for daemon startup and CLI
// read-side plugin inspection.
package pluginstate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/rs/zerolog/log"

	"roboticus/internal/core"
	"roboticus/internal/llm"
	"roboticus/internal/plugin"
)

var (
	ErrInvalidInstallRequest = errors.New("invalid plugin install request")
	ErrPluginAlreadyExists   = errors.New("plugin already installed")
)

var pluginManifestFiles = []string{"manifest.toml", "manifest.yaml", "manifest.yml", "plugin.toml", "plugin.yaml", "plugin.yml"}

// ToolSurfaceSyncer is the narrow runtime seam needed after a hot plugin
// install/control command changes the active plugin registry.
type ToolSurfaceSyncer interface {
	SyncPluginTools(*plugin.Registry) int
	EmbedDescriptors(context.Context, *llm.EmbeddingClient) error
}

// InstallRequest describes a plugin install command independent of transport.
type InstallRequest struct {
	Name         string
	Content      string
	SourcePath   string
	SourceURL    string
	SourceSubdir string
}

// InstallResult is the connector-agnostic plugin install projection.
type InstallResult struct {
	Status string `json:"status"`
	Name   string `json:"name"`
	Path   string `json:"path"`
}

func (e InstallRequest) validate() error {
	if strings.TrimSpace(e.Name) == "" {
		return fmt.Errorf("%w: name is required", ErrInvalidInstallRequest)
	}
	// The name becomes a directory under the plugins root, and a failed load removes that
	// directory. A name like "../x" would write outside the root and then delete what is there.
	if !plugin.ValidName(strings.TrimSpace(e.Name)) {
		return fmt.Errorf("%w: name %q must be letters, digits, '_' or '-'", ErrInvalidInstallRequest, e.Name)
	}
	if strings.TrimSpace(e.Content) == "" && strings.TrimSpace(e.SourcePath) == "" && strings.TrimSpace(e.SourceURL) == "" {
		return fmt.Errorf("%w: content, source_path, or source_url is required", ErrInvalidInstallRequest)
	}
	return nil
}

// InstallPlugin installs a plugin into the configured plugin directory and, if
// a live registry is supplied, hot-loads it and refreshes the active tool
// surface. This is command business logic and must not live in HTTP/CLI
// connectors.
func InstallPlugin(ctx context.Context, cfg *core.Config, reg *plugin.Registry, tools ToolSurfaceSyncer, ec *llm.EmbeddingClient, req InstallRequest) (InstallResult, error) {
	if err := req.validate(); err != nil {
		return InstallResult{}, err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	pluginsDir := ""
	if cfg != nil {
		pluginsDir = strings.TrimSpace(cfg.Plugins.Dir)
	}
	if pluginsDir == "" {
		pluginsDir = filepath.Join(core.ConfigDir(), "plugins")
	}

	name := strings.TrimSpace(req.Name)
	if name == "" || name == "." || name == ".." || strings.Contains(name, "..") || strings.ContainsAny(name, `/\`) {
		return InstallResult{}, fmt.Errorf("%w: invalid plugin name %q", ErrInvalidInstallRequest, req.Name)
	}
	absPluginsDir, err := filepath.Abs(pluginsDir)
	if err != nil {
		return InstallResult{}, fmt.Errorf("resolve plugins directory: %w", err)
	}
	pluginDir, err := filepath.Abs(filepath.Join(absPluginsDir, name))
	if err != nil || !strings.HasPrefix(pluginDir, absPluginsDir+string(filepath.Separator)) {
		return InstallResult{}, fmt.Errorf("%w: plugin directory escapes plugins root", ErrInvalidInstallRequest)
	}
	if _, err := os.Stat(pluginDir); err == nil {
		return InstallResult{}, ErrPluginAlreadyExists
	} else if err != nil && !os.IsNotExist(err) {
		return InstallResult{}, fmt.Errorf("stat plugin directory: %w", err)
	}

	if strings.TrimSpace(req.SourcePath) != "" {
		if err := plugin.InstallFromSource(req.SourcePath, pluginDir); err != nil {
			return InstallResult{}, err
		}
	} else if strings.TrimSpace(req.SourceURL) != "" {
		sourceDir, cleanup, err := fetchPluginSource(ctx, strings.TrimSpace(req.SourceURL), strings.TrimSpace(req.SourceSubdir))
		if err != nil {
			return InstallResult{}, err
		}
		defer cleanup()
		if err := plugin.InstallFromSource(sourceDir, pluginDir); err != nil {
			return InstallResult{}, err
		}
	} else if err := plugin.InstallCompat(pluginDir, name, req.Content); err != nil {
		return InstallResult{}, err
	}

	if reg != nil {
		if _, err := reg.LoadDirectory(pluginDir); err != nil {
			_ = plugin.RemoveInstall(pluginDir)
			return InstallResult{}, err
		}
		SyncPluginToolSurface(ctx, tools, reg, ec)
	}

	return InstallResult{Status: "installed", Name: name, Path: pluginDir}, nil
}

// CatalogEntry is the install-relevant subset of a remote plugin catalog row.
type CatalogEntry struct {
	Name         string `json:"name"`
	SourceURL    string `json:"source_url"`
	SourceSubdir string `json:"source_subdir"`
}

// InstallCatalogPlugin resolves a name-only catalog install into an explicit
// install request. Catalog resolution is shared command logic, not UI/API logic.
func InstallCatalogPlugin(ctx context.Context, cfg *core.Config, reg *plugin.Registry, tools ToolSurfaceSyncer, ec *llm.EmbeddingClient, name string) (InstallResult, error) {
	entry, err := ResolveCatalogEntry(ctx, cfg, name)
	if err != nil {
		return InstallResult{}, err
	}
	return InstallPlugin(ctx, cfg, reg, tools, ec, InstallRequest{
		Name:         entry.Name,
		SourceURL:    entry.SourceURL,
		SourceSubdir: entry.SourceSubdir,
	})
}

// ResolveCatalogEntry returns an installable catalog entry. It deliberately
// refuses metadata-only rows: plugin installation requires an explicit source
// instead of guessing a repository layout from the plugin name.
func ResolveCatalogEntry(ctx context.Context, cfg *core.Config, name string) (CatalogEntry, error) {
	target := strings.ToLower(strings.TrimSpace(name))
	if target == "" {
		return CatalogEntry{}, fmt.Errorf("%w: name is required", ErrInvalidInstallRequest)
	}
	for _, entry := range fetchCatalogEntries(ctx, cfg) {
		if strings.ToLower(entry.Name) == target && strings.TrimSpace(entry.SourceURL) != "" {
			return entry, nil
		}
	}
	return CatalogEntry{}, fmt.Errorf("%w: catalog entry %q has no install source", ErrInvalidInstallRequest, name)
}

func fetchCatalogEntries(ctx context.Context, cfg *core.Config) []CatalogEntry {
	if cfg == nil || strings.TrimSpace(cfg.Plugins.CatalogURL) == "" {
		return nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimSpace(cfg.Plugins.CatalogURL), nil)
	if err != nil {
		return nil
	}
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil
	}
	var entries []CatalogEntry
	if err := json.NewDecoder(resp.Body).Decode(&entries); err != nil {
		return nil
	}
	return entries
}

// SyncPluginToolSurface refreshes runtime tool descriptors after plugin
// registry mutation. It is shared by all plugin control connectors.
func SyncPluginToolSurface(ctx context.Context, tools ToolSurfaceSyncer, reg *plugin.Registry, ec *llm.EmbeddingClient) {
	if tools == nil {
		return
	}
	tools.SyncPluginTools(reg)
	if ec != nil {
		_ = tools.EmbedDescriptors(ctx, ec)
	}
}

func EnablePlugin(ctx context.Context, reg *plugin.Registry, tools ToolSurfaceSyncer, ec *llm.EmbeddingClient, name string) error {
	if reg == nil {
		return errors.New("plugin registry not configured")
	}
	if err := reg.Enable(name); err != nil {
		return err
	}
	SyncPluginToolSurface(ctx, tools, reg, ec)
	return nil
}

func DisablePlugin(ctx context.Context, reg *plugin.Registry, tools ToolSurfaceSyncer, ec *llm.EmbeddingClient, name string) error {
	if reg == nil {
		return errors.New("plugin registry not configured")
	}
	if err := reg.Disable(name); err != nil {
		return err
	}
	SyncPluginToolSurface(ctx, tools, reg, ec)
	return nil
}

// BuildRegistry constructs the configured manifest-backed plugin registry.
// When initPlugins is true, plugin requirements are checked and healthy plugins
// are promoted to active status. CLI read-side callers should use the same
// value as the daemon so inventory semantics do not split.
func BuildRegistry(cfg *core.Config, initPlugins bool) (*plugin.Registry, error) {
	reg := plugin.NewRegistry(cfg.Plugins.Allow, cfg.Plugins.Deny, plugin.PermissionPolicy{
		StrictMode:          cfg.Plugins.StrictPermissions,
		AllowedInterpreters: append([]string(nil), cfg.Skills.AllowedInterpreters...),
		MaxOutputBytes:      cfg.Skills.ScriptMaxOutputBytes,
		SandboxEnv:          cfg.Skills.SandboxEnv,
		Sandbox:             cfg.ScriptSandboxApplier(),
		ConfineScripts:      cfg.Sandbox.ConfineScripts,
		ScriptWritableRoots: cfg.ScriptWritableRoots(),
		EnvPassthrough:      cfg.Sandbox.EnvPassthrough,
		ProtectedPaths:      cfg.ProtectedPaths(),
		MaxTimeoutSeconds:   cfg.Skills.ScriptTimeoutSeconds,
	})

	dir := strings.TrimSpace(cfg.Plugins.Dir)
	if dir == "" {
		return reg, nil
	}

	info, err := os.Stat(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return reg, nil
		}
		return nil, fmt.Errorf("plugin registry: stat %q: %w", dir, err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("plugin registry: %q is not a directory", dir)
	}

	loaded, err := reg.ScanDirectory(dir)
	if err != nil {
		return nil, fmt.Errorf("plugin registry: scan %q: %w", dir, err)
	}
	if initPlugins {
		for _, initErr := range reg.InitAll() {
			log.Warn().Err(initErr).Str("dir", dir).Msg("plugin init failed")
		}
	}
	if loaded > 0 {
		log.Info().Int("count", loaded).Str("dir", dir).Msg("plugin registry loaded")
	}
	return reg, nil
}

// ListInstalled returns installed plugin inventory from the configured local
// plugin registry plus evidence fields for CLI/reporting surfaces.
func ListInstalled(cfg *core.Config) (map[string]any, error) {
	reg, err := BuildRegistry(cfg, true)
	if err != nil {
		return nil, err
	}
	plugins := reg.List()
	if plugins == nil {
		plugins = []plugin.PluginInfo{}
	}
	plugins = appendDeniedPluginManifests(cfg, plugins)
	return map[string]any{
		"plugins":  plugins,
		"evidence": "local_plugin_registry",
		"source":   cfg.Plugins.Dir,
	}, nil
}

type PolicyMutationResult struct {
	Status string `json:"status"`
	Name   string `json:"name"`
	Path   string `json:"path"`
}

// SetPluginEnabled mutates durable plugin policy consumed by BuildRegistry.
// It intentionally does not toggle a caller-local plugin.Registry, because a
// CLI process-local registry is not the running daemon's tool surface.
// SetPluginEnabled flips a plugin's local policy by patching plugins.allow/plugins.deny through
// the canonical config writer.
//
// It previously hand-rolled its own Load -> mutate -> MarshalTOML -> os.WriteFile(0o644) cycle,
// which made it a ROGUE config writer: it was the only config write in the tree that skipped all
// seven protections core.ApplyConfigPatchAtPathWithOptions provides --
//
//	serialization  a raw write bypasses RunSerializedConfigWrite, so a concurrent writer's update
//	               is lost (the exact hazard that serializer exists to prevent)
//	validation     an invalid merged config was written exit-0, to brick the next load
//	authority      the agency-authority mutation contract was not consulted
//	unsafe-fs      the unsafe-filesystem confirmation contract was not consulted
//	atomicity      a crash / disk-full mid-write truncated the LIVE config
//	permissions    0o644 published a file holding inline provider api_key values to every local user
//	audit trail    the config_patch:latest record was never written
//
// The patch is scoped to plugins.*, so neither the authority diff nor the patch-scoped unsafe-fs
// check can false-positive on a pre-existing setting this call never touched -- no override
// options are needed or passed. store may be nil: the audit record is best-effort.
func SetPluginEnabled(ctx context.Context, store core.DBExecer, configPath string, enabled bool, name string) (PolicyMutationResult, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return PolicyMutationResult{}, fmt.Errorf("%w: name is required", ErrInvalidInstallRequest)
	}
	if !plugin.ValidName(name) || strings.Contains(name, "..") || strings.ContainsAny(name, `/\`) {
		return PolicyMutationResult{}, fmt.Errorf("%w: invalid plugin name %q", ErrInvalidInstallRequest, name)
	}
	cfg, err := core.LoadConfigFromFile(configPath)
	if err != nil {
		return PolicyMutationResult{}, err
	}
	absPluginsDir, err := filepath.Abs(resolvePluginDir(&cfg))
	if err != nil {
		return PolicyMutationResult{}, fmt.Errorf("resolve plugins directory: %w", err)
	}
	pluginDir, err := filepath.Abs(filepath.Join(absPluginsDir, name))
	if err != nil || !strings.HasPrefix(pluginDir, absPluginsDir+string(filepath.Separator)) {
		return PolicyMutationResult{}, fmt.Errorf("%w: plugin directory escapes plugins root", ErrInvalidInstallRequest)
	}
	if _, err := plugin.LoadManifestDir(pluginDir); err != nil {
		return PolicyMutationResult{}, err
	}
	plugins := map[string]any{"deny": mutateNameList(cfg.Plugins.Deny, name, !enabled)}
	if enabled && len(cfg.Plugins.Allow) > 0 {
		plugins["allow"] = mutateNameList(cfg.Plugins.Allow, name, true)
	}
	if _, err := core.ApplyConfigPatchAtPathWithOptions(ctx, store, configPath,
		map[string]any{"plugins": plugins}, core.ConfigPatchOptions{}); err != nil {
		return PolicyMutationResult{}, err
	}
	status := "disabled"
	if enabled {
		status = "enabled"
	}
	return PolicyMutationResult{Status: status, Name: name, Path: pluginDir}, nil
}

func ListRegistry(reg *plugin.Registry) []plugin.PluginInfo {
	if reg == nil {
		return []plugin.PluginInfo{}
	}
	plugins := reg.List()
	if plugins == nil {
		return []plugin.PluginInfo{}
	}
	return plugins
}

func appendDeniedPluginManifests(cfg *core.Config, plugins []plugin.PluginInfo) []plugin.PluginInfo {
	if cfg == nil || len(cfg.Plugins.Deny) == 0 {
		return plugins
	}
	byName := make(map[string]bool, len(plugins))
	for _, p := range plugins {
		byName[p.Name] = true
	}
	absPluginsDir, err := filepath.Abs(resolvePluginDir(cfg))
	if err != nil {
		return plugins
	}
	for _, name := range cfg.Plugins.Deny {
		name = strings.TrimSpace(name)
		if name == "" || byName[name] || strings.Contains(name, "..") || strings.ContainsAny(name, `/\`) {
			continue
		}
		pluginDir, err := filepath.Abs(filepath.Join(absPluginsDir, name))
		if err != nil || !strings.HasPrefix(pluginDir, absPluginsDir+string(filepath.Separator)) {
			continue
		}
		manifest, err := plugin.LoadManifestDir(pluginDir)
		if err != nil {
			continue
		}
		info := plugin.PluginInfo{
			Name:    manifest.Name,
			Version: manifest.Version,
			Status:  plugin.StatusDisabled,
		}
		for _, tool := range manifest.Tools {
			info.Tools = append(info.Tools, tool.Name)
		}
		plugins = append(plugins, info)
		byName[manifest.Name] = true
	}
	sort.SliceStable(plugins, func(i, j int) bool {
		return plugins[i].Name < plugins[j].Name
	})
	return plugins
}

func resolvePluginDir(cfg *core.Config) string {
	if cfg == nil || strings.TrimSpace(cfg.Plugins.Dir) == "" {
		return filepath.Join(core.ConfigDir(), "plugins")
	}
	return cfg.Plugins.Dir
}

func mutateNameList(values []string, name string, present bool) []string {
	seen := make(map[string]bool, len(values)+1)
	out := make([]string, 0, len(values)+1)
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" || seen[value] || value == name {
			continue
		}
		seen[value] = true
		out = append(out, value)
	}
	if present && !seen[name] {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}
