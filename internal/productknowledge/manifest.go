package productknowledge

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

type Manifest struct {
	SchemaVersion      string       `json:"schema_version"`
	PackVersion        string       `json:"pack_version,omitempty"`
	Release            string       `json:"release"`
	Authority          string       `json:"authority"`
	Rules              []string     `json:"rules"`
	Sources            []Source     `json:"sources"`
	Derivations        []Derivation `json:"derivations"`
	RequiredCategories []string     `json:"required_categories"`
}

type Source struct {
	ID         string   `json:"id"`
	Path       string   `json:"path"`
	Audience   string   `json:"audience"`
	Surfaces   []string `json:"surfaces"`
	Categories []string `json:"categories"`
}

type Derivation struct {
	ID         string   `json:"id"`
	Kind       string   `json:"kind"`
	Command    []string `json:"command,omitempty"`
	Paths      []string `json:"paths,omitempty"`
	Categories []string `json:"categories"`
}

func LoadManifest(path string) (Manifest, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Manifest{}, err
	}
	return unmarshalManifest(data)
}

// LoadManifestFS loads the manifest from an fs.FS (an embedded pack or os.DirFS(root)).
func LoadManifestFS(fsys fs.FS) (Manifest, error) {
	data, err := fs.ReadFile(fsys, ManifestRelativePath)
	if err != nil {
		return Manifest{}, err
	}
	return unmarshalManifest(data)
}

func unmarshalManifest(data []byte) (Manifest, error) {
	var manifest Manifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		return Manifest{}, err
	}
	return manifest, nil
}

// ValidateManifest is the BUILD-TIME integrity check: it requires every source path AND every
// derivation source_scan path (code dirs like internal/core) to exist under repoRoot. Used by
// the pack tests against the repo checkout, where all of those exist.
func ValidateManifest(repoRoot string, manifest Manifest) error {
	stat := func(p string) error { _, err := os.Stat(filepath.Join(repoRoot, p)); return err }
	return validateManifest(manifest, stat, stat, true)
}

// validateManifestForServe is the ANSWER-TIME check: sources must be readable from fsys, but
// derivation source_scan paths are build-time provenance (never read to answer a question) and
// are NOT required. This lets the pack load from the embedded FS or a real install that ships
// only the docs, not the code dirs.
func validateManifestForServe(fsys fs.FS, manifest Manifest) error {
	statSource := func(p string) error { _, err := fs.Stat(fsys, p); return err }
	return validateManifest(manifest, statSource, nil, false)
}

// validateManifest is the shared core. statSource checks source paths; statDerivation checks
// derivation paths when checkDerivationPaths is true (statDerivation may be nil otherwise).
func validateManifest(manifest Manifest, statSource func(string) error, statDerivation func(string) error, checkDerivationPaths bool) error {
	var errs []error
	if manifest.SchemaVersion == "" {
		errs = append(errs, errors.New("schema_version is required"))
	}
	if manifest.Authority != "source_backed" {
		errs = append(errs, fmt.Errorf("authority must be source_backed, got %q", manifest.Authority))
	}
	if !contains(manifest.Rules, "do_not_store_derivable_content") {
		errs = append(errs, errors.New("rules must include do_not_store_derivable_content"))
	}
	if !contains(manifest.Rules, "cli_inventory_derives_from_help") {
		errs = append(errs, errors.New("rules must include cli_inventory_derives_from_help"))
	}

	sourceIDs := map[string]bool{}
	categoryCoverage := map[string]bool{}
	for _, source := range manifest.Sources {
		if source.ID == "" {
			errs = append(errs, errors.New("source id is required"))
			continue
		}
		if sourceIDs[source.ID] {
			errs = append(errs, fmt.Errorf("duplicate source id %q", source.ID))
		}
		sourceIDs[source.ID] = true
		if source.Path == "" {
			errs = append(errs, fmt.Errorf("source %q path is required", source.ID))
		} else if err := statSource(source.Path); err != nil {
			errs = append(errs, fmt.Errorf("source %q path %q: %w", source.ID, source.Path, err))
		}
		if len(source.Categories) == 0 {
			errs = append(errs, fmt.Errorf("source %q must declare categories", source.ID))
		}
		for _, category := range source.Categories {
			categoryCoverage[category] = true
		}
	}

	derivationIDs := map[string]bool{}
	for _, derivation := range manifest.Derivations {
		if derivation.ID == "" {
			errs = append(errs, errors.New("derivation id is required"))
			continue
		}
		if derivationIDs[derivation.ID] {
			errs = append(errs, fmt.Errorf("duplicate derivation id %q", derivation.ID))
		}
		derivationIDs[derivation.ID] = true
		if derivation.Kind == "" {
			errs = append(errs, fmt.Errorf("derivation %q kind is required", derivation.ID))
		}
		if len(derivation.Command) == 0 && len(derivation.Paths) == 0 {
			errs = append(errs, fmt.Errorf("derivation %q must declare command or paths", derivation.ID))
		}
		if checkDerivationPaths {
			for _, path := range derivation.Paths {
				if err := statDerivation(path); err != nil {
					errs = append(errs, fmt.Errorf("derivation %q path %q: %w", derivation.ID, path, err))
				}
			}
		}
		for _, category := range derivation.Categories {
			categoryCoverage[category] = true
		}
	}

	for _, category := range manifest.RequiredCategories {
		if !categoryCoverage[category] {
			errs = append(errs, fmt.Errorf("required category %q has no source or derivation coverage", category))
		}
	}

	if !hasCLIHelpDerivation(manifest.Derivations) {
		errs = append(errs, errors.New("manifest must derive CLI inventory from roboticus --help"))
	}
	return errors.Join(errs...)
}

func hasCLIHelpDerivation(derivations []Derivation) bool {
	for _, derivation := range derivations {
		if derivation.Kind != "cli_help" {
			continue
		}
		if len(derivation.Command) == 2 && derivation.Command[0] == "roboticus" && derivation.Command[1] == "--help" {
			return true
		}
	}
	return false
}

func contains(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}
