package admin

import (
	"fmt"
	"time"

	"github.com/spf13/cobra"

	"roboticus/cmd/internal/cmdutil"
	"roboticus/internal/core"
	"roboticus/internal/daemon"
)

// servicecontrol.go is the single home for the roboticus service/daemon control
// commands. `service` and `daemon` are the same command tree under two names;
// both parents build their subcommands from serviceControlSubcommands() so the
// control logic AND the operator-facing output contract live in exactly one
// place instead of two drifting copies.
//
// Output contract (what every control command must show): the daemon's status
// at the time of the command, the status after the command is carried out, and
// anything else pertinent (PID, config path, no-op reasons). This is controlled
// themed output, not logs — structured logs are the long-running daemon's
// channel, never the interactive CLI's.

// daemonStatus returns the raw status ("running"/"stopped"/"unknown") plus a
// human display string (with the PID when one is recorded). Control commands
// print the status BEFORE acting and again AFTER, so the operator always sees
// what state the daemon was in and what state the command left it in — rather
// than a bare "service stopped" that doesn't say whether anything was running.
func daemonStatus(cfg *core.Config) (raw, display string) {
	raw, err := daemon.Status(cfg)
	if err != nil {
		return "unknown", "unknown (" + err.Error() + ")"
	}
	if raw == "running" {
		if pid, found, perr := daemon.ReadPIDFile(daemon.PIDFilePath(cfg)); perr == nil && found {
			return raw, fmt.Sprintf("running (PID %d)", pid)
		}
	}
	return raw, raw
}

// restartedDaemonStatus reports the daemon status after a restart, reporting the
// PID that IS now running rather than the previous one. daemon.Control("restart")
// returns before the new daemon writes its PID file, so a plain status read catches
// a stale or absent PID; this polls briefly for a PID that differs from oldPID
// before falling back to the current status display.
func restartedDaemonStatus(cfg *core.Config, oldPID int, timeout time.Duration) string {
	deadline := time.Now().Add(timeout)
	for {
		if pid, found, err := daemon.ReadPIDFile(daemon.PIDFilePath(cfg)); err == nil && found && pid > 0 && pid != oldPID {
			return fmt.Sprintf("running (PID %d)", pid)
		}
		if time.Now().After(deadline) {
			_, display := daemonStatus(cfg)
			return display
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// serviceControlSubcommands builds a fresh set of the six control subcommands.
// It is called once per parent (`service` and `daemon`) because a cobra command
// can only belong to one parent — sharing the constructors, not the instances,
// is what keeps the two trees identical.
func serviceControlSubcommands() []*cobra.Command {
	return []*cobra.Command{
		newServiceInstallCmd(),
		newServiceStartCmd(),
		newServiceStopCmd(),
		newServiceRestartCmd(),
		newServiceStatusCmd(),
		newServiceUninstallCmd(),
	}
}

func newServiceInstallCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "install",
		Short: "Register roboticus as a user service",
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := cmdutil.LoadConfig()
			if err != nil {
				return err
			}
			// Pin the service registration to the exact config the
			// operator just loaded. We must absolutize at install time
			// because the service manager's working directory when it
			// later invokes roboticus is /, /var, or some other
			// system-controlled location — a relative `--config
			// configs/prod.toml` would resolve against that, not the
			// operator's install-time shell CWD. See
			// daemon.ServiceInstallConfig for the full rationale and
			// cmdutil.EffectiveConfigPathAbs for why we error out rather
			// than silently install with a fragile path.
			configPath, err := cmdutil.EffectiveConfigPathAbs()
			if err != nil {
				return fmt.Errorf("install failed: %w", err)
			}
			cmdutil.PrintSection("Daemon · install")
			if err := daemon.Install(&cfg, configPath); err != nil {
				return fmt.Errorf("install failed: %w", err)
			}
			cmdutil.PrintOK("service installed")
			cmdutil.PrintNote("config: %s", configPath)
			return nil
		},
	}
}

func newServiceStartCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "start",
		Short: "Start the roboticus service",
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := cmdutil.LoadConfig()
			if err != nil {
				return err
			}
			cmdutil.PrintSection("Daemon · start")
			raw, display := daemonStatus(&cfg)
			if raw == "running" {
				cmdutil.PrintNote("already %s — start skipped", display)
				return nil
			}
			cmdutil.PrintStep("was: %s", display)
			if err := daemon.Control(&cfg, "start"); err != nil {
				return fmt.Errorf("start failed: %w", err)
			}
			_, after := daemonStatus(&cfg)
			cmdutil.PrintOK("started — now: %s", after)
			return nil
		},
	}
}

func newServiceStopCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "stop",
		Short: "Stop the roboticus service",
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := cmdutil.LoadConfig()
			if err != nil {
				return err
			}
			cmdutil.PrintSection("Daemon · stop")
			raw, display := daemonStatus(&cfg)
			if raw != "running" {
				cmdutil.PrintWarn("no daemon is running — stop aborted")
				return nil
			}
			cmdutil.PrintStep("stopping %s", display)
			if err := daemon.Control(&cfg, "stop"); err != nil {
				return fmt.Errorf("stop failed: %w", err)
			}
			_, after := daemonStatus(&cfg)
			cmdutil.PrintOK("stopped — now: %s", after)
			return nil
		},
	}
}

func newServiceRestartCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "restart",
		Short: "Restart the roboticus service",
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := cmdutil.LoadConfig()
			if err != nil {
				return err
			}
			cmdutil.PrintSection("Daemon · restart")
			oldPID, _, _ := daemon.ReadPIDFile(daemon.PIDFilePath(&cfg))
			_, before := daemonStatus(&cfg)
			cmdutil.PrintStep("was: %s", before)
			if err := daemon.Control(&cfg, "restart"); err != nil {
				return fmt.Errorf("restart failed: %w", err)
			}
			cmdutil.PrintOK("restarted — now: %s", restartedDaemonStatus(&cfg, oldPID, 3*time.Second))
			return nil
		},
	}
}

func newServiceStatusCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "Check the roboticus service status",
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := cmdutil.LoadConfig()
			if err != nil {
				return err
			}
			cmdutil.PrintSection("Daemon")
			raw, display := daemonStatus(&cfg)
			if raw == "running" {
				cmdutil.PrintOK("%s", display)
			} else {
				cmdutil.PrintNote("%s", display)
			}
			return nil
		},
	}
}

func newServiceUninstallCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "uninstall",
		Short: "Remove roboticus from the service manager",
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := cmdutil.LoadConfig()
			if err != nil {
				return err
			}
			cmdutil.PrintSection("Daemon · uninstall")
			if raw, display := daemonStatus(&cfg); raw == "running" {
				cmdutil.PrintNote("daemon is %s — uninstalling leaves it running until next stop", display)
			}
			if err := daemon.Uninstall(&cfg); err != nil {
				return fmt.Errorf("uninstall failed: %w", err)
			}
			cmdutil.PrintOK("service uninstalled")
			return nil
		},
	}
}
