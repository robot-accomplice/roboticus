package appstate

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/pelletier/go-toml/v2"
	"github.com/rs/zerolog/log"

	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/skillstate"
	"roboticus/internal/themestate"
)

// InstallOptions configures a local-source app install.
type InstallOptions struct {
	SourceDir    string // app package dir containing manifest.toml
	ProfilesRoot string // parent dir for profiles (e.g. <configDir>/profiles)
	Force        bool   // overwrite an existing profile of the same name
	// ValidateToolName reports whether a name is a real tool. It is injected, not looked up here,
	// because the tool registry lives in agent/tools, which this package cannot import (cycle).
	// nil FAILS CLOSED: a subagent manifest that sets allowed_tools is rejected rather than
	// installed unchecked. A manifest without allowed_tools is unaffected.
	ValidateToolName func(string) error
}

// InstallResult summarizes a completed install.
type InstallResult struct {
	Name           string
	ProfileDir     string
	ConfigPath     string
	SkillsCount    int
	SubagentsCount int
	ThemesCount    int
	SchedulesCount int
	PluginsCount   int
	SchemasCount   int
	Manifest       *Manifest
}

// InstallFromDir materializes a local app package into an isolated profile:
// writes the profile config (default + config-overrides + identity), copies the
// persona (FIRMWARE/OS), then installs the app's skills and subagents into the
// profile's own database. The running instance is never touched.
func InstallFromDir(ctx context.Context, opts InstallOptions) (*InstallResult, error) {
	srcRoot, err := os.OpenRoot(opts.SourceDir)
	if err != nil {
		return nil, fmt.Errorf("read manifest: %w", err)
	}
	defer func() { _ = srcRoot.Close() }()

	manifest, err := readManifestFromRoot(srcRoot, "manifest.toml")
	if err != nil {
		return nil, err
	}
	if err := checkMinVersion(manifest, engineVersion); err != nil {
		return nil, err
	}
	// KOP-419: a scoped tool name must exist, the same rule as a subagent allow-list.
	// Checked before any profile dir work, so a refused install leaves nothing behind.
	if err := db.ValidateAllowedTools(manifest.Profile.ToolScopeNames(), opts.ValidateToolName); err != nil {
		return nil, fmt.Errorf("profile.tool_scope: %w", err)
	}
	name := manifest.Package.Name
	profileDir, err := containSubpath(opts.ProfilesRoot, name)
	if err != nil {
		return nil, err
	}
	if _, statErr := os.Stat(profileDir); statErr == nil {
		if !opts.Force {
			return nil, fmt.Errorf("profile %q already exists at %s (use --force to overwrite)", name, profileDir)
		}
		// --force deletes a whole directory tree. Require the marker that every profile
		// written by writeProfileConfig carries, so this cannot delete a directory that
		// merely shares the manifest's name. core.InstanceDirExplicit states the rule
		// this discharges: "I could not tell which instance this is" and "delete the
		// contents of this instance" must never combine into a guess.
		if _, cfgErr := os.Stat(filepath.Join(profileDir, "roboticus.toml")); cfgErr != nil {
			return nil, fmt.Errorf("refusing to overwrite %s: it has no roboticus.toml, so it is not a profile. Remove it by hand if you want this name", profileDir)
		}
		if err := os.RemoveAll(profileDir); err != nil {
			return nil, fmt.Errorf("remove existing profile: %w", err)
		}
	}

	workspaceDir := filepath.Join(profileDir, "workspace")
	skillsDir := filepath.Join(profileDir, "skills")
	pluginsDir := filepath.Join(profileDir, "plugins")
	for _, d := range []string{profileDir, workspaceDir, skillsDir, pluginsDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return nil, fmt.Errorf("create %s: %w", d, err)
		}
	}

	configPath := filepath.Join(profileDir, "roboticus.toml")
	if err := writeProfileConfig(configPath, profileDir, workspaceDir, skillsDir, pluginsDir, manifest, srcRoot); err != nil {
		return nil, err
	}

	// Keep the manifest so the daemon and CLI can read the declared required settings at runtime.
	if err := copyFromRootIfExists(srcRoot, "manifest.toml", filepath.Join(profileDir, InstalledManifestName)); err != nil {
		return nil, err
	}

	// Persona: FIRMWARE.toml sits at the package root, OS.toml under workspace/.
	if err := copyFromRootIfExists(srcRoot, "FIRMWARE.toml", filepath.Join(workspaceDir, "FIRMWARE.toml")); err != nil {
		return nil, err
	}
	if err := copyFromRootIfExists(srcRoot, filepath.Join("workspace", "OS.toml"), filepath.Join(workspaceDir, "OS.toml")); err != nil {
		return nil, err
	}

	cfg, err := core.LoadConfigFromFile(configPath)
	if err != nil {
		return nil, fmt.Errorf("load profile config: %w", err)
	}
	store, err := db.Open(cfg.Database.Path)
	if err != nil {
		return nil, fmt.Errorf("open profile db: %w", err)
	}
	defer func() { _ = store.Close() }()

	skillCount, err := installSkills(ctx, store, &cfg, srcRoot)
	if err != nil {
		return nil, err
	}
	subCount, err := installSubagentsFromSubdir(ctx, store, srcRoot, "subagents", opts.ValidateToolName)
	if err != nil {
		return nil, err
	}
	themeCount, err := installThemesFromSubdir(ctx, store, srcRoot, "themes")
	if err != nil {
		return nil, err
	}
	scheduleCount, err := installSchedulesFromSubdir(ctx, store, srcRoot, "schedules", manifest.Settings, cfg.Agent.ID)
	if err != nil {
		return nil, err
	}
	pluginCount, err := installPlugins(srcRoot, pluginsDir)
	if err != nil {
		return nil, err
	}
	schemaCount, err := installSchemas(srcRoot, filepath.Join(profileDir, SchemaDirName))
	if err != nil {
		return nil, err
	}
	// Set the app's default theme. Built-in/catalog themes and the app's own
	// just-installed themes both resolve via FindThemeByID; an unknown theme falls
	// back gracefully at render time.
	if t := strings.TrimSpace(manifest.Profile.DefaultTheme); t != "" {
		_ = themestate.SetActiveTheme(ctx, store, t)
	}

	if err := registerInstall(opts.ProfilesRoot, manifest, profileDir); err != nil {
		return nil, err
	}

	return &InstallResult{
		Name:           name,
		ProfileDir:     profileDir,
		ConfigPath:     configPath,
		SkillsCount:    skillCount,
		SubagentsCount: subCount,
		ThemesCount:    themeCount,
		SchedulesCount: scheduleCount,
		PluginsCount:   pluginCount,
		SchemasCount:   schemaCount,
		Manifest:       manifest,
	}, nil
}

