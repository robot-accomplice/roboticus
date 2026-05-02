// Package pluginstate builds plugin inventory projections from local
// configuration. It is the shared producer for daemon startup and CLI
// read-side plugin inspection.
package pluginstate

import (
	"fmt"
	"os"
	"strings"

	"github.com/rs/zerolog/log"

	"roboticus/internal/core"
	"roboticus/internal/plugin"
)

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
