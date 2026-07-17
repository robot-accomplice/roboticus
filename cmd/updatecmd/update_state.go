// Code organization: this file is part of package updatecmd, split from
// update.go by responsibility to honor the ~500-line file cap.

package updatecmd

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/pelletier/go-toml/v2"

	"roboticus/cmd/internal/cmdutil"
)

// roboticusHome is the directory of the EFFECTIVE config (--config,
// ROBOTICUS_CONFIG and --profile honored), never a hardcoded ~/.roboticus:
// update artifacts (update_state.json, providers.toml, skills/,
// product-knowledge/) must land beside the config that selected the instance
// being updated, or `roboticus update --config ~/.roboticus-dev` reads and
// writes another instance's state — the exact hazard core.ConfigDir's doc
// comment records as having once written dev secrets into prod.
//
// The Abs variant, deliberately: EffectiveConfigPath returns the path AS TYPED,
// so `--config roboticus.toml` would otherwise resolve home to "." and scatter
// artifacts into whatever the process CWD happens to be.
func roboticusHome() string {
	abs, err := cmdutil.EffectiveConfigPathAbs()
	if err != nil {
		return filepath.Dir(cmdutil.EffectiveConfigPath())
	}
	return filepath.Dir(abs)
}

func nowRFC3339() string {
	return time.Now().UTC().Format(time.RFC3339)
}

func updateStatePath() string {
	return filepath.Join(roboticusHome(), "update_state.json")
}

func legacyUpdateStatePath() string {
	return filepath.Join(roboticusHome(), "update-state.json")
}

func loadUpdateState() (updateState, error) {
	path := updateStatePath()
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			legacyData, legacyErr := os.ReadFile(legacyUpdateStatePath())
			if legacyErr != nil {
				if os.IsNotExist(legacyErr) {
					return updateState{}, nil
				}
				return updateState{}, legacyErr
			}
			data = legacyData
		} else {
			return updateState{}, err
		}
	}
	var state updateState
	if err := json.Unmarshal(data, &state); err != nil {
		return updateState{}, err
	}
	return state, nil
}

func saveUpdateState(state updateState) error {
	path := updateStatePath()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o600)
}

func fileSHA256(path string) (string, string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", "", err
	}
	info, err := os.Stat(path)
	if err != nil {
		return "", "", err
	}
	return BytesSHA256(data), info.ModTime().UTC().Format(time.RFC3339), nil
}

func skillHashes(dir string) (map[string]string, string, error) {
	hashes := map[string]string{}
	var latest time.Time
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if info.ModTime().After(latest) {
			latest = info.ModTime()
		}
		hashes[filepath.ToSlash(rel)] = BytesSHA256(data)
		return nil
	})
	if err != nil {
		return nil, "", err
	}
	if len(hashes) == 0 {
		return hashes, "", nil
	}
	return hashes, latest.UTC().Format(time.RFC3339), nil
}

func needsProviderStateRepair(rec *contentRecord) bool {
	return rec == nil || strings.TrimSpace(rec.Version) == "" || strings.TrimSpace(rec.SHA256) == "" || strings.TrimSpace(rec.InstalledAt) == ""
}

func needsSkillsStateRepair(rec *skillsRecord) bool {
	return rec == nil || strings.TrimSpace(rec.Version) == "" || strings.TrimSpace(rec.InstalledAt) == "" || len(rec.Files) == 0
}

func reconcileUpdateState(configPath, currentVersion string) (updateState, bool, error) {
	state, err := loadUpdateState()
	if err != nil {
		return updateState{}, false, err
	}
	changed := false

	if state.BinaryVersion == "" && strings.TrimSpace(currentVersion) != "" {
		state.BinaryVersion = normalizeVersion(currentVersion)
		changed = true
	}
	if state.RegistryURL == "" {
		state.RegistryURL = ResolveRegistryURL(configPath)
		changed = true
	}

	if needsProviderStateRepair(state.InstalledContent.Providers) {
		providersPath := providersLocalPath(configPath)
		if _, err := os.Stat(providersPath); err == nil {
			hash, installedAt, err := fileSHA256(providersPath)
			if err != nil {
				return updateState{}, false, err
			}
			state.InstalledContent.Providers = &contentRecord{
				Version:     "unknown",
				SHA256:      hash,
				InstalledAt: installedAt,
			}
			changed = true
		}
	}

	if needsSkillsStateRepair(state.InstalledContent.Skills) {
		skillsDir := skillsLocalDir(configPath)
		if info, err := os.Stat(skillsDir); err == nil && info.IsDir() {
			hashes, installedAt, err := skillHashes(skillsDir)
			if err != nil {
				return updateState{}, false, err
			}
			if len(hashes) > 0 {
				state.InstalledContent.Skills = &skillsRecord{
					Version:     "unknown",
					Files:       hashes,
					InstalledAt: installedAt,
				}
				changed = true
			}
		}
	}

	if !changed {
		return state, false, nil
	}
	if state.LastCheck == "" {
		state.LastCheck = nowRFC3339()
	}
	return state, true, saveUpdateState(state)
}

func loadRawUpdateConfig(path string) (rawUpdateConfig, error) {
	var cfg rawUpdateConfig
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return cfg, nil
		}
		return cfg, err
	}
	if err := toml.Unmarshal(data, &cfg); err != nil {
		return rawUpdateConfig{}, err
	}
	return cfg, nil
}
