package daemon

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/kardianos/service"
	"github.com/rs/zerolog/log"

	"roboticus/internal/core"
)

// ServiceConfig returns the baseline kardianos service identity — Name,
// DisplayName, Description. This is the lookup-only config used by
// Uninstall / Control / Status, which don't need to re-specify how the
// service starts (the service manager already has the registered args
// from Install). For Install itself, see ServiceInstallConfig.
func ServiceConfig() *service.Config {
	return &service.Config{
		Name:        "roboticus",
		DisplayName: "Roboticus Agent Runtime",
		Description: "Autonomous AI agent runtime with multi-channel support.",
	}
}

type serviceConfigSnapshot struct {
	Name      string
	Arguments []string
	EnvVars   map[string]string
}

func snapshotServiceConfig(cfg *service.Config) *serviceConfigSnapshot {
	if cfg == nil {
		return nil
	}
	env := map[string]string{}
	for key, value := range cfg.EnvVars {
		env[key] = value
	}
	return &serviceConfigSnapshot{
		Name:      cfg.Name,
		Arguments: append([]string(nil), cfg.Arguments...),
		EnvVars:   env,
	}
}

// ServiceInstallConfig returns a service config that embeds the operator's
// current invocation context — the exact config file path, any active
// ROBOTICUS_* environment variables, and the operator's PATH at install
// time — so the installed service starts against the same agent runtime
// the operator just validated at install time.
//
// Why this exists: v1.0.6 audit flagged that NewServiceOnly discarded the
// loaded cfg and registered the service with only Name/Display/Description
// set. The service manager then started the binary with no arguments,
// which on macOS/Linux/Windows resolves to the default config location —
// NOT the --config the operator passed to `roboticus daemon install`. The
// operator's install intent got silently dropped, so installed services
// could pick up the wrong database, wrong agent identity, wrong workspace.
//
// Arguments: we embed `serve --config <path>` so the binary's serve path
// loads explicitly against the configured file. An empty configPath is
// accepted (falls back to default lookup) for callers that don't have one
// — but the install command always passes cmdutil.EffectiveConfigPath().
//
// Env: we snapshot three categories of environment at install time:
//  1. All ROBOTICUS_* vars (feature flags, profile, config override).
//  2. PATH — specifically called out because the v1.0.6 self-audit
//     caught that systemd/launchd services inherit a minimal PATH
//     (typically /usr/bin:/bin), NOT the operator's shell PATH. If the
//     operator had /opt/homebrew/bin (for `ollama`), $HOME/.local/bin
//     (pip installs), or a virtualenv bin dir on PATH, subprocess
//     launches from the service (Ollama, Playwright MCP via npx,
//     Python-based MCP servers) would silently fail with "not found."
//     Copying PATH at install freezes the operator's working PATH
//     into the service environment.
//  3. The installer's own HOME — so default-config resolution inside
//     the service targets the operator's home, not the service user's
//     home (on macOS launchd that's often a system account). This is
//     belt-and-suspenders alongside the explicit --config path, for
//     any code path that reads $HOME directly (tilde expansion in
//     user-edited paths, etc.).
//
// We intentionally DON'T copy everything in os.Environ() — dragging the
// operator's shell-local aliases, OAuth tokens, and unrelated env into a
// long-running service would be a leak vector. The three whitelists above
// cover observed footguns; if a new env becomes load-bearing for the
// agent, add it here with a note explaining why.
func ServiceInstallConfig(_ *core.Config, configPath string) *service.Config {
	cfg := ServiceConfig()
	// F10: pin the service to the managed binary path — the single source of truth
	// shared with the self-updater and installers — instead of letting kardianos
	// default cfg.Executable to whatever os.Executable() happened to be at install
	// time, which could be a stale go-install binary that later in-place upgrades
	// never touch (the Windows dual-binary shadow this audit found). Only pin a real
	// path; if resolution fails, surface it and leave kardianos to resolve at runtime
	// rather than registering an empty Executable it would silently reinterpret.
	if exe := core.ManagedBinaryPath(); exe != "" {
		cfg.Executable = exe
	} else {
		log.Warn().Msg("service install: could not resolve managed binary path; leaving service to resolve os.Executable() at runtime")
	}
	args := []string{"serve"}
	if strings.TrimSpace(configPath) != "" {
		args = append(args, "--config", configPath)
	}
	cfg.Arguments = args

	envVars := map[string]string{}

	// Category 1: ROBOTICUS_* overrides.
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "ROBOTICUS_") {
			continue
		}
		i := strings.IndexByte(kv, '=')
		if i <= 0 {
			continue
		}
		envVars[kv[:i]] = kv[i+1:]
	}

	// Category 2: PATH. The service manager's default PATH is too
	// minimal for the MCP/subprocess ecosystem to work. We capture
	// the operator's install-time PATH verbatim.
	if p := os.Getenv("PATH"); p != "" {
		envVars["PATH"] = p
	}

	// Category 3: the REAL installing user + HOME, plus (Linux) a
	// RestartSec-corrected systemd unit. `service install` runs under sudo, where
	// os.Getenv("HOME") is /root and no User= is set — applyServiceUserAndUnit
	// resolves SUDO_USER so the unit runs as the invoking user against their
	// ~/.roboticus instead of a root/empty-data split-brain.
	applyServiceUserAndUnit(cfg, envVars)

	if len(envVars) > 0 {
		cfg.EnvVars = envVars
	}
	return cfg
}

