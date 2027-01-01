// Code organization: part of package skills, split from skills.go (~500-line cap).
package skills

import (
	"archive/tar"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"roboticus/cmd/internal/cmdutil"
	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/skillstate"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
)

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
				if strings.Contains(hdr.Name, "..") {
					return fmt.Errorf("unsafe archive path %q", hdr.Name)
				}
				baseName := filepath.Base(hdr.Name)
				if baseName == "." || baseName == ".." || strings.Contains(baseName, "..") || strings.ContainsAny(baseName, `/\`) {
					return fmt.Errorf("unsafe archive path %q", hdr.Name)
				}
				ext := strings.ToLower(filepath.Ext(baseName))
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
				}{baseName, raw})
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
		store, closeStore, err := cmdutil.OpenStoreOptional()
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
		skillsDir := core.SkillsDir(&cfg)
		absSkillsDir, err := filepath.Abs(skillsDir)
		if err != nil {
			return err
		}
		installer := db.NewInstaller(store, absSkillsDir)
		rows := [][]string{}
		for _, sf := range files {
			if strings.Contains(sf.name, "..") || strings.ContainsAny(sf.name, `/\`) {
				fmt.Fprintf(os.Stderr, "  failed to import %q: unsafe skill filename\n", sf.name)
				continue
			}
			absSkillPath, absErr := filepath.Abs(filepath.Join(absSkillsDir, sf.name))
			if absErr != nil || !strings.HasPrefix(absSkillPath, absSkillsDir+string(filepath.Separator)) {
				fmt.Fprintf(os.Stderr, "  failed to import %q: unsafe skill filename\n", sf.name)
				continue
			}
			name := strings.TrimSuffix(sf.name, filepath.Ext(sf.name))
			if _, installErr := installer.Install(commandContext(cmd), name, string(sf.content)); installErr != nil {
				fmt.Fprintf(os.Stderr, "  failed to import %q: %v\n", sf.name, installErr)
				continue
			}
			rows = append(rows, []string{sf.name})
			imported++
		}

		if len(rows) > 0 {
			cmdutil.OutputTable([]string{"Imported Skill"}, rows)
		}
		fmt.Println(cmdutil.CLITheme().CLIFieldLine("  ", "Imported", fmt.Sprintf("%d skill(s) from %s", imported, source), 12))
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
