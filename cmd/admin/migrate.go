package admin

import (
	"encoding/json"
	"fmt"
	"io"
	"roboticus/cmd/internal/cmdutil"
	"os"
	"path/filepath"
	"strings"

	"github.com/rs/zerolog/log"
	"github.com/spf13/cobra"

	"roboticus/internal/core"
)

var migrateCmd = &cobra.Command{
	Use:   "migrate",
	Short: "Run migrations and data import/export",
}

var (
	migrateAreas         []string
	migrateYes           bool
	migrateNoSafetyCheck bool
)

var migrateDBCmd = &cobra.Command{
	Use:   "db",
	Short: "Run database schema migrations",
	RunE:  runMigrate,
}

func runMigrate(cmd *cobra.Command, args []string) error {
	cfg, err := cmdutil.LoadConfig()
	if err != nil {
		return err
	}

	// Opening runs migrations as a side effect; the store is not otherwise used.
	_, closeStore, err := cmdutil.OpenRuntimeStore(&cfg)
	if err != nil {
		return err
	}
	defer closeStore()

	log.Info().Str("path", cfg.Database.Path).Msg("migrations complete")
	return nil
}

var migrateImportCmd = &cobra.Command{
	Use:   "import <SOURCE>",
	Short: "Import data from a Legacy workspace",
	Args:  cobra.ExactArgs(1),
	RunE:  runMigrateImport,
}

var migrateExportCmd = &cobra.Command{
	Use:   "export <TARGET>",
	Short: "Export data to Legacy format",
	Args:  cobra.ExactArgs(1),
	RunE:  runMigrateExport,
}

type migrationManifest struct {
	Source string              `json:"source"`
	Target string              `json:"target"`
	Areas  []string            `json:"areas"`
	Files  []migrationFileCopy `json:"files"`
}

type migrationFileCopy struct {
	Area        string `json:"area"`
	Source      string `json:"source"`
	Destination string `json:"destination"`
	Kind        string `json:"kind"`
}

func runMigrateImport(cmd *cobra.Command, args []string) error {
	cfg, err := cmdutil.LoadConfig()
	if err != nil {
		return err
	}
	return importWorkspace(args[0], cfg, resolvedMigrationAreas(), migrateNoSafetyCheck || migrateYes)
}

func runMigrateExport(cmd *cobra.Command, args []string) error {
	cfg, err := cmdutil.LoadConfig()
	if err != nil {
		return err
	}
	return exportWorkspace(cfg, args[0], resolvedMigrationAreas())
}

func resolvedMigrationAreas() []string {
	if len(migrateAreas) == 0 {
		return []string{"config", "personality", "skills", "sessions", "cron", "channels", "agents"}
	}
	areas := make([]string, 0, len(migrateAreas))
	seen := make(map[string]bool)
	for _, area := range migrateAreas {
		normalized := strings.ToLower(strings.TrimSpace(area))
		if normalized == "" || seen[normalized] {
			continue
		}
		seen[normalized] = true
		areas = append(areas, normalized)
	}
	return areas
}

func exportWorkspace(cfg core.Config, target string, areas []string) error {
	target = filepath.Clean(target)
	if err := os.MkdirAll(target, 0o755); err != nil {
		return fmt.Errorf("failed to create target directory: %w", err)
	}

	manifest := migrationManifest{
		Source: core.ConfigDir(),
		Target: target,
		Areas:  areas,
	}
	for _, area := range areas {
		switch area {
		case "config":
			if err := exportOptionalFile(&manifest, area, core.ConfigFilePath(), filepath.Join(target, "roboticus.toml")); err != nil {
				return err
			}
			if err := exportOptionalFile(&manifest, area, filepath.Join(core.ConfigDir(), "providers.toml"), filepath.Join(target, "providers.toml")); err != nil {
				return err
			}
			if err := exportOptionalFile(&manifest, area, filepath.Join(core.ConfigDir(), "keystore.enc"), filepath.Join(target, "keystore.enc")); err != nil {
				return err
			}
		case "personality":
			if err := exportOptionalFile(&manifest, area, cfg.Personality.OSPath, filepath.Join(target, "personality", filepath.Base(cfg.Personality.OSPath))); err != nil {
				return err
			}
			if err := exportOptionalFile(&manifest, area, cfg.Personality.FirmwarePath, filepath.Join(target, "personality", filepath.Base(cfg.Personality.FirmwarePath))); err != nil {
				return err
			}
			if err := exportOptionalFile(&manifest, area, cfg.Personality.OperatorPath, filepath.Join(target, "personality", filepath.Base(cfg.Personality.OperatorPath))); err != nil {
				return err
			}
		case "skills":
			if err := exportOptionalDir(&manifest, area, cfg.Skills.Directory, filepath.Join(target, "skills")); err != nil {
				return err
			}
		case "sessions", "cron", "channels", "agents":
			if err := exportOptionalFile(&manifest, area, cfg.Database.Path, filepath.Join(target, "roboticus.db")); err != nil {
				return err
			}
		default:
			return fmt.Errorf("unsupported migration area: %s", area)
		}
	}

	return writeMigrationManifest(filepath.Join(target, "migration_manifest.json"), manifest)
}

