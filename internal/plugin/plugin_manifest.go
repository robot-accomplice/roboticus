// Code organization: part of package plugin, split from plugin.go (~500-line cap).
package plugin

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	toml "github.com/pelletier/go-toml/v2"
	"gopkg.in/yaml.v3"
)

func loadManifestFile(path string) (*Manifest, error) {
	absPath, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("resolve manifest path: %w", err)
	}
	absDir := filepath.Dir(absPath)
	if absDir == absPath || !strings.HasPrefix(absPath, absDir+string(filepath.Separator)) {
		return nil, fmt.Errorf("invalid manifest path %q", path)
	}
	data, err := os.ReadFile(absPath)
	if err != nil {
		return nil, err
	}

	var manifest Manifest
	switch strings.ToLower(filepath.Ext(absPath)) {
	case ".yaml", ".yml":
		if err := yaml.Unmarshal(data, &manifest); err != nil {
			return nil, fmt.Errorf("yaml decode: %w", err)
		}
	default:
		if err := toml.Unmarshal(data, &manifest); err != nil {
			return nil, fmt.Errorf("toml decode: %w", err)
		}
	}

	if err := ValidateManifest(&manifest); err != nil {
		return nil, err
	}
	return &manifest, nil
}

// LoadManifestDir loads a manifest from a plugin directory, accepting toml/yaml/yml.
func LoadManifestDir(dir string) (*Manifest, error) {
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return nil, fmt.Errorf("resolve plugin directory: %w", err)
	}
	for _, name := range []string{"manifest.toml", "manifest.yaml", "manifest.yml", "plugin.toml", "plugin.yaml", "plugin.yml"} {
		path, err := filepath.Abs(filepath.Join(absDir, name))
		if err != nil || !strings.HasPrefix(path, absDir+string(filepath.Separator)) {
			continue
		}
		if _, err := os.Stat(path); err == nil {
			return loadManifestFile(path)
		}
	}
	return nil, fmt.Errorf("plugin directory %q must contain manifest.toml or manifest.yaml", dir)
}

// --- File hash for hot-reload ---

// FileHash returns the SHA-256 hex digest of a file.
func FileHash(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	h := sha256.Sum256(data)
	return hex.EncodeToString(h[:]), nil
}

// DirHash returns a combined hash of all files in a directory.
func DirHash(dir string) (string, error) {
	h := sha256.New()
	err := filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		h.Write([]byte(path))
		h.Write(data)
		return nil
	})
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
