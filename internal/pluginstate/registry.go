// Package pluginstate builds plugin inventory projections from local
// configuration. It is the shared producer for daemon startup and CLI
// read-side plugin inspection.
package pluginstate

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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

var pluginManifestFiles = []string{"manifest.toml", "manifest.yaml", "manifest.yml"}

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

func fetchPluginSource(ctx context.Context, sourceURL, sourceSubdir string) (string, func(), error) {
	tmpDir, err := os.MkdirTemp("", "roboticus-plugin-source-*")
	if err != nil {
		return "", func() {}, err
	}
	cleanup := func() { _ = os.RemoveAll(tmpDir) }
	archivePath := filepath.Join(tmpDir, "source")
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, sourceURL, nil)
	if err != nil {
		cleanup()
		return "", func() {}, err
	}
	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		cleanup()
		return "", func() {}, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		cleanup()
		return "", func() {}, fmt.Errorf("download plugin source: status %d", resp.StatusCode)
	}
	out, err := os.Create(archivePath)
	if err != nil {
		cleanup()
		return "", func() {}, err
	}
	// Cap the download so a malicious or runaway source can't exhaust disk.
	n, err := io.Copy(out, io.LimitReader(resp.Body, maxPluginDownloadBytes+1))
	if err != nil {
		_ = out.Close()
		cleanup()
		return "", func() {}, err
	}
	if n > maxPluginDownloadBytes {
		_ = out.Close()
		cleanup()
		return "", func() {}, fmt.Errorf("plugin source exceeds %d-byte download cap", maxPluginDownloadBytes)
	}
	if err := out.Close(); err != nil {
		cleanup()
		return "", func() {}, err
	}
	extractDir := filepath.Join(tmpDir, "extract")
	switch {
	case strings.HasSuffix(sourceURL, ".tar.gz"):
		err = extractTarGz(archivePath, extractDir)
	default:
		err = extractZip(archivePath, extractDir)
	}
	if err != nil {
		cleanup()
		return "", func() {}, err
	}
	sourceDir, err := resolvePluginSourceDir(extractDir, sourceSubdir)
	if err != nil {
		cleanup()
		return "", func() {}, err
	}
	return sourceDir, cleanup, nil
}

func resolvePluginSourceDir(extractDir, sourceSubdir string) (string, error) {
	subdir := strings.TrimSpace(sourceSubdir)
	candidates := []string{extractDir}
	if subdir != "" {
		cleanSubdir, err := cleanArchiveSubdir(subdir)
		if err != nil {
			return "", err
		}
		candidates = []string{filepath.Join(extractDir, cleanSubdir)}
	}
	if singleRoot, ok := singleExtractedRoot(extractDir); ok {
		if subdir == "" {
			candidates = append(candidates, singleRoot)
		} else {
			cleanSubdir, err := cleanArchiveSubdir(subdir)
			if err != nil {
				return "", err
			}
			candidates = append(candidates, filepath.Join(singleRoot, cleanSubdir))
		}
	}
	for _, candidate := range candidates {
		if hasPluginManifest(candidate) {
			return candidate, nil
		}
	}
	return "", fmt.Errorf("plugin source missing manifest.toml or manifest.yaml under %q", sourceSubdir)
}

func cleanArchiveSubdir(subdir string) (string, error) {
	clean := filepath.Clean(subdir)
	if clean == "." || filepath.IsAbs(clean) || clean == ".." || strings.HasPrefix(clean, ".."+string(os.PathSeparator)) {
		return "", fmt.Errorf("invalid plugin source_subdir %q", subdir)
	}
	return clean, nil
}

func singleExtractedRoot(extractDir string) (string, bool) {
	entries, err := os.ReadDir(extractDir)
	if err != nil || len(entries) != 1 || !entries[0].IsDir() {
		return "", false
	}
	return filepath.Join(extractDir, entries[0].Name()), true
}

func hasPluginManifest(dir string) bool {
	for _, name := range pluginManifestFiles {
		if info, err := os.Stat(filepath.Join(dir, name)); err == nil && !info.IsDir() {
			return true
		}
	}
	return false
}