func importWorkspace(source string, cfg core.Config, areas []string, overwrite bool) error {
	source = filepath.Clean(source)
	info, err := os.Stat(source)
	if err != nil {
		return fmt.Errorf("failed to access source: %w", err)
	}
	if !info.IsDir() {
		return fmt.Errorf("source must be a directory")
	}

	for _, area := range areas {
		switch area {
		case "config":
			if err := importConfigFile(filepath.Join(source, "roboticus.toml"), overwrite); err != nil {
				return err
			}
			if err := importOptionalFile(filepath.Join(source, "providers.toml"), filepath.Join(core.ConfigDir(), "providers.toml"), overwrite, core.ConfigFilePerm); err != nil {
				return err
			}
			if err := importOptionalFile(filepath.Join(source, "keystore.enc"), filepath.Join(core.ConfigDir(), "keystore.enc"), overwrite, core.ConfigFilePerm); err != nil {
				return err
			}
		case "personality":
			if err := importOptionalFile(filepath.Join(source, "personality", filepath.Base(cfg.Personality.OSPath)), cfg.Personality.OSPath, overwrite, 0); err != nil {
				return err
			}
			if err := importOptionalFile(filepath.Join(source, "personality", filepath.Base(cfg.Personality.FirmwarePath)), cfg.Personality.FirmwarePath, overwrite, 0); err != nil {
				return err
			}
			if err := importOptionalFile(filepath.Join(source, "personality", filepath.Base(cfg.Personality.OperatorPath)), cfg.Personality.OperatorPath, overwrite, 0); err != nil {
				return err
			}
		case "skills":
			if err := importOptionalDir(filepath.Join(source, "skills"), cfg.Skills.Directory, overwrite); err != nil {
				return err
			}
		case "sessions", "cron", "channels", "agents":
			// The state DB holds conversations, tool inputs/outputs and the identity/audit trail,
			// and is 0600 wherever it is created. An import must not be able to weaken that.
			if err := importOptionalFile(filepath.Join(source, "roboticus.db"), cfg.Database.Path, overwrite, core.ConfigFilePerm); err != nil {
				return err
			}
		default:
			return fmt.Errorf("unsupported migration area: %s", area)
		}
	}
	return nil
}

func exportOptionalFile(manifest *migrationManifest, area, source, target string) error {
	if strings.TrimSpace(source) == "" {
		return nil
	}
	if _, err := os.Stat(source); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("stat %s: %w", source, err)
	}
	if err := migrationCopyFile(source, target, true, 0); err != nil {
		return err
	}
	manifest.Files = append(manifest.Files, migrationFileCopy{Area: area, Source: source, Destination: target, Kind: "file"})
	return nil
}

func exportOptionalDir(manifest *migrationManifest, area, source, target string) error {
	if strings.TrimSpace(source) == "" {
		return nil
	}
	if _, err := os.Stat(source); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("stat %s: %w", source, err)
	}
	if err := migrationCopyDir(source, target, true); err != nil {
		return err
	}
	manifest.Files = append(manifest.Files, migrationFileCopy{Area: area, Source: source, Destination: target, Kind: "dir"})
	return nil
}

func importOptionalFile(source, target string, overwrite bool, perm os.FileMode) error {
	if _, err := os.Stat(source); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("stat %s: %w", source, err)
	}
	return migrationCopyFile(source, target, overwrite, perm)
}

func importOptionalDir(source, target string, overwrite bool) error {
	if _, err := os.Stat(source); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("stat %s: %w", source, err)
	}
	return migrationCopyDir(source, target, overwrite)
}