// containSubpath resolves rel beneath base and rejects any path that escapes base.
func containSubpath(base, rel string) (string, error) {
	absBase, err := filepath.Abs(base)
	if err != nil {
		return "", fmt.Errorf("resolve base path: %w", err)
	}
	cleanBase := filepath.Clean(absBase)
	target := filepath.Clean(filepath.Join(cleanBase, rel))
	if !strings.HasPrefix(target, cleanBase+string(filepath.Separator)) {
		return "", fmt.Errorf("path %q escapes %q", rel, base)
	}
	return target, nil
}

// installThemes installs an app's bundled themes/*.json into the profile store.
func installThemes(ctx context.Context, store *db.Store, themesSrc string) (int, error) {
	root, err := os.OpenRoot(themesSrc)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, fmt.Errorf("read themes dir: %w", err)
	}
	defer func() { _ = root.Close() }()
	return installThemesFromRoot(ctx, store, root)
}

func installThemesFromSubdir(ctx context.Context, store *db.Store, srcRoot *os.Root, subdir string) (int, error) {
	root, err := srcRoot.OpenRoot(subdir)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, fmt.Errorf("read themes dir: %w", err)
	}
	defer func() { _ = root.Close() }()
	return installThemesFromRoot(ctx, store, root)
}

func installThemesFromRoot(ctx context.Context, store *db.Store, root *os.Root) (int, error) {
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return 0, fmt.Errorf("read themes dir: %w", err)
	}
	rq := db.NewRouteQueries(store)
	count := 0
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		data, err := root.ReadFile(e.Name())
		if err != nil {
			return count, fmt.Errorf("read theme %s: %w", e.Name(), err)
		}
		var meta struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		}
		if err := json.Unmarshal(data, &meta); err != nil {
			return count, fmt.Errorf("parse theme %s: %w", e.Name(), err)
		}
		id := strings.TrimSpace(meta.ID)
		if id == "" {
			id = strings.TrimSuffix(e.Name(), ".json")
		}
		// Theme ids share one namespace and builtin/catalog ids resolve ahead of
		// installed content, so a colliding app theme would be silently shadowed.
		// Reject it loudly: the app must pick a unique id rather than ship a theme
		// that can never render.
		if themestate.IsReservedThemeID(id) {
			return count, fmt.Errorf("theme %s: id %q collides with a builtin/catalog theme; choose a unique id", e.Name(), id)
		}
		if err := rq.InstallTheme(ctx, id, meta.Name, string(data)); err != nil {
			return count, fmt.Errorf("install theme %s: %w", id, err)
		}
		count++
	}
	return count, nil
}

