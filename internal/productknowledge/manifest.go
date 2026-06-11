package productknowledge

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

type Manifest struct {
	SchemaVersion      string       `json:"schema_version"`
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
	var manifest Manifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		return Manifest{}, err
	}
	return manifest, nil
}

func ValidateManifest(repoRoot string, manifest Manifest) error {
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
		} else if _, err := os.Stat(filepath.Join(repoRoot, source.Path)); err != nil {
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
		for _, path := range derivation.Paths {
			if _, err := os.Stat(filepath.Join(repoRoot, path)); err != nil {
				errs = append(errs, fmt.Errorf("derivation %q path %q: %w", derivation.ID, path, err))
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