// migrationCopyFile copies source to target. perm overrides the destination mode; pass 0 to inherit
// the SOURCE's mode.
//
// Inheriting is wrong for anything carrying secrets: an export that lived at 0644 (a shared drive, a
// zip round-trip, a copy through a Windows filesystem) would install a WORLD-READABLE keystore or
// provider file, silently defeating the 0600 those files are written with everywhere else. Callers
// importing secret-bearing files pass core.ConfigFilePerm explicitly.
func migrationCopyFile(source, target string, overwrite bool, perm os.FileMode) error {
	if source == "" || target == "" {
		return nil
	}
	if !overwrite {
		if _, err := os.Stat(target); err == nil {
			return fmt.Errorf("target already exists: %s", target)
		}
	}
	if err := cmdutil.EnsureParentDir(target); err != nil {
		return fmt.Errorf("create parent dir for %s: %w", target, err)
	}
	in, err := os.Open(source)
	if err != nil {
		return fmt.Errorf("open %s: %w", source, err)
	}
	defer func() { _ = in.Close() }()

	info, err := in.Stat()
	if err != nil {
		return fmt.Errorf("stat %s: %w", source, err)
	}

	mode := perm
	if mode == 0 {
		mode = info.Mode().Perm()
	}
	out, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
	if err != nil {
		return fmt.Errorf("create %s: %w", target, err)
	}
	defer func() { _ = out.Close() }()

	if _, err := io.Copy(out, in); err != nil {
		return fmt.Errorf("copy %s to %s: %w", source, target, err)
	}
	return nil
}

func migrationCopyDir(source, target string, overwrite bool) error {
	return filepath.Walk(source, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(source, path)
		if err != nil {
			return err
		}
		dst := filepath.Join(target, rel)
		if info.IsDir() {
			return os.MkdirAll(dst, info.Mode().Perm())
		}
		return migrationCopyFile(path, dst, overwrite, 0)
	})
}

func writeMigrationManifest(path string, manifest migrationManifest) error {
	if err := cmdutil.EnsureParentDir(path); err != nil {
		return fmt.Errorf("create manifest dir: %w", err)
	}
	data, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal manifest: %w", err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return fmt.Errorf("write manifest: %w", err)
	}
	return nil
}

func init() {
	// Default behavior: running `migrate` without subcommand runs DB migrations.
	migrateCmd.RunE = runMigrate
	migrateImportCmd.Flags().StringSliceVar(&migrateAreas, "areas", nil, "migration areas: config, personality, skills, sessions, cron, channels, agents")
	migrateImportCmd.Flags().BoolVar(&migrateYes, "yes", false, "skip confirmation prompts")
	migrateImportCmd.Flags().BoolVar(&migrateNoSafetyCheck, "no-safety-check", false, "overwrite existing files without safety checks")
	migrateExportCmd.Flags().StringSliceVar(&migrateAreas, "areas", nil, "migration areas: config, personality, skills, sessions, cron, channels, agents")

	migrateCmd.AddCommand(migrateDBCmd, migrateImportCmd, migrateExportCmd)
}

// importConfigFile installs an operator-supplied roboticus.toml as the live config.
//
// It does NOT use migrationCopyFile, which truncate-copies in place: that is a raw
// os.OpenFile(O_TRUNC)+io.Copy onto the running instance's config, so a crash or a full disk
// mid-copy leaves it truncated, the bytes land unparsed (an invalid TOML would be written exit-0
// and brick the next load), the file inherits the SOURCE's permissions rather than 0600 -- the
// config carries inline provider api_key values -- and nothing is backed up first.
//
// The canonical writer supplies all of that: parse+validate before writing, the authority and
// unsafe-filesystem contracts, an atomic swap, ConfigFilePerm, and (via BackupExisting) a snapshot
// of what is being replaced. Importing a config is a wholesale replacement of a possibly hand-tuned
// file, which is exactly the case BackupExisting exists for.
func importConfigFile(source string, overwrite bool) error {
	if _, err := os.Stat(source); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("stat %s: %w", source, err)
	}
	target := core.ConfigFilePath()
	if !overwrite {
		if _, err := os.Stat(target); err == nil {
			return fmt.Errorf("target already exists: %s", target)
		}
	}
	data, err := os.ReadFile(source)
	if err != nil {
		return fmt.Errorf("read %s: %w", source, err)
	}
	if _, err := core.WriteConfigRawToPathWithOptions(target, data,
		core.ConfigPatchOptions{BackupExisting: true, AllowAuthoritySurface: true}); err != nil {
		return fmt.Errorf("import config from %s: %w", source, err)
	}
	return nil
}