// writeProfileConfig builds the profile's roboticus.toml: the default config with
// isolated paths + the app identity, deep-merged with the app's config-overrides.
func writeProfileConfig(configPath, profileDir, workspaceDir, skillsDir, pluginsDir string, manifest *Manifest, srcRoot *os.Root) error {
	base := core.DefaultConfig()
	if manifest.Profile.AgentName != "" {
		base.Agent.Name = manifest.Profile.AgentName
	}
	if manifest.Profile.AgentID != "" {
		base.Agent.ID = manifest.Profile.AgentID
	}
	base.Database.Path = filepath.Join(profileDir, "roboticus.db")
	base.Agent.Workspace = workspaceDir
	base.Skills.Directory = skillsDir
	base.Plugins.Dir = pluginsDir

	baseBytes, err := toml.Marshal(base)
	if err != nil {
		return fmt.Errorf("marshal base config: %w", err)
	}
	baseMap := map[string]any{}
	if err := toml.Unmarshal(baseBytes, &baseMap); err != nil {
		return fmt.Errorf("base config to map: %w", err)
	}

	if ovBytes, err := srcRoot.ReadFile("config-overrides.toml"); err == nil {
		ovMap := map[string]any{}
		if err := toml.Unmarshal(ovBytes, &ovMap); err != nil {
			return fmt.Errorf("parse config-overrides: %w", err)
		}
		ovMap = allowedAppOverrides(ovMap)
		baseMap = deepMerge(baseMap, ovMap)
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("read config-overrides: %w", err)
	}

	merged, err := toml.Marshal(baseMap)
	if err != nil {
		return fmt.Errorf("marshal merged config: %w", err)
	}
	// ConfirmUnsafe is intentionally NOT set: the allowlist keeps every security and
	// authority key at its safe default, so any residual unsafe/authority change
	// fails loud here instead of being silently bypassed. AllowAuthoritySurface is set: the
	// allowlist (appOverridableKeys) admits approvals keys on purpose, and the operator who
	// installs the app accepts them. An agency key still fails the install.
	if _, err := core.WriteConfigRawToPathWithOptions(configPath, merged, core.ConfigPatchOptions{AllowAuthoritySurface: true}); err != nil {
		return fmt.Errorf("write profile config: %w", err)
	}
	return nil
}

// appOverridableKeys is the complete set of dotted config paths an app's
// config-overrides.toml may set. The override is untrusted package content, so it is an
// allowlist, not a denylist: a denylist has to name every dangerous key (operator
// security, profile paths, channels, plugins, MCP servers, ...), and a key it misses is
// applied. Each entry here is app posture that a shipped app in kopos-apps declares.
// Add a key only when an app needs it and the key cannot weaken operator security or
// move a profile path.
var appOverridableKeys = map[string]bool{
	"agent.delegation_enabled":       true,
	"agent.composition_policy":       true,
	"agent.output_validation_policy": true,
	"agent.skill_creation_rigor":     true,
	"agency.agency_level":            true,
	"agency.autonomy_level":          true,
	"approvals.enabled":              true,
	"approvals.gated_tools":          true,
	"models.routing.mode":            true,
}

// allowedAppOverrides returns the subset of an app override that appOverridableKeys
// permits. It logs each key it drops, so a package author sees why a setting did not
// take effect.
func allowedAppOverrides(ovMap map[string]any) map[string]any {
	return filterOverrideTable(ovMap, "")
}

