// Package pluginstate builds plugin inventory projections from local
// configuration. It is the shared producer for daemon startup and CLI
// read-side plugin inspection.
package pluginstate

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/rs/zerolog/log"

	"roboticus/internal/core"
	"roboticus/internal/llm"
	"roboticus/internal/plugin"
)

var (
	ErrInvalidInstallRequest = errors.New("invalid plugin install request")
	ErrPluginAlreadyExists   = errors.New("plugin already installed")
)

// ToolSurfaceSyncer is the narrow runtime seam needed after a hot plugin
// install/control command changes the active plugin registry.
type ToolSurfaceSyncer interface {
	SyncPluginTools(*plugin.Registry) int
	EmbedDescriptors(context.Context, *llm.EmbeddingClient) error
}

// InstallRequest describes a plugin install command independent of transport.
type InstallRequest struct {
	Name       string
	Content    string
	SourcePath string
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
	if strings.TrimSpace(e.Content) == "" && strings.TrimSpace(e.SourcePath) == "" {
		return fmt.Errorf("%w: content or source_path is required", ErrInvalidInstallRequest)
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
	pluginDir := filepath.Join(pluginsDir, name)
	if _, err := os.Stat(pluginDir); err == nil {
		return InstallResult{}, ErrPluginAlreadyExists
	} else if err != nil && !os.IsNotExist(err) {
		return InstallResult{}, fmt.Errorf("stat plugin directory: %w", err)
	}

	if strings.TrimSpace(req.SourcePath) != "" {
		if err := plugin.InstallFromSource(req.SourcePath, pluginDir); err != nil {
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
	return map[string]any{
		"plugins":  plugins,
		"evidence": "local_plugin_registry",
		"source":   cfg.Plugins.Dir,
	}, nil
}