// controlStub is a minimal implementation of service.Interface used by
// the lifecycle verbs (Install, Uninstall, Control, Status) that need to
// construct a *service.Service handle without actually running the
// daemon. The kardianos library only invokes Start/Stop on the
// Interface when the binary is itself running AS the service (i.e.,
// inside `svc.Run()`), so a stub satisfying the type is sufficient for
// all external control operations.
//
// The pre-v1.0.6 path called daemon.New() (full 12-step boot) just to
// hand the resulting *Daemon to service.New(). That had two ugly
// consequences:
//  1. Every `roboticus daemon stop` printed a 12-step startup
//     sequence to the user before issuing a stop, which is the
//     opposite of operationally clear.
//  2. Under sudo, the boot opened ~/.roboticus/state.db (and other
//     files) as root, leaving them root-owned and locking subsequent
//     unprivileged invocations out.
//
// The stub eliminates both: zero subsystems initialized, zero files
// touched, zero permission side effects.
type controlStub struct{}

// Start / Stop on the stub are unreachable in practice — they would
// only fire if someone called svc.Run() on a stub-backed service,
// which the lifecycle verbs never do. Implemented as no-ops to satisfy
// the interface.
func (controlStub) Start(s service.Service) error { return nil }
func (controlStub) Stop(s service.Service) error  { return nil }

// NewServiceOnly returns a *service.Service constructed from a
// minimal stub Interface — no daemon boot, no DB open, no LLM init,
// no goroutines spawned. Used by Install / Uninstall / Control /
// Status to issue OS-service commands without paying the full
// daemon-boot cost (and without creating root-owned files in
// ~/.roboticus when run under sudo).
//
// Returns the service handle plus the *service.Config used to build
// it so callers (specifically Control on macOS) can re-derive the
// service name for direct launchctl invocations when the kardianos
// stop path returns its uninformative legacy error.
func NewServiceOnly(_ *core.Config) (service.Service, *service.Config, error) {
	cfg := ServiceConfig()
	svc, err := service.New(controlStub{}, cfg)
	if err != nil {
		return nil, nil, fmt.Errorf("service create: %w", err)
	}
	return svc, cfg, nil
}

// Install registers roboticus as an OS service with the invocation
// context embedded (config path + ROBOTICUS_* env). The service manager
// will start the binary as `roboticus serve --config <configPath>` with
// the captured env so the installed runtime honors the operator's intent
// instead of silently falling back to default config lookup.
//
// configPath should be the absolute path the operator used at install
// time — the install command layer obtains it via
// cmdutil.EffectiveConfigPath(). Passing an empty string is accepted (no
// --config arg embedded) but not recommended.
func Install(cfg *core.Config, configPath string) error {
	if err := validateServiceInstallInputs(configPath); err != nil {
		return err
	}
	installCfg := ServiceInstallConfig(cfg, configPath)
	if runtime.GOOS == "darwin" {
		plistPath, err := macOSUserLaunchAgentPath(installCfg.Name) //nolint:staticcheck // SA4023 reports at the CALL as well as the comparison; same reason as the line below, the non-darwin stub always errors and this call is unreachable off darwin
		if err != nil {                                             //nolint:staticcheck // the non-darwin stub always returns an error, so this is provably always true off darwin; the call is unreachable there because of the runtime.GOOS guard above, a design stated in launchctl_other.go rather than an oversight
			return err
		}
		return installMacOSUserLaunchAgent(snapshotServiceConfig(installCfg), plistPath)
	}
	svc, err := service.New(controlStub{}, installCfg)
	if err != nil {
		return fmt.Errorf("service create: %w", err)
	}
	if err := svc.Install(); err != nil {
		return err
	}
	if runtime.GOOS == "linux" {
		if changed, werr := EnsureLinuxHardwareWatchdog(defaultLinuxWatchdogDevice, defaultSystemdManagerDropInDir); werr != nil {
			log.Warn().Err(werr).Msg("linux hardware watchdog drop-in skipped (best-effort)")
		} else if changed {
			log.Info().
				Str("path", filepath.Join(defaultSystemdManagerDropInDir, linuxWatchdogDropInFile)).
				Msg("configured systemd hardware watchdog (RuntimeWatchdogSec=30s, RebootWatchdogSec=2min)")
		}
		if changed, cerr := EnsureLinuxCrashCapture(defaultLinuxSysctlDropInDir); cerr != nil {
			log.Warn().Err(cerr).Msg("linux crash capture sysctl drop-in skipped (best-effort)")
		} else if changed {
			log.Info().
				Str("path", filepath.Join(defaultLinuxSysctlDropInDir, linuxCrashCaptureDropInFile)).
				Bool("pstore_available", LinuxPstoreAvailable(defaultLinuxPstoreDir)).
				Msg("configured linux crash capture sysctls (panic_on_oops, softlockup_panic, hung_task_panic, panic=10)")
		}
		if !LinuxPstoreAvailable(defaultLinuxPstoreDir) {
			log.Warn().
				Str("pstore_dir", defaultLinuxPstoreDir).
				Msg("linux pstore not mounted; enable pstore/ramoops or kdump to persist crash dumps across reboots")
		}
	}
	return nil
}

