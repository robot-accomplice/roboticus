// Code organization: part of package appstate, split from install.go (~500-line cap).
package appstate

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"roboticus/internal/plugin"
)

// installPlugins copies an app's bundled plugins/<dir> into the profile's plugins
// dir. The profile's cfg.Plugins.Dir already points there, so the profile's own
// plugin registry loads them and its agent tool registry exposes their tools.
// Tool calls then pass the same RBAC guards and tool_calls audit as any tool.
// Uninstall removes the whole profile, so the plugins go with it.
func installPlugins(srcRoot *os.Root, pluginsDst string) (int, error) {
	pluginsRoot, err := srcRoot.OpenRoot("plugins")
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, fmt.Errorf("read plugins dir: %w", err)
	}
	defer func() { _ = pluginsRoot.Close() }()
	entries, err := fs.ReadDir(pluginsRoot.FS(), ".")
	if err != nil {
		return 0, fmt.Errorf("read plugins dir: %w", err)
	}
	count := 0
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		pluginRoot, err := pluginsRoot.OpenRoot(e.Name())
		if err != nil {
			return count, fmt.Errorf("install plugin %s: %w", e.Name(), err)
		}
		err = installOnePlugin(pluginRoot, pluginsDst, e.Name())
		_ = pluginRoot.Close()
		if err != nil {
			return count, err
		}
		count++
	}
	return count, nil
}

// installOnePlugin copies one plugin dir into the profile, then validates the
// COPY and only then puts it in place under its manifest name.
//
// The order matters. Validating the source and copying it is not the same check:
// LoadManifestDir takes the first of several candidate file names that loads, and
// copyDirFromRoot skips symlinks, so a package holding a symlinked manifest.toml next to a
// regular manifest.yaml has the toml validated and the yaml installed. The copy is
// what the profile loads, so the copy is what must pass.
func installOnePlugin(srcRoot *os.Root, pluginsDst, srcName string) error {
	staging, err := os.MkdirTemp(filepath.Dir(pluginsDst), ".plugin-install-")
	if err != nil {
		return fmt.Errorf("plugin %s: stage: %w", srcName, err)
	}
	defer func() { _ = os.RemoveAll(staging) }()

	if err := copyDirFromRoot(srcRoot, staging); err != nil {
		return fmt.Errorf("install plugin %s: %w", srcName, err)
	}
	m, err := plugin.LoadManifestDir(staging)
	if err != nil {
		return fmt.Errorf("plugin %s: %w", srcName, err)
	}
	// An app package is untrusted and installs a whole profile, so it must state
	// each tool's risk. A standalone plugin may omit it and fall back to the
	// dangerous flag. Here an omission would silently become safe, so fail closed.
	for _, tool := range m.Tools {
		if tool.RiskLevel == "" {
			return fmt.Errorf("plugin %s: tool %q declares no risk_level (an app plugin must declare one)", m.Name, tool.Name)
		}
	}
	// Name the destination from the validated manifest name, never from the
	// archive's directory name, so a crafted dir name cannot leave the profile.
	final, err := containSubpath(pluginsDst, filepath.Base(m.Name))
	if err != nil {
		return fmt.Errorf("plugin %s: %w", m.Name, err)
	}
	if _, err := os.Stat(final); err == nil {
		return fmt.Errorf("plugin %s: another plugin is already installed under that name", m.Name)
	}
	if err := os.Rename(staging, final); err != nil {
		return fmt.Errorf("install plugin %s: %w", m.Name, err)
	}
	return nil
}

// copyDirFromRoot copies a plugin tree confined to srcRoot into dst. Symlinks
// are skipped so an untrusted package cannot pull in files from outside its own
// directory.
func copyDirFromRoot(srcRoot *os.Root, dst string) error {
	dstRoot, err := os.OpenRoot(dst)
	if err != nil {
		return err
	}
	defer func() { _ = dstRoot.Close() }()
	return fs.WalkDir(srcRoot.FS(), ".", func(rel string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		switch {
		case d.IsDir():
			return dstRoot.MkdirAll(rel, 0o755)
		case d.Type().IsRegular():
			data, err := srcRoot.ReadFile(rel)
			if err != nil {
				return err
			}
			info, err := d.Info()
			if err != nil {
				return err
			}
			return dstRoot.WriteFile(rel, data, info.Mode().Perm())
		}
		return nil
	})
}
