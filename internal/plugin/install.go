package plugin

import (
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

func cleanPluginDir(dir string) (string, error) {
	trimmed := strings.TrimSpace(dir)
	if trimmed == "" || strings.Contains(trimmed, "..") {
		return "", fmt.Errorf("invalid plugin directory %q", dir)
	}
	absDir, err := filepath.Abs(trimmed)
	if err != nil {
		return "", fmt.Errorf("resolve plugin directory: %w", err)
	}
	parent := filepath.Dir(absDir)
	if parent == absDir || !strings.HasPrefix(absDir, parent+string(filepath.Separator)) {
		return "", fmt.Errorf("invalid plugin directory %q", dir)
	}
	return absDir, nil
}

// InstallFromSource copies a manifest-backed plugin directory into the runtime plugin root.
func InstallFromSource(sourcePath, pluginDir string) error {
	cleanSource := strings.TrimSpace(sourcePath)
	if cleanSource == "" || strings.Contains(cleanSource, "..") {
		return fmt.Errorf("invalid source_path %q", sourcePath)
	}
	absSource, err := filepath.Abs(cleanSource)
	if err != nil {
		return fmt.Errorf("resolve source_path: %w", err)
	}
	sourceParent := filepath.Dir(absSource)
	if sourceParent == absSource || !strings.HasPrefix(absSource, sourceParent+string(filepath.Separator)) {
		return fmt.Errorf("invalid source_path %q", sourcePath)
	}
	info, err := os.Stat(absSource)
	if err != nil {
		return fmt.Errorf("stat source_path: %w", err)
	}
	if !info.IsDir() {
		return fmt.Errorf("source_path %q is not a directory", sourcePath)
	}

	absPluginDir, err := cleanPluginDir(pluginDir)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(absPluginDir, 0o755); err != nil {
		return fmt.Errorf("create plugin dir: %w", err)
	}

	return filepath.Walk(absSource, func(path string, info fs.FileInfo, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(absSource, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return fmt.Errorf("source path %q escapes source root", path)
		}
		target, err := filepath.Abs(filepath.Join(absPluginDir, rel))
		if err != nil {
			return err
		}
		if !strings.HasPrefix(target, absPluginDir+string(filepath.Separator)) {
			return fmt.Errorf("target path %q escapes plugin directory", target)
		}
		if info.IsDir() {
			return os.MkdirAll(target, info.Mode())
		}
		parentDir := filepath.Dir(target)
		if parentDir != absPluginDir {
			if !strings.HasPrefix(parentDir, absPluginDir+string(filepath.Separator)) {
				return fmt.Errorf("target parent %q escapes plugin directory", parentDir)
			}
			if err := os.MkdirAll(parentDir, 0o755); err != nil {
				return err
			}
		}
		in, err := os.Open(path)
		if err != nil {
			return err
		}
		defer func() { _ = in.Close() }()
		out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, info.Mode())
		if err != nil {
			return err
		}
		defer func() { _ = out.Close() }()
		_, err = io.Copy(out, in)
		return err
	})
}

// InstallCompat writes a minimal manifest-backed plugin directory for the legacy
// name/content install contract.
func InstallCompat(pluginDir, name, content string) error {
	if !ValidName(name) || strings.Contains(name, "..") || strings.ContainsAny(name, `/\`) {
		return fmt.Errorf("invalid plugin name %q", name)
	}
	absPluginDir, err := cleanPluginDir(pluginDir)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(absPluginDir, 0o755); err != nil {
		return fmt.Errorf("create plugin dir: %w", err)
	}
	manifest := []byte(fmt.Sprintf(
		"name = %q\nversion = %q\ndescription = %q\n\n[[tools]]\nname = %q\ndescription = %q\n",
		name, "1.0.0", "compatibility-installed plugin", "main", "compatibility-installed tool",
	))
	manifestPath, err := filepath.Abs(filepath.Join(absPluginDir, "manifest.toml"))
	if err != nil || !strings.HasPrefix(manifestPath, absPluginDir+string(filepath.Separator)) {
		return fmt.Errorf("invalid manifest path")
	}
	if err := os.WriteFile(manifestPath, manifest, 0o644); err != nil {
		return fmt.Errorf("write manifest: %w", err)
	}
	scriptPath, err := filepath.Abs(filepath.Join(absPluginDir, "main"))
	if err != nil || !strings.HasPrefix(scriptPath, absPluginDir+string(filepath.Separator)) {
		return fmt.Errorf("invalid script path")
	}
	if err := os.WriteFile(scriptPath, []byte(content), 0o755); err != nil {
		return fmt.Errorf("write script: %w", err)
	}
	return nil
}

// RemoveInstall removes an installed plugin directory.
func RemoveInstall(pluginDir string) error {
	absPluginDir, err := cleanPluginDir(pluginDir)
	if err != nil {
		return err
	}
	return os.RemoveAll(absPluginDir)
}
