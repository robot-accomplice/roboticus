package configcmd

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"roboticus/cmd/internal/cmdutil"
	"roboticus/internal/appstate"
	"roboticus/internal/core"
)

var appsCmd = &cobra.Command{
	Use:   "apps",
	Short: "Install and manage agent application profiles",
}

var appsInstallCmd = &cobra.Command{
	Use:   "install <name|path>",
	Short: "Install an app package as an isolated profile",
	Long: `Install a roboticus app as an isolated profile with its own database,
workspace/persona, skills, and subagents. Apps come from the roboticus-apps
collection (https://github.com/robot-accomplice/roboticus-apps).

Provide a local app directory path, or an app name resolved against --source
(a local roboticus-apps checkout). Run the installed profile with:
  roboticus serve --profile <name>`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		source, _ := cmd.Flags().GetString("source")
		force, _ := cmd.Flags().GetBool("force")
		arg := args[0]
		profilesRoot := filepath.Join(core.ConfigDir(), "profiles")

		// A direct local app directory (contains manifest.toml) installs as-is.
		if info, err := os.Stat(arg); err == nil && info.IsDir() {
			if _, err := os.Stat(filepath.Join(arg, "manifest.toml")); err == nil {
				res, err := appstate.InstallFromDir(context.Background(), appstate.InstallOptions{
					SourceDir: arg, ProfilesRoot: profilesRoot, Force: force,
				})
				return reportInstall(res, err)
			}
		}
		// Otherwise resolve the name against --source, else the configured apps.source.
		if source == "" {
			cfg, _ := cmdutil.LoadConfig()
			source = cfg.Apps.Source
		}
		res, err := appstate.InstallByName(context.Background(), appstate.InstallByNameOptions{
			Name: arg, Source: source, ProfilesRoot: profilesRoot, Force: force,
		})
		return reportInstall(res, err)
	},
}

func reportInstall(res *appstate.InstallResult, err error) error {
	if err != nil {
		return err
	}
	fmt.Printf("Installed %q (v%s) as profile %q\n", res.Name, res.Manifest.Package.Version, res.Name)
	fmt.Printf("  %d skills, %d subagents, %d themes · %s\n", res.SkillsCount, res.SubagentsCount, res.ThemesCount, res.ProfileDir)
	fmt.Printf("  run it: roboticus serve --profile %s\n", res.Name)
	return nil
}

var appsListCmd = &cobra.Command{
	Use:   "list",
	Short: "List installed app profiles",
	RunE: func(cmd *cobra.Command, args []string) error {
		apps, err := appstate.ReadRegistry(filepath.Join(core.ConfigDir(), "profiles"))
		if err != nil {
			return err
		}
		if len(apps) == 0 {
			fmt.Println("No apps installed.")
			return nil
		}
		tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
		if _, err := fmt.Fprintln(tw, "NAME\tVERSION\tAGENT\tPROFILE DIR"); err != nil {
			return err
		}
		for _, a := range apps {
			if _, err := fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", a.Name, a.Version, a.AgentName, a.ProfileDir); err != nil {
				return err
			}
		}
		return tw.Flush()
	},
}

var appsUninstallCmd = &cobra.Command{
	Use:   "uninstall <name>",
	Short: "Uninstall an app profile (removes its data)",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		if err := appstate.Uninstall(filepath.Join(core.ConfigDir(), "profiles"), args[0]); err != nil {
			return err
		}
		fmt.Printf("Uninstalled %q\n", args[0])
		return nil
	},
}

func init() {
	appsInstallCmd.Flags().String("source", "", "override the apps source (archive URL or local roboticus-apps checkout); defaults to apps.source config")
	appsInstallCmd.Flags().Bool("force", false, "overwrite an existing profile of the same name")
	appsCmd.AddCommand(appsInstallCmd, appsListCmd, appsUninstallCmd)
}
