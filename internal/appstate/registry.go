package appstate

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
)

// InstalledApp is a persisted registry entry for an installed app/profile. The
// registry (apps.json) drives `apps list`, the dashboard "installed" flag, and
// uninstall. It lives alongside the config dir, independent of any one profile.
type InstalledApp struct {
	Name       string  `json:"name"`
	Kind       AppKind `json:"kind,omitempty"`
	Active     bool    `json:"active,omitempty"`
	Version    string  `json:"version"`
	ProfileDir string  `json:"profile_dir"`
	AgentName  string  `json:"agent_name"`
}

// EffectiveKind returns the installed app's kind, defaulting legacy entries to AppKindApp.
func (a InstalledApp) EffectiveKind() AppKind {
	if a.Kind == "" {
		return AppKindApp
	}
	return a.Kind
}

// registryPath returns the apps.json path: the parent of the profiles root
// (i.e. the config dir), so it survives individual profile removal.
func registryPath(profilesRoot string) string {
	return filepath.Join(filepath.Dir(profilesRoot), "apps.json")
}

// ReadRegistry returns the installed-apps registry (nil if none yet).
func ReadRegistry(profilesRoot string) ([]InstalledApp, error) {
	data, err := os.ReadFile(registryPath(profilesRoot))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var apps []InstalledApp
	if err := json.Unmarshal(data, &apps); err != nil {
		return nil, fmt.Errorf("parse apps registry: %w", err)
	}
	return apps, nil
}

func writeRegistry(profilesRoot string, apps []InstalledApp) error {
	sort.Slice(apps, func(i, j int) bool { return apps[i].Name < apps[j].Name })
	data, err := json.MarshalIndent(apps, "", "  ")
	if err != nil {
		return err
	}
	p := registryPath(profilesRoot)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	return os.WriteFile(p, data, 0o644)
}

func registerInstall(profilesRoot string, m *Manifest, profileDir string) error {
	apps, err := ReadRegistry(profilesRoot)
	if err != nil {
		return err
	}
	kept := make([]InstalledApp, 0, len(apps)+1)
	wasActive := false
	for _, a := range apps {
		if a.Name != m.Package.Name {
			kept = append(kept, a)
		} else {
			wasActive = a.Active
		}
	}
	kept = append(kept, InstalledApp{
		Name:       m.Package.Name,
		Kind:       m.EffectiveKind(),
		Active:     wasActive,
		Version:    m.Package.Version,
		ProfileDir: profileDir,
		AgentName:  m.Profile.AgentName,
	})
	return writeRegistry(profilesRoot, kept)
}

// Uninstall removes an installed app: its profile directory and its registry entry.
func Uninstall(profilesRoot, name string) error {
	apps, err := ReadRegistry(profilesRoot)
	if err != nil {
		return err
	}
	kept := make([]InstalledApp, 0, len(apps))
	found := false
	for _, a := range apps {
		if a.Name == name {
			found = true
			if a.ProfileDir != "" {
				if err := os.RemoveAll(a.ProfileDir); err != nil {
					return fmt.Errorf("remove profile dir: %w", err)
				}
			}
			continue
		}
		kept = append(kept, a)
	}
	if !found {
		return fmt.Errorf("app %q is not installed", name)
	}
	return writeRegistry(profilesRoot, kept)
}
