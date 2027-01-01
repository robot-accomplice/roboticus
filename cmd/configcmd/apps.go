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
	"roboticus/internal/daemon"
)

var appsCmd = &cobra.Command{
	Use:   "apps",
	Short: "Install and manage agent application profiles",
}

var appsInstallCmd = &cobra.Command{
	Use:   "install <name|path>",
	Short: "Install an app package as an isolated profile",
	Long: `Install a roboticus app as an isolated profile with its own database,
workspace/persona, skills, and subagents. Apps come from the kopos-apps
collection (https://github.com/Outrider-Labs/kopos-apps).

Provide a local app directory path, or an app name resolved against --source
(a local kopos-apps checkout). Run the installed profile with:
  roboticus serve --profile <name>`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		source, _ := cmd.Flags().GetString("source")
		force, _ := cmd.Flags().GetBool("force")
		arg := args[0]
		profilesRoot := core.ProfilesRoot()

		// A direct local app directory (contains manifest.toml) installs as-is.
		if info, err := os.Stat(arg); err == nil && info.IsDir() {
			if _, err := os.Stat(filepath.Join(arg, "manifest.toml")); err == nil {
				res, err := appstate.InstallFromDir(context.Background(), appstate.InstallOptions{
					SourceDir: arg, ProfilesRoot: profilesRoot, Force: force,
					ValidateToolName: cliToolNameValidator(),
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
			ValidateToolName: cliToolNameValidator(),
		})
		return reportInstall(res, err)
	},
}

// cliToolNameValidator checks subagent allowed_tools names against the builtin tools for the
// operator's config (no daemon runs on this path). If the config cannot be loaded it returns nil,
// which makes appstate FAIL CLOSED for any manifest that sets allowed_tools: an unchecked list is
// never installed.
func cliToolNameValidator() func(string) error {
	cfg, err := cmdutil.LoadConfig()
	if err != nil {
		return nil
	}
	return daemon.ToolNameValidatorFromBuiltins(&cfg)
}

func reportInstall(res *appstate.InstallResult, err error) error {
	if err != nil {
		return err
	}
	fmt.Printf("Installed %q (v%s) as profile %q\n", res.Name, res.Manifest.Package.Version, res.Name)
	fmt.Printf("  %d skills, %d subagents, %d themes, %d schedules · %s\n", res.SkillsCount, res.SubagentsCount, res.ThemesCount, res.SchedulesCount, res.ProfileDir)
	fmt.Printf("  run it: roboticus serve --profile %s\n", res.Name)
	return nil
}

var appsListCmd = &cobra.Command{
	Use:   "list",
	Short: "List installed app profiles",
	RunE: func(cmd *cobra.Command, args []string) error {
		apps, err := appstate.ReadRegistry(core.ProfilesRoot())
		if err != nil {
			return err
		}
		if len(apps) == 0 {
			fmt.Println("No apps installed.")
			return nil
		}
		tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
		if _, err := fmt.Fprintln(tw, "NAME\tKIND\tACTIVE\tVERSION\tAGENT\tPROFILE DIR"); err != nil {
			return err
		}
		for _, a := range apps {
			active := ""
			if a.Active {
				active = "yes"
			}
			if _, err := fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", a.Name, a.EffectiveKind(), active, a.Version, a.AgentName, a.ProfileDir); err != nil {
				return err
			}
		}
		return tw.Flush()
	},
}

var appsInfoCmd = &cobra.Command{
	Use:   "info <name>",
	Short: "Show details for an installed app or persona",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		apps, err := appstate.ReadRegistry(core.ProfilesRoot())
		if err != nil {
			return err
		}
		for _, a := range apps {
			if a.Name == args[0] {
				fmt.Printf("Name:        %s\n", a.Name)
				fmt.Printf("Kind:        %s\n", a.EffectiveKind())
				fmt.Printf("Active:      %t\n", a.Active)
				fmt.Printf("Version:     %s\n", a.Version)
				fmt.Printf("Agent:       %s\n", a.AgentName)
				fmt.Printf("Profile Dir: %s\n", a.ProfileDir)
				if a.EffectiveKind() == appstate.AppKindApp {
					if host, err := appstate.ResolveNonPersonaHostPersona(core.ProfilesRoot(), a.Name); err == nil && host != nil {
						fmt.Printf("Host Persona: %s\n", host.Name)
					} else {
						fmt.Printf("Host Persona: (none active)\n")
					}
				} else if active, _ := appstate.ActivePersona(core.ProfilesRoot()); active != nil {
					fmt.Printf("Active Persona: %s\n", active.Name)
				}
				if events, _ := appstate.ReadPersonaAudit(core.ProfilesRoot()); len(events) > 0 {
					last := events[len(events)-1]
					fmt.Printf("Last Audit:  %s %s by %s at %s\n", last.Action, last.Persona, last.Actor, last.Timestamp)
				}
				return nil
			}
		}
		return fmt.Errorf("app %q is not installed", args[0])
	},
}

var appsActivateCmd = &cobra.Command{
	Use:   "activate <persona>",
	Short: "Activate an installed persona (at most one active per agent)",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		ev, err := appstate.ActivatePersona(core.ProfilesRoot(), args[0], "operator")
		if err != nil {
			return err
		}
		fmt.Printf("Activated persona %q at %s\n", ev.Persona, ev.Timestamp)
		return nil
	},
}

var appsDeactivateCmd = &cobra.Command{
	Use:   "deactivate <persona>",
	Short: "Deactivate the active persona",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		ev, err := appstate.DeactivatePersona(core.ProfilesRoot(), args[0], "operator")
		if err != nil {
			return err
		}
		fmt.Printf("Deactivated persona %q at %s\n", ev.Persona, ev.Timestamp)
		return nil
	},
}

var appsUninstallCmd = &cobra.Command{
	Use:   "uninstall <name>",
	Short: "Uninstall an app profile (removes its data)",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		if err := appstate.Uninstall(core.ProfilesRoot(), args[0]); err != nil {
			return err
		}
		fmt.Printf("Uninstalled %q\n", args[0])
		return nil
	},
}

func init() {
	appsInstallCmd.Flags().String("source", "", "override the apps source (archive URL or local kopos-apps checkout); defaults to apps.source config")
	appsInstallCmd.Flags().Bool("force", false, "overwrite an existing profile of the same name")
	appsCmd.AddCommand(appsInstallCmd, appsListCmd, appsInfoCmd, appsActivateCmd, appsDeactivateCmd, appsUninstallCmd, appsSettingsCmd)
}
