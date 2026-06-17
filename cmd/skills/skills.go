package skills

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"roboticus/cmd/internal/cmdutil"
	"roboticus/cmd/updatecmd"
	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/skillstate"
	"strings"

	"github.com/spf13/cobra"
)

var skillsCmd = &cobra.Command{
	Use:   "skills",
	Short: "Manage agent skills",
}

var skillsListCmd = &cobra.Command{
	Use:   "list",
	Short: "List loaded skills",
	RunE: func(cmd *cobra.Command, args []string) error {
		skills, err := readLocalSkills(commandContext(cmd))
		if err != nil {
			return err
		}
		cmdutil.PrintJSON(map[string]any{"skills": skills})
		return nil
	},
}

var skillsReloadCmd = &cobra.Command{
	Use:   "reload",
	Short: "Reload skills from disk",
	RunE: func(cmd *cobra.Command, args []string) error {
		data, err := reloadLocalSkills(commandContext(cmd))
		if err != nil {
			return err
		}
		cmdutil.PrintJSON(data)
		return nil
	},
}

var skillsCatalogCmd = &cobra.Command{
	Use:   "catalog",
	Short: "Browse skill catalog",
	RunE: func(cmd *cobra.Command, args []string) error {
		skills, err := readLocalSkillCatalog(commandContext(cmd), "")
		if err != nil {
			return err
		}
		cmdutil.PrintJSON(map[string]any{
			"skills":  skills,
			"plugins": []any{},
			"apps":    []any{},
			"themes":  []any{},
		})
		return nil
	},
}

var skillsShowCmd = &cobra.Command{
	Use:   "show <ID>",
	Short: "Show details for a specific skill",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		skill, found, err := readLocalSkill(commandContext(cmd), args[0])
		if err != nil {
			return err
		}
		if !found {
			return fmt.Errorf("skill %q not found", args[0])
		}
		cmdutil.PrintJSON(skill)
		return nil
	},
}

var skillsCatalogListCmd = &cobra.Command{
	Use:   "catalog-list",
	Short: "List available skills in the catalog",
	RunE: func(cmd *cobra.Command, args []string) error {
		query, _ := cmd.Flags().GetString("query")
		skills, err := readLocalSkillCatalog(commandContext(cmd), query)
		if err != nil {
			return err
		}
		cmdutil.PrintJSON(map[string]any{"skills": skills})
		return nil
	},
}

var skillsCatalogInstallCmd = &cobra.Command{
	Use:   "catalog-install <SKILL...>",
	Short: "Install skills from the catalog",
	Args:  cobra.MinimumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		data, err := installLocalCatalogSkills(commandContext(cmd), args)
		if err != nil {
			return err
		}
		cmdutil.PrintJSON(data)
		return nil
	},
}

var skillsCatalogActivateCmd = &cobra.Command{
	Use:   "catalog-activate [SKILL...]",
	Short: "Activate installed catalog skills",
	Args:  cobra.MinimumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		data, err := activateLocalCatalogSkills(commandContext(cmd), args)
		if err != nil {
			return err
		}
		cmdutil.PrintJSON(data)
		return nil
	},
}

func readLocalSkills(ctx context.Context) ([]skillstate.Skill, error) {
	store, closeStore, err := openSkillsStore()
	if err != nil {
		return nil, err
	}
	defer closeStore()
	return skillstate.List(ctx, store)
}

func readLocalSkillCatalog(ctx context.Context, query string) ([]skillstate.Skill, error) {
	store, closeStore, err := openSkillsStore()
	if err != nil {
		return nil, err
	}
	defer closeStore()
	return skillstate.Catalog(ctx, store, query)
}

func readLocalSkill(ctx context.Context, idOrName string) (skillstate.Skill, bool, error) {
	store, closeStore, err := openSkillsStore()
	if err != nil {
		return skillstate.Skill{}, false, err
	}
	defer closeStore()
	return skillstate.Get(ctx, store, idOrName)
}

func reloadLocalSkills(ctx context.Context) (skillstate.ReloadResult, error) {
	store, closeStore, err := openSkillsStore()
	if err != nil {
		return skillstate.ReloadResult{}, err
	}
	defer closeStore()
	if store == nil {
		return skillstate.ReloadResult{}, fmt.Errorf("skills database is not configured")
	}
	cfg, err := cmdutil.LoadConfig()
	if err != nil {
		return skillstate.ReloadResult{}, err
	}
	return skillstate.ReconcileFromDisk(ctx, store, &cfg)
}

