// Package appstate installs roboticus "app" packages (from the kopos-apps
// collection) by materializing each into an isolated profile: its own config,
// database, workspace/persona, skills, and subagents. An app is a complete agent
// configuration package; installing one is creating a switchable profile, not an
// additive install into the running instance.
package appstate

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/pelletier/go-toml/v2"

	"roboticus/internal/configstate"
)

// Manifest is the parsed manifest.toml of an app package.
type Manifest struct {
	Package      Package                      `toml:"package"`
	Profile      Profile                      `toml:"profile"`
	Requirements Requirements                 `toml:"requirements"`
	Tested       []TestResult                 `toml:"tested"`
	Settings     []configstate.AppSettingDecl `toml:"settings"`
}

// AppKind classifies an installable app package (KOP-299).
// A persona defines an agent's exclusive operating role; an app runs under
// the active persona's rules, budgets, channels, and memory scope.
type AppKind string

const (
	AppKindApp     AppKind = "app"
	AppKindPersona AppKind = "persona"
)

// Package holds the app identity/metadata.
type Package struct {
	Name        string  `toml:"name"`
	Kind        AppKind `toml:"kind"`
	Version     string  `toml:"version"`
	Description string  `toml:"description"`
	Author      string  `toml:"author"`
	License     string  `toml:"license"`
	MinVersion  string  `toml:"min_kopos_version"`
	Homepage    string  `toml:"homepage"`
	Repository  string  `toml:"repository"`
}

// EffectiveKind returns the package kind, defaulting to AppKindApp when omitted.
func (p Package) EffectiveKind() AppKind {
	if strings.TrimSpace(string(p.Kind)) == "" {
		return AppKindApp
	}
	return p.Kind
}

// EffectiveKind returns the manifest's normalized app kind.
func (m *Manifest) EffectiveKind() AppKind {
	if m == nil {
		return AppKindApp
	}
	return m.Package.EffectiveKind()
}

// Profile holds the agent identity the app installs.
type Profile struct {
	AgentName    string `toml:"agent_name"`
	AgentID      string `toml:"agent_id"`
	DefaultTheme string `toml:"default_theme"`
	// ToolScope is the persona's tool scope (KOP-419). Absent = nil = every tool, as
	// before. When set, the persona's catalog band and pinned surface hold only these
	// tools, ordered by the static Tier. It narrows the model surface, not the registry.
	ToolScope []ScopedTool `toml:"tool_scope"`
}

// Requirements holds the model/feature requirements declared by the app.
type Requirements struct {
	MinModelParams    string `toml:"min_model_params"`
	RecommendedModel  string `toml:"recommended_model"`
	EmbeddingModel    string `toml:"embedding_model"`
	DelegationEnabled bool   `toml:"delegation_enabled"`
}

// TestResult is one row of the app's [[tested]] compatibility matrix: a model
// and hardware pair with the app-defined metrics measured on it.
type TestResult struct {
	Model    string       `toml:"model"`
	Hardware string       `toml:"hardware"`
	Metrics  []TestMetric `toml:"metrics"`
	Notes    string       `toml:"notes"`
}

// TestMetric is one named measurement. The app chooses the name and unit; the
// engine does not interpret them.
type TestMetric struct {
	Name  string  `toml:"name"`
	Value float64 `toml:"value"`
	Unit  string  `toml:"unit"`
}

// ReadManifest reads and parses an app manifest.toml.
func ReadManifest(path string) (*Manifest, error) {
	data, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		return nil, fmt.Errorf("read manifest: %w", err)
	}
	return parseManifest(data)
}

func readManifestFromRoot(root *os.Root, name string) (*Manifest, error) {
	data, err := root.ReadFile(name)
	if err != nil {
		return nil, fmt.Errorf("read manifest: %w", err)
	}
	return parseManifest(data)
}

func parseManifest(data []byte) (*Manifest, error) {
	// Strict decode: an unknown key (a removed key such as min_version, or a
	// typo) refuses the manifest instead of being dropped without a signal.
	var m Manifest
	dec := toml.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&m); err != nil {
		var strict *toml.StrictMissingError
		if errors.As(err, &strict) {
			return nil, fmt.Errorf("parse manifest: unknown keys:\n%s", strict.String())
		}
		return nil, fmt.Errorf("parse manifest: %w", err)
	}
	if err := validatePackageName(m.Package.Name); err != nil {
		return nil, err
	}
	if err := validateAppKind(m.Package.Kind); err != nil {
		return nil, fmt.Errorf("manifest: %w", err)
	}
	if m.Package.Kind == "" {
		m.Package.Kind = AppKindApp
	}
	if err := configstate.ValidateAppSettingDecls(m.Settings); err != nil {
		return nil, fmt.Errorf("manifest: %w", err)
	}
	if err := validateToolScope(m.Profile.ToolScope); err != nil {
		return nil, fmt.Errorf("manifest: %w", err)
	}
	return &m, nil
}

// validatePackageName rejects app names that could escape the profiles directory.
// package.name is attacker-controlled (read from an untrusted manifest inside a
// fetched archive) and is used as a profile directory component, so it must be a
// single safe path segment: no separators, not "."/"..", no leading dot.
func validatePackageName(name string) error {
	if name == "" || name == "." || name == ".." {
		return fmt.Errorf("invalid package.name %q", name)
	}
	if strings.ContainsAny(name, `/\`) || strings.HasPrefix(name, ".") {
		return fmt.Errorf("package.name must be a single path segment without separators or a leading dot: %q", name)
	}
	return nil
}

func validateAppKind(kind AppKind) error {
	switch kind {
	case "", AppKindApp, AppKindPersona:
		return nil
	default:
		return fmt.Errorf("invalid package.kind %q (expected %q or %q)", kind, AppKindApp, AppKindPersona)
	}
}

// subagentFile is the parsed shape of a subagents/*.toml in an app package.
type subagentFile struct {
	Subagent struct {
		Name        string   `toml:"name"`
		DisplayName string   `toml:"display_name"`
		Role        string   `toml:"role"`
		Model       string   `toml:"model"`
		Description string   `toml:"description"`
		Skills      []string `toml:"skills"`
		// AllowedTools is the tool-name allow-list (KOP-325). Absent = nil = unset = every tool
		// (today's behaviour); `allowed_tools = []` = set and empty = no tool.
		AllowedTools []string `toml:"allowed_tools"`
	} `toml:"subagent"`
}
