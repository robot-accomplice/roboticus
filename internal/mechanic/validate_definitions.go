package mechanic

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"roboticus/internal/agent/skills"
	"roboticus/internal/appstate"
	"roboticus/internal/core"
	"roboticus/internal/plugin"
)

// ValidationIssue is one unsound capability definition surfaced by the mechanic.
// Kind is "skill" | "plugin" | "app". Validation is diagnostic (report-only): a
// broken definition is reported with its reason rather than silently skipped at
// load time, so a hand-run mechanic tells the operator exactly what is wrong.
type ValidationIssue struct {
	Kind   string `json:"kind"`
	Name   string `json:"name"`
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

// ValidateDefinitions walks every skill, plugin, and app definition and validates
// soundness using each subsystem's OWN validator (no divergent re-implementation):
// skills via skills.Validate (loader parse + required fields), plugins via
// plugin.ValidateManifest, apps via appstate.ReadManifest. It returns one issue
// per unsound definition. A nil error with an empty slice means everything is
// sound. Filesystem absence (no skills/plugins/apps yet) is not an error.
func ValidateDefinitions(cfg *core.Config) ([]ValidationIssue, error) {
	if cfg == nil {
		return nil, nil
	}
	var all []ValidationIssue
	for _, step := range []func(*core.Config) ([]ValidationIssue, error){
		validateSkillDefinitions, validatePluginDefinitions, validateAppDefinitions,
	} {
		issues, err := step(cfg)
		if err != nil {
			return nil, err
		}
		all = append(all, issues...)
	}
	return all, nil
}

// validateSkillDefinitions validates every skill definition under the resolved
// skills directory. Loose files (*.md/*.toml/*.yaml) and structured skill
// subdirectories (expecting SKILL.md) are both checked. The loader silently
// skips invalid skills, so this is the only place a broken skill surfaces.
func validateSkillDefinitions(cfg *core.Config) ([]ValidationIssue, error) {
	dir := core.SkillsDir(cfg)
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("validate skills: read %q: %w", dir, err)
	}
	var issues []ValidationIssue
	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		var path string
		if e.IsDir() {
			if path = firstExistingFile(filepath.Join(dir, name, "SKILL.md"), filepath.Join(dir, name, "skill.md")); path == "" {
				issues = append(issues, ValidationIssue{Kind: "skill", Name: name, Path: filepath.Join(dir, name), Reason: "skill directory has no SKILL.md"})
				continue
			}
		} else {
			switch strings.ToLower(filepath.Ext(name)) {
			case ".md", ".toml", ".yaml", ".yml":
				path = filepath.Join(dir, name)
			default:
				continue
			}
		}
		if err := skills.Validate(path); err != nil {
			issues = append(issues, ValidationIssue{Kind: "skill", Name: name, Path: path, Reason: err.Error()})
		}
	}
	return issues, nil
}

// validatePluginDefinitions validates each installed plugin's manifest, surfacing
// WHY a plugin is unsound (vs the reconciler, which only notes it didn't load).
func validatePluginDefinitions(cfg *core.Config) ([]ValidationIssue, error) {
	dir := strings.TrimSpace(cfg.Plugins.Dir)
	if dir == "" {
		return nil, nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("validate plugins: read %q: %w", dir, err)
	}
	var issues []ValidationIssue
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		name := e.Name()
		if name == pluginQuarantineSubdir || strings.HasPrefix(name, ".") {
			continue
		}
		pdir := filepath.Join(dir, name)
		m, err := plugin.LoadManifestDir(pdir)
		if err != nil {
			issues = append(issues, ValidationIssue{Kind: "plugin", Name: name, Path: pdir, Reason: err.Error()})
			continue
		}
		if err := plugin.ValidateManifest(m); err != nil {
			issues = append(issues, ValidationIssue{Kind: "plugin", Name: name, Path: pdir, Reason: err.Error()})
		}
	}
	return issues, nil
}

// validateAppDefinitions validates the manifest of every installed app recorded
// in the apps registry.
func validateAppDefinitions(cfg *core.Config) ([]ValidationIssue, error) {
	profilesRoot := filepath.Join(core.InstanceDir(cfg), "profiles")
	apps, err := appstate.ReadRegistry(profilesRoot)
	if err != nil {
		return nil, fmt.Errorf("validate apps: read registry: %w", err)
	}
	var issues []ValidationIssue
	for _, a := range apps {
		mpath := filepath.Join(a.ProfileDir, "manifest.toml")
		if _, err := appstate.ReadManifest(mpath); err != nil {
			issues = append(issues, ValidationIssue{Kind: "app", Name: a.Name, Path: mpath, Reason: err.Error()})
		}
	}
	return issues, nil
}

func firstExistingFile(paths ...string) string {
	for _, p := range paths {
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			return p
		}
	}
	return ""
}

// RemediateUnsoundDefinition fixes an unsound skill/plugin definition by either
// quarantining it (reversible: moved under <instance>/quarantine/<kind>, a location
// no loader or validator scans) or deleting it. Quarantine is the safe default per
// the mechanic safety model; delete is offered for definitively-unwanted definitions.
// Apps are registry-managed and not file-quarantinable here.
func RemediateUnsoundDefinition(cfg *core.Config, issue ValidationIssue, del bool) (action string, reversal string, err error) {
	if issue.Kind == "app" {
		return "", "", fmt.Errorf("app %q is registry-managed; use `roboticus apps uninstall %s`", issue.Name, issue.Name)
	}
	unit := issue.Path
	if b := strings.ToLower(filepath.Base(unit)); b == "skill.md" || b == "manifest.toml" || b == "manifest.yaml" || b == "manifest.yml" || b == "plugin.toml" || b == "plugin.yaml" || b == "plugin.yml" {
		unit = filepath.Dir(unit) // structured skill / plugin: the whole definition dir
	}
	if del {
		if err := os.RemoveAll(unit); err != nil {
			return "", "", fmt.Errorf("delete %s: %w", unit, err)
		}
		return fmt.Sprintf("%s %s: deleted (%s)", issue.Kind, issue.Name, unit), "", nil
	}
	qroot := filepath.Join(core.InstanceDir(cfg), "quarantine", issue.Kind)
	if err := os.MkdirAll(qroot, 0o700); err != nil {
		return "", "", fmt.Errorf("create quarantine %s: %w", qroot, err)
	}
	dst := filepath.Join(qroot, filepath.Base(unit))
	if err := os.Rename(unit, dst); err != nil {
		return "", "", fmt.Errorf("quarantine %s: %w", unit, err)
	}
	return fmt.Sprintf("%s %s: quarantined", issue.Kind, issue.Name), "restore from " + dst, nil
}
