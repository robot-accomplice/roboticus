package configcmd

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"text/tabwriter"

	"github.com/spf13/cobra"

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

		sourceDir, err := resolveAppSource(args[0], source)
		if err != nil {
			return err
		}
		profilesRoot := filepath.Join(core.ConfigDir(), "profiles")
		res, err := appstate.InstallFromDir(context.Background(), appstate.InstallOptions{
			SourceDir:    sourceDir,
			ProfilesRoot: profilesRoot,
			Force:        force,
		})
		if err != nil {
			return err
		}
		fmt.Printf("Installed %q (v%s) as profile %q\n", res.Name, res.Manifest.Package.Version, res.Name)
		fmt.Printf("  %d skills, %d subagents · %s\n", res.SkillsCount, res.SubagentsCount, res.ProfileDir)
		fmt.Printf("  run it: roboticus serve --profile %s\n", res.Name)
		return nil
	},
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

// resolveAppSource returns the app package directory for an install. The arg may
// be a path to a local app dir (containing manifest.toml), or an app name resolved
// against --source (a local roboticus-apps checkout). Remote install by name
// (fetching from the roboticus-apps repo) is wired in a later step.
func resolveAppSource(arg, source string) (string, error) {
	if info, err := os.Stat(arg); err == nil && info.IsDir() {
		if _, err := os.Stat(filepath.Join(arg, "manifest.toml")); err == nil {
			return arg, nil
		}
	}
	if source != "" {
		dir := filepath.Join(source, arg)
		if _, err := os.Stat(filepath.Join(dir, "manifest.toml")); err == nil {
			return dir, nil
		}
		return "", fmt.Errorf("app %q not found under --source %s", arg, source)
	}
	return "", fmt.Errorf("provide a local app directory path, or an app name with --source <roboticus-apps checkout> (remote install by name lands in a later step)")
}

func init() {
	appsInstallCmd.Flags().String("source", "", "local roboticus-apps checkout to resolve an app name against")
	appsInstallCmd.Flags().Bool("force", false, "overwrite an existing profile of the same name")
	appsCmd.AddCommand(appsInstallCmd, appsListCmd, appsUninstallCmd)
}
