package appstate

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"

	"roboticus/internal/configstate"
	"roboticus/internal/core"
	"roboticus/internal/db"
)

// InstalledManifestName is the file install keeps in the profile dir so the daemon and CLI can read the
// app's declared settings at runtime.
const InstalledManifestName = "manifest.toml"

// LoadInstalledSettings returns the required settings the active profile's app declares. A profile with
// no kept manifest declares none. A manifest that exists but fails to parse is an error.
func LoadInstalledSettings(cfg *core.Config) ([]configstate.AppSettingDecl, error) {
	path := filepath.Join(core.InstanceDir(cfg), InstalledManifestName)
	m, err := ReadManifest(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("installed app manifest %s: %w", path, err)
	}
	return m.Settings, nil
}

// NewFeatureGate builds the gate for the active profile from its kept manifest.
func NewFeatureGate(store *db.Store, cfg *core.Config) (*configstate.FeatureGate, error) {
	decls, err := LoadInstalledSettings(cfg)
	if err != nil {
		return nil, err
	}
	return configstate.NewFeatureGate(store, decls), nil
}