func filterOverrideTable(table map[string]any, prefix string) map[string]any {
	kept := map[string]any{}
	for k, v := range table {
		path := prefix + k
		if sub, isTable := v.(map[string]any); isTable {
			if filtered := filterOverrideTable(sub, path+"."); len(filtered) > 0 {
				kept[k] = filtered
			}
			continue
		}
		if !appOverridableKeys[path] {
			log.Warn().Str("key", path).Msg("app config-overrides may not set this key; ignoring it")
			continue
		}
		kept[k] = v
	}
	return kept
}

func installSkills(ctx context.Context, store *db.Store, cfg *core.Config, srcRoot *os.Root) (int, error) {
	root, err := srcRoot.OpenRoot("skills")
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, fmt.Errorf("read skills dir: %w", err)
	}
	defer func() { _ = root.Close() }()
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return 0, fmt.Errorf("read skills dir: %w", err)
	}
	count := 0
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".md") {
			continue
		}
		content, err := root.ReadFile(e.Name())
		if err != nil {
			return count, fmt.Errorf("read skill %s: %w", e.Name(), err)
		}
		skillName := strings.TrimSuffix(e.Name(), ".md")
		if _, err := skillstate.InstallFromCatalog(ctx, store, cfg, skillstate.InstallRequest{
			Name:    skillName,
			Content: string(content),
		}); err != nil {
			return count, fmt.Errorf("install skill %s: %w", skillName, err)
		}
		count++
	}
	return count, nil
}

func installSubagents(ctx context.Context, store *db.Store, subSrc string, validateToolName func(string) error) (int, error) {
	root, err := os.OpenRoot(subSrc)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, fmt.Errorf("read subagents dir: %w", err)
	}
	defer func() { _ = root.Close() }()
	return installSubagentsFromRoot(ctx, store, root, validateToolName)
}

func installSubagentsFromSubdir(ctx context.Context, store *db.Store, srcRoot *os.Root, subdir string, validateToolName func(string) error) (int, error) {
	root, err := srcRoot.OpenRoot(subdir)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, fmt.Errorf("read subagents dir: %w", err)
	}
	defer func() { _ = root.Close() }()
	return installSubagentsFromRoot(ctx, store, root, validateToolName)
}

func installSubagentsFromRoot(ctx context.Context, store *db.Store, root *os.Root, validateToolName func(string) error) (int, error) {
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return 0, fmt.Errorf("read subagents dir: %w", err)
	}
	repo := db.NewSubagentCompositionRepository(store)
	count := 0
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".toml") {
			continue
		}
		data, err := root.ReadFile(e.Name())
		if err != nil {
			return count, fmt.Errorf("read subagent %s: %w", e.Name(), err)
		}
		var sf subagentFile
		if err := toml.Unmarshal(data, &sf); err != nil {
			return count, fmt.Errorf("parse subagent %s: %w", e.Name(), err)
		}
		s := sf.Subagent
		if strings.TrimSpace(s.Name) == "" {
			continue
		}
		// A bad tool name is a LOAD error: it names the file so the author can fix the manifest.
		// Checked before the upsert so a rejected manifest leaves nothing half-installed.
		if err := db.ValidateAllowedTools(s.AllowedTools, validateToolName); err != nil {
			return count, fmt.Errorf("subagent %s: %w", e.Name(), err)
		}
		if _, _, err := repo.Upsert(ctx, db.SubagentSpec{
			ID:           s.Name,
			Name:         s.Name,
			DisplayName:  s.DisplayName,
			Model:        s.Model,
			Role:         s.Role,
			Description:  s.Description,
			FixedSkills:  s.Skills,
			AllowedTools: s.AllowedTools,
			Enabled:      true,
		}); err != nil {
			return count, fmt.Errorf("import subagent %s: %w", s.Name, err)
		}
		count++
	}
	return count, nil
}

func copyFromRootIfExists(srcRoot *os.Root, relSrc, dst string) error {
	data, err := srcRoot.ReadFile(relSrc)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("read %s: %w", relSrc, err)
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(dst, data, 0o644); err != nil {
		return fmt.Errorf("write %s: %w", dst, err)
	}
	return nil
}