func validateServiceInstallInputs(configPath string) error {
	configPath = strings.TrimSpace(configPath)
	if configPath != "" {
		if _, err := os.Stat(configPath); err != nil {
			if os.IsNotExist(err) {
				return fmt.Errorf("service install config path does not exist: %s", configPath)
			}
			return fmt.Errorf("service install config path is not readable: %s: %w", configPath, err)
		}
	}
	if exe, err := os.Executable(); err == nil && isGoTestExecutable(exe) {
		return fmt.Errorf("refusing to install Go test binary as roboticus service: %s", exe)
	}
	return nil
}

func isGoTestExecutable(path string) bool {
	base := filepath.Base(path)
	return strings.HasSuffix(base, ".test") || strings.HasSuffix(base, ".test.exe")
}

// Uninstall removes roboticus from the OS service manager.
func Uninstall(cfg *core.Config) error {
	if runtime.GOOS == "darwin" {
		return uninstallMacOSUserLaunchAgent(ServiceConfig().Name)
	}
	svc, _, err := NewServiceOnly(cfg)
	if err != nil {
		return err
	}
	return svc.Uninstall()
}

// Control dispatches start/stop/restart to the running daemon.
//
// Resolution order:
//
//  1. PID file path (DaemonConfig.PIDFile or default
//     ~/.roboticus/roboticus.pid). If the file exists and points at
//     a live process, the action is satisfied via Unix signals — no
//     sudo needed, no launchctl involved. This is the path that
//     handles `roboticus serve` foreground invocations and
//     user-mode daemons.
//
//  2. Fall back to the OS service manager (launchctl on macOS,
//     systemctl on Linux, SCM on Windows). This is the path for
//     installed system services where the daemon was bootstrapped
//     by the OS, not by `roboticus serve`.
//
// Idempotent semantics:
//   - "stop" on an already-stopped daemon → returns nil with a
//     friendly "not running" log. Operators running `roboticus
//     daemon stop` to verify clean state get exit code 0, not an
//     error.
//   - "start" on an already-running daemon → returns nil with a
//     friendly "already running" log.
func Control(cfg *core.Config, action string) error {
	switch action {
	case "stop":
		return controlStop(cfg)
	case "start":
		return controlStart(cfg)
	case "restart":
		if err := controlStop(cfg); err != nil {
			return fmt.Errorf("restart: stop phase: %w", err)
		}
		return controlStart(cfg)
	default:
		// Unknown verbs go to the OS service manager unchanged so
		// kardianos-supported actions (e.g. "pause" on Windows) keep
		// working without a Roboticus-side switch entry.
		svc, _, err := NewServiceOnly(cfg)
		if err != nil {
			return err
		}
		return service.Control(svc, action)
	}
}

// Status returns the current service status. Resolves the same way as
// Control: PID file first (covers foreground `roboticus serve` and
// user-mode daemons), OS service manager as fallback (covers system-
// installed services).
func Status(cfg *core.Config) (string, error) {
	pidPath := PIDFilePath(cfg)
	if pid, found, err := ReadPIDFile(pidPath); err == nil && found {
		if ProcessIsAlive(pid) {
			return "running", nil
		}
		// PID file exists but process is dead — stale file. Report
		// stopped so callers see clean state; the next `daemon stop`
		// or `serve` will clean up the stale file.
		return "stopped", nil
	}

	svc, _, err := NewServiceOnly(cfg)
	if err != nil {
		return "", err
	}
	status, err := svc.Status()
	if err != nil {
		// kardianos returns errors for "service not installed" — treat
		// that as "stopped" rather than propagating the error, since
		// from the operator's perspective an uninstalled service is
		// indistinguishable from a stopped one for `daemon status`.
		if errors.Is(err, service.ErrNotInstalled) {
			return "stopped", nil
		}
		return "", err
	}
	switch status {
	case service.StatusRunning:
		return "running", nil
	case service.StatusStopped:
		return "stopped", nil
	default:
		return "unknown", nil
	}
}
