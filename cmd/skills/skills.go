package skills

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"encoding/json"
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

	"github.com/rs/zerolog"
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

var skillsImportCmd = &cobra.Command{
	Use:   "import <SOURCE>",
	Short: "Import skills from a file, directory, or .tar.gz archive",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		source := args[0]
		info, err := os.Stat(source)
		if err != nil {
			return fmt.Errorf("cannot access %q: %w", source, err)
		}

		var files []struct {
			name    string
			content []byte
		}

		if info.IsDir() {
			// Import all skill files from a directory.
			entries, err := os.ReadDir(source)
			if err != nil {
				return fmt.Errorf("failed to read directory %q: %w", source, err)
			}
			for _, e := range entries {
				if e.IsDir() {
					continue
				}
				ext := strings.ToLower(filepath.Ext(e.Name()))
				if ext != ".md" && ext != ".toml" && ext != ".yaml" && ext != ".yml" {
					continue
				}
				raw, readErr := os.ReadFile(filepath.Join(source, e.Name()))
				if readErr != nil {
					fmt.Fprintf(os.Stderr, "  warning: skipping %q: %v\n", e.Name(), readErr)
					continue
				}
				files = append(files, struct {
					name    string
					content []byte
				}{e.Name(), raw})
			}
		} else if strings.HasSuffix(source, ".tar.gz") || strings.HasSuffix(source, ".tgz") {
			// Extract and import from tar.gz archive.
			f, openErr := os.Open(source)
			if openErr != nil {
				return fmt.Errorf("failed to open %q: %w", source, openErr)
			}
			defer func() { _ = f.Close() }()

			gr, gzErr := gzip.NewReader(f)
			if gzErr != nil {
				return fmt.Errorf("failed to decompress %q: %w", source, gzErr)
			}
			defer func() { _ = gr.Close() }()

			tr := tar.NewReader(gr)
			for {
				hdr, tarErr := tr.Next()
				if tarErr == io.EOF {
					break
				}
				if tarErr != nil {
					return fmt.Errorf("failed to read archive: %w", tarErr)
				}
				if hdr.Typeflag != tar.TypeReg {
					continue
				}
				ext := strings.ToLower(filepath.Ext(hdr.Name))
				if ext != ".md" && ext != ".toml" && ext != ".yaml" && ext != ".yml" {
					continue
				}
				raw, readErr := io.ReadAll(tr)
				if readErr != nil {
					fmt.Fprintf(os.Stderr, "  warning: skipping %q: %v\n", hdr.Name, readErr)
					continue
				}
				files = append(files, struct {
					name    string
					content []byte
				}{filepath.Base(hdr.Name), raw})
			}
		} else {
			// Single file import.
			raw, readErr := os.ReadFile(source)
			if readErr != nil {
				return fmt.Errorf("failed to read skill file %q: %w", source, readErr)
			}
			files = append(files, struct {
				name    string
				content []byte
			}{filepath.Base(source), raw})
		}

		if len(files) == 0 {
			return fmt.Errorf("no skill files found in %q", source)
		}

		imported := 0
		store, closeStore, err := openSkillsStore()
		if err != nil {
			return err
		}
		defer closeStore()
		if store == nil {
			return fmt.Errorf("skills database is not configured")
		}
		cfg, err := cmdutil.LoadConfig()
		if err != nil {
			return err
		}
		skillsDir := strings.TrimSpace(cfg.Skills.Directory)
		if skillsDir == "" {
			skillsDir = filepath.Join(core.ConfigDir(), "skills")
		}
		installer := db.NewInstaller(store, skillsDir)
		for _, sf := range files {
			name := strings.TrimSuffix(sf.name, filepath.Ext(sf.name))
			if _, installErr := installer.Install(commandContext(cmd), name, string(sf.content)); installErr != nil {
				fmt.Fprintf(os.Stderr, "  failed to import %q: %v\n", sf.name, installErr)
				continue
			}
			fmt.Printf("  imported %q\n", sf.name)
			imported++
		}

		fmt.Printf("Imported %d skill(s) from %s\n", imported, source)
		return nil
	},
}

var skillsExportCmd = &cobra.Command{
	Use:   "export [IDS...]",
	Short: "Export skills to a .tar.gz archive",
	RunE: func(cmd *cobra.Command, args []string) error {
		output, _ := cmd.Flags().GetString("output")

		// Collect skill data.
		var skills []skillstate.Skill
		if len(args) == 0 {
			data, err := readLocalSkills(commandContext(cmd))
			if err != nil {
				return err
			}
			skills = data
		} else {
			for _, id := range args {
				data, found, err := readLocalSkill(commandContext(cmd), id)
				if err != nil {
					fmt.Fprintf(os.Stderr, "  warning: failed to export %q: %v\n", id, err)
					continue
				}
				if !found {
					fmt.Fprintf(os.Stderr, "  warning: failed to export %q: skill not found\n", id)
					continue
				}
				skills = append(skills, data)
			}
		}

		if len(skills) == 0 {
			return fmt.Errorf("no skills to export")
		}

		f, err := os.Create(output)
		if err != nil {
			return fmt.Errorf("failed to create %q: %w", output, err)
		}
		defer func() { _ = f.Close() }()

		gw := gzip.NewWriter(f)
		defer func() { _ = gw.Close() }()
		tw := tar.NewWriter(gw)
		defer func() { _ = tw.Close() }()

		for i, skill := range skills {
			// Determine filename from skill data.
			name := fmt.Sprintf("skill-%d.json", i)
			if skill.ID != "" {
				name = skill.ID + ".json"
			} else if skill.Name != "" {
				name = skill.Name + ".json"
			}

			b, marshalErr := json.MarshalIndent(skill, "", "  ")
			if marshalErr != nil {
				fmt.Fprintf(os.Stderr, "  warning: failed to marshal skill %d: %v\n", i, marshalErr)
				continue
			}

			hdr := &tar.Header{
				Name: name,
				Mode: 0o644,
				Size: int64(len(b)),
			}
			if err := tw.WriteHeader(hdr); err != nil {
				return fmt.Errorf("failed to write tar header: %w", err)
			}
			if _, err := tw.Write(b); err != nil {
				return fmt.Errorf("failed to write tar entry: %w", err)
			}
		}

		fmt.Printf("Exported %d skill(s) to %s\n", len(skills), output)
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
	skillsDir := strings.TrimSpace(cfg.Skills.Directory)
	if skillsDir == "" {
		skillsDir = filepath.Join(core.ConfigDir(), "skills")
	}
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
	restoreLogLevel := suppressSkillsInfoLogs()
	store, err := db.Open(dbPath)
	restoreLogLevel()
	if err != nil {
		return nil, func() {}, fmt.Errorf("open skills database: %w", err)
	}
	return store, func() { _ = store.Close() }, nil
}

func suppressSkillsInfoLogs() func() {
	previous := zerolog.GlobalLevel()
	if previous <= zerolog.InfoLevel {
		zerolog.SetGlobalLevel(zerolog.WarnLevel)
		return func() { zerolog.SetGlobalLevel(previous) }
	}
	return func() {}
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
