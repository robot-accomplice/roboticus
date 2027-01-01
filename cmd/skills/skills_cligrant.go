// Code organization: the operator grant surface for a skill cli_allowlist (KOP-346). It lives apart
// from skills.go because a grant is an authority decision, not skill inventory.
package skills

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"roboticus/cmd/internal/cmdutil"
	agentskills "roboticus/internal/agent/skills"
	"roboticus/internal/core"
	"roboticus/internal/db"
)

// declaredCLIAllowlist reads the binaries a skill file on disk asks for. It parses the file with the
// loader the daemon itself uses, so the operator decides on exactly what the engine would see. A
// second frontmatter parser here could disagree with the first, and the operator would be approving
// a reading of the file that never reaches the database.
func declaredCLIAllowlist(skillsDir, name string) ([]string, string, error) {
	for _, ext := range []string{".md", ".yaml", ".yml", ".toml"} {
		path := filepath.Join(skillsDir, name+ext)
		if _, err := os.Stat(path); err != nil {
			continue
		}
		loaded := agentskills.NewLoader().LoadFromPaths([]string{path})
		if len(loaded) == 0 {
			return nil, path, fmt.Errorf("skill file %s does not parse", path)
		}
		return loaded[0].Manifest.CLIAllowlist, path, nil
	}
	return nil, "", fmt.Errorf("no skill file for %q in %s", name, skillsDir)
}

var skillsCLIAllowlistCmd = &cobra.Command{
	Use:   "cli-allowlist <NAME>",
	Short: "Report the CLI binaries a skill declares, which are granted, and the grant trail",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		store, cfg, closeStore, err := cmdutil.OpenStoreOptionalWithConfig()
		if err != nil {
			return err
		}
		defer closeStore()
		if store == nil {
			return fmt.Errorf("skills database is not configured")
		}

		name := strings.TrimSpace(args[0])
		declared, path, err := declaredCLIAllowlist(core.SkillsDir(&cfg), name)
		if err != nil {
			return err
		}
		grants := db.NewSkillCLIGrantRepository(store)
		ctx := commandContext(cmd)
		ungranted, err := grants.UngrantedBinaries(ctx, name, declared)
		if err != nil {
			return err
		}
		history, err := grants.History(ctx, name, 0)
		if err != nil {
			return err
		}
		cmdutil.PrintJSON(map[string]any{
			"skill":     name,
			"path":      path,
			"declared":  declared,
			"ungranted": ungranted,
			"history":   history,
		})
		return nil
	},
}

var skillsGrantCLICmd = &cobra.Command{
	Use:   "grant-cli <NAME> <BINARY> [BINARY...]",
	Short: "Grant a skill the named CLI binaries",
	Args:  cobra.MinimumNArgs(2),
	RunE: func(cmd *cobra.Command, args []string) error {
		return writeGrant(cmd, args[0], func(ctx grantCtx) error {
			return ctx.repo.Grant(ctx.ctx, ctx.skill, args[1:], ctx.actor, ctx.reason)
		})
	},
}

var skillsRevokeCLICmd = &cobra.Command{
	Use:   "revoke-cli <NAME>",
	Short: "Withdraw every CLI binary granted to a skill",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		return writeGrant(cmd, args[0], func(ctx grantCtx) error {
			return ctx.repo.Revoke(ctx.ctx, ctx.skill, ctx.actor, ctx.reason)
		})
	},
}

type grantCtx struct {
	ctx    context.Context
	repo   *db.SkillCLIGrantRepository
	skill  string
	actor  string
	reason string
}

// writeGrant holds the open-store, write, read-back shape both grant and revoke need, so the two
// commands differ only in the write itself and neither can forget to report the result.
func writeGrant(cmd *cobra.Command, rawName string, write func(grantCtx) error) error {
	store, closeStore, err := cmdutil.OpenStoreOptional()
	if err != nil {
		return err
	}
	defer closeStore()
	if store == nil {
		return fmt.Errorf("skills database is not configured")
	}

	actor, _ := cmd.Flags().GetString("actor")
	reason, _ := cmd.Flags().GetString("reason")
	name := strings.TrimSpace(rawName)
	repo := db.NewSkillCLIGrantRepository(store)
	ctx := commandContext(cmd)
	if err := write(grantCtx{ctx: ctx, repo: repo, skill: name, actor: actor, reason: reason}); err != nil {
		return err
	}
	granted, err := repo.GrantedBinaries(ctx, name)
	if err != nil {
		return err
	}
	names := make([]string, 0, len(granted))
	for binary := range granted {
		names = append(names, binary)
	}
	sort.Strings(names)
	cmdutil.PrintJSON(map[string]any{"skill": name, "granted": names})
	return nil
}

func init() {
	for _, cmd := range []*cobra.Command{skillsGrantCLICmd, skillsRevokeCLICmd} {
		cmd.Flags().String("actor", "", "Who made this decision")
		cmd.Flags().String("reason", "", "Why this decision was made")
	}
	skillsCmd.AddCommand(skillsCLIAllowlistCmd, skillsGrantCLICmd, skillsRevokeCLICmd)
}