func installLocalCatalogSkills(ctx context.Context, names []string) (map[string]any, error) {
	store, closeStore, err := openSkillsStore()
	if err != nil {
		return nil, err
	}
	defer closeStore()
	if store == nil {
		return nil, fmt.Errorf("skills database is not configured")
	}
	cfg, err := cmdutil.LoadConfig()
	if err != nil {
		return nil, err
	}
	skillsDir := core.SkillsDir(&cfg)
	manifest, err := updatecmd.FetchRegistryManifest(ctx, updatecmd.ResolveRegistryURL(cmdutil.EffectiveConfigPath()))
	if err != nil {
		return nil, err
	}
	installer := db.NewInstaller(store, skillsDir)
	installed := make([]map[string]string, 0, len(names))
	for _, requested := range names {
		fileName, expectedHash, ok := resolveSkillCatalogFile(manifest.Packs.Skills.Files, requested)
		if !ok {
			return nil, fmt.Errorf("catalog skill %q not found", requested)
		}
		if !safeCatalogSkillPath(fileName) {
			return nil, fmt.Errorf("unsafe catalog skill path %q", fileName)
		}
		content, err := fetchCatalogSkill(ctx, updatecmd.ResolveRegistryURL(cmdutil.EffectiveConfigPath()), manifest.Packs.Skills.Path, fileName)
		if err != nil {
			return nil, err
		}
		hash := updatecmd.BytesSHA256([]byte(content))
		if expectedHash != "" && !strings.EqualFold(hash, expectedHash) {
			return nil, fmt.Errorf("skill %s checksum mismatch: expected=%s received=%s", fileName, expectedHash, hash)
		}
		name := strings.TrimSuffix(filepath.Base(fileName), filepath.Ext(fileName))
		path, err := installer.Install(ctx, name, content)
		if err != nil {
			return nil, fmt.Errorf("install catalog skill %q: %w", requested, err)
		}
		installed = append(installed, map[string]string{"name": name, "file": fileName, "path": path})
	}
	return map[string]any{
		"source":    "registry_skill_pack",
		"installed": installed,
	}, nil
}

func activateLocalCatalogSkills(ctx context.Context, names []string) (map[string]any, error) {
	store, closeStore, err := openSkillsStore()
	if err != nil {
		return nil, err
	}
	defer closeStore()
	if store == nil {
		return nil, fmt.Errorf("skills database is not configured")
	}
	repo := db.NewSkillsRepository(store)
	activated := make([]string, 0, len(names))
	for _, name := range names {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		if err := repo.SetEnabled(ctx, name, true); err != nil {
			return nil, fmt.Errorf("activate skill %q: %w", name, err)
		}
		activated = append(activated, name)
	}
	return map[string]any{
		"source":    "local_skill_registry",
		"activated": activated,
	}, nil
}

func resolveSkillCatalogFile(files map[string]string, requested string) (string, string, bool) {
	requested = strings.TrimSpace(requested)
	if requested == "" {
		return "", "", false
	}
	candidates := []string{requested}
	if filepath.Ext(requested) == "" {
		for _, ext := range []string{".md", ".toml", ".yaml", ".yml"} {
			candidates = append(candidates, requested+ext)
		}
	}
	for _, candidate := range candidates {
		if hash, ok := files[candidate]; ok {
			return candidate, hash, true
		}
	}
	for file, hash := range files {
		base := strings.TrimSuffix(filepath.Base(file), filepath.Ext(file))
		if strings.EqualFold(base, requested) || strings.EqualFold(file, requested) {
			return file, hash, true
		}
	}
	return "", "", false
}

func safeCatalogSkillPath(name string) bool {
	name = strings.TrimSpace(name)
	return name != "" && !filepath.IsAbs(name) && !strings.HasPrefix(filepath.Clean(name), "..")
}

func fetchCatalogSkill(ctx context.Context, registryURL, packPath, fileName string) (string, error) {
	baseURL := registryURL
	if idx := strings.LastIndex(registryURL, "/"); idx >= 0 {
		baseURL = registryURL[:idx]
	}
	url := baseURL + "/" + strings.TrimPrefix(packPath, "/") + fileName
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	resp, err := updatecmd.UpdateHTTPClient.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("catalog skill download returned %s", resp.Status)
	}
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

func openSkillsStore() (*db.Store, func(), error) {
	cfg, err := cmdutil.LoadConfig()
	if err != nil {
		return nil, func() {}, err
	}
	dbPath := strings.TrimSpace(cfg.Database.Path)
	if dbPath == "" {
		return nil, func() {}, nil
	}
	if _, err := os.Stat(dbPath); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, func() {}, nil
		}
		return nil, func() {}, fmt.Errorf("read skills database: %w", err)
	}
	store, err := db.Open(dbPath)
	if err != nil {
		return nil, func() {}, fmt.Errorf("open skills database: %w", err)
	}
	return store, func() { _ = store.Close() }, nil
}

func commandContext(cmd *cobra.Command) context.Context {
	if cmd != nil {
		if ctx := cmd.Context(); ctx != nil {
			return ctx
		}
	}
	return context.Background()
}

func init() {
	skillsCatalogListCmd.Flags().StringP("query", "q", "", "Filter catalog by query string")
	skillsExportCmd.Flags().StringP("output", "o", "roboticus-skills-export.tar.gz", "Output file path")

	skillsCmd.AddCommand(
		skillsListCmd,
		skillsReloadCmd,
		skillsCatalogCmd,
		skillsShowCmd,
		skillsCatalogListCmd,
		skillsCatalogInstallCmd,
		skillsCatalogActivateCmd,
		skillsImportCmd,
		skillsExportCmd,
	)
}
