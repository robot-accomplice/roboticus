package agent

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/pelletier/go-toml/v2"
	"github.com/spf13/cobra"

	"roboticus/cmd/internal/cmdutil"
	"roboticus/internal/core"
)

var agentsRenameCmd = &cobra.Command{
	Use:   "rename <new-name>",
	Short: "Rename the agent across roboticus.toml and workspace personality files",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		return renameAgent(commandContext(cmd), args[0], cmd.OutOrStdout())
	},
}

// renameAgent updates agent.name in roboticus.toml, updates [identity] name in
// OS.toml, and replaces occurrences of the previous agent name across all four
// workspace personality files (OS.toml, FIRMWARE.toml, OPERATOR.toml,
// DIRECTIVES.toml) (KOP-389).
func renameAgent(ctx context.Context, newName string, out io.Writer) error {
	newName = strings.TrimSpace(newName)
	if newName == "" {
		return fmt.Errorf("new agent name cannot be empty")
	}

	cfg, err := cmdutil.LoadConfig()
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}
	oldName := strings.TrimSpace(cfg.Agent.Name)

	configPath := core.ConfigFilePath()
	writtenPath, err := core.ApplyConfigPatchAtPathWithOptions(ctx, nil, configPath, map[string]any{
		"agent": map[string]any{
			"name": newName,
		},
	}, core.ConfigPatchOptions{
		AllowAuthoritySurface:  true,
		AllowAuthorityMutation: true,
	})
	if err != nil {
		return fmt.Errorf("update %s: %w", configPath, err)
	}
	updated := []string{writtenPath}

	workspaceDir := cfg.Agent.Workspace
	if workspaceDir == "" {
		workspaceDir = filepath.Join(core.ConfigDir(), "workspace")
	}

	osFile := cfg.Personality.OSPath
	if osFile == "" {
		osFile = "OS.toml"
	}
	fwFile := cfg.Personality.FirmwarePath
	if fwFile == "" {
		fwFile = "FIRMWARE.toml"
	}
	opFile := cfg.Personality.OperatorPath
	if opFile == "" {
		opFile = "OPERATOR.toml"
	}

	osPath := resolvePersonalityPath(workspaceDir, osFile)
	if changed, err := renameOSFile(osPath, oldName, newName); err != nil {
		return err
	} else if changed {
		updated = append(updated, osPath)
	}

	for _, rel := range []string{fwFile, opFile, "DIRECTIVES.toml"} {
		p := resolvePersonalityPath(workspaceDir, rel)
		if changed, err := replaceAgentNameInFile(p, oldName, newName); err != nil {
			return err
		} else if changed {
			updated = append(updated, p)
		}
	}

	_, _ = fmt.Fprintf(out, "Renamed agent to %q.\n", newName)
	for _, p := range updated {
		_, _ = fmt.Fprintf(out, "  updated: %s\n", p)
	}
	_, _ = fmt.Fprintln(out, "Personality files load at daemon boot. Restart the daemon to apply the new name.")
	return nil
}

func resolvePersonalityPath(workspaceDir, path string) string {
	if filepath.IsAbs(path) {
		return path
	}
	return filepath.Join(workspaceDir, path)
}

func renameOSFile(path, oldName, newName string) (bool, error) {
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read %s: %w", path, err)
	}
	var tree map[string]any
	if err := toml.Unmarshal(raw, &tree); err != nil {
		return false, fmt.Errorf("parse %s: %w", path, err)
	}
	idMap, ok := tree["identity"].(map[string]any)
	if !ok {
		idMap = map[string]any{}
		tree["identity"] = idMap
	}
	if existing, ok := idMap["name"].(string); ok && strings.TrimSpace(existing) != "" && oldName == "" {
		oldName = strings.TrimSpace(existing)
	}
	idMap["name"] = newName
	out, err := toml.Marshal(tree)
	if err != nil {
		return false, fmt.Errorf("marshal %s: %w", path, err)
	}
	text := string(out)
	if oldName != "" && oldName != newName {
		text = strings.ReplaceAll(text, oldName, newName)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		return false, fmt.Errorf("write %s: %w", path, err)
	}
	return true, nil
}

func replaceAgentNameInFile(path, oldName, newName string) (bool, error) {
	if oldName == "" || oldName == newName {
		return false, nil
	}
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read %s: %w", path, err)
	}
	text := string(raw)
	replaced := strings.ReplaceAll(text, oldName, newName)
	if replaced == text {
		return false, nil
	}
	if err := os.WriteFile(path, []byte(replaced), 0o600); err != nil {
		return false, fmt.Errorf("write %s: %w", path, err)
	}
	return true, nil
}