const (
	// maxPluginDownloadBytes caps the compressed plugin source download.
	maxPluginDownloadBytes = 100 << 20 // 100 MiB
	// maxPluginExtractBytes caps total DECOMPRESSED output across all entries —
	// the zip/tar-bomb guard (a tiny archive can inflate to gigabytes).
	maxPluginExtractBytes = 500 << 20 // 500 MiB
)

// copyEntryWithinBudget copies one archive entry, debiting *budget. It fails
// closed if the running decompressed total would exceed the cap, so an inflating
// archive can't fill the disk.
func copyEntryWithinBudget(dst io.Writer, src io.Reader, budget *int64) error {
	n, err := io.Copy(dst, io.LimitReader(src, *budget+1))
	*budget -= n
	if *budget < 0 {
		return fmt.Errorf("plugin archive exceeds %d-byte extract cap (possible zip bomb)", int64(maxPluginExtractBytes))
	}
	return err
}

func extractTarGz(archive, dest string) error {
	f, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	gr, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer func() { _ = gr.Close() }()
	tr := tar.NewReader(gr)
	budget := int64(maxPluginExtractBytes)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		target, err := safeArchiveTarget(dest, hdr.Name)
		if err != nil {
			return err
		}
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, os.FileMode(hdr.Mode))
			if err != nil {
				return err
			}
			if err := copyEntryWithinBudget(out, tr, &budget); err != nil {
				_ = out.Close()
				return err
			}
			_ = out.Close()
		}
	}
}

func extractZip(archive, dest string) error {
	r, err := zip.OpenReader(archive)
	if err != nil {
		return err
	}
	defer func() { _ = r.Close() }()
	budget := int64(maxPluginExtractBytes)
	for _, f := range r.File {
		target, err := safeArchiveTarget(dest, f.Name)
		if err != nil {
			return err
		}
		if f.FileInfo().IsDir() {
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, f.Mode())
		if err != nil {
			_ = rc.Close()
			return err
		}
		if err := copyEntryWithinBudget(out, rc, &budget); err != nil {
			_ = out.Close()
			_ = rc.Close()
			return err
		}
		_ = out.Close()
		_ = rc.Close()
	}
	return nil
}

func safeArchiveTarget(dest, name string) (string, error) {
	target := filepath.Join(dest, name)
	cleanDest := filepath.Clean(dest)
	cleanTarget := filepath.Clean(target)
	if cleanTarget != cleanDest && !strings.HasPrefix(cleanTarget, cleanDest+string(os.PathSeparator)) {
		return "", fmt.Errorf("invalid path in archive: %s", name)
	}
	return target, nil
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
func SetPluginEnabled(configPath string, enabled bool, name string) (PolicyMutationResult, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return PolicyMutationResult{}, fmt.Errorf("%w: name is required", ErrInvalidInstallRequest)
	}
	cfg, err := core.LoadConfigFromFile(configPath)
	if err != nil {
		return PolicyMutationResult{}, err
	}
	pluginDir := filepath.Join(resolvePluginDir(&cfg), name)
	if _, err := plugin.LoadManifestDir(pluginDir); err != nil {
		return PolicyMutationResult{}, err
	}
	cfg.Plugins.Deny = mutateNameList(cfg.Plugins.Deny, name, !enabled)
	if enabled && len(cfg.Plugins.Allow) > 0 {
		cfg.Plugins.Allow = mutateNameList(cfg.Plugins.Allow, name, true)
	}
	data, err := core.MarshalTOML(&cfg)
	if err != nil {
		return PolicyMutationResult{}, err
	}
	if err := os.MkdirAll(filepath.Dir(configPath), 0o755); err != nil {
		return PolicyMutationResult{}, err
	}
	if err := os.WriteFile(configPath, data, 0o644); err != nil {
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
	for _, name := range cfg.Plugins.Deny {
		name = strings.TrimSpace(name)
		if name == "" || byName[name] {
			continue
		}
		manifest, err := plugin.LoadManifestDir(filepath.Join(resolvePluginDir(cfg), name))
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
