// Package browserruntime is the wiring seam between the operator-facing config and the browser
// runtime. It exists so internal/browser does not import internal/core.
//
// This mirrors internal/mailruntime, which is the shape this codebase already gets right: the
// DOMAIN (internal/mail) owns a tag-free Config describing what it needs and knows nothing about
// TOML, the keystore, or the operator; a separate adapter translates; the composition root wires
// them. The browser mapper used to live inside internal/browser, which dragged the config root
// into the domain and made the widest possible parameter -- the whole *core.Config -- reachable
// from a package that only needs nine fields.
package browserruntime

import (
	"os/exec"
	"path/filepath"
	"strings"

	"roboticus/internal/browser"
	"roboticus/internal/core"
)

// ConfigFromCore is the single translation seam from the operator-facing core.BrowserConfig to
// the browser runtime's config. sandbox confines any spawned browser child process before it
// starts; pass core.Config.SandboxApplier() (nil leaves children unconfined).
func ConfigFromCore(c core.BrowserConfig, sandbox func(*exec.Cmd)) browser.BrowserConfig {
	return browser.BrowserConfig{
		Enabled:                   c.Enabled,
		Mode:                      c.Mode,
		Headless:                  c.Headless,
		CDPPort:                   c.CDPPort,
		ExecutablePath:            c.ExecutablePath,
		ProfileDir:                c.ProfileDir,
		Backend:                   c.Backend,
		CarbonylPath:              c.CarbonylPath,
		CarbonylArgs:              c.CarbonylArgs,
		TimeoutSeconds:            c.TimeoutSeconds,
		RequireObservedNavigation: c.RequireObservedNavigation,
		Sandbox:                   sandbox,
	}
}

// ManagedProfileDirName is the directory name the framework gives a browser profile it manages
// itself. It is exported because the mechanic's disk domain finds ORPHANED profiles by looking
// for it: the default location has moved once already (from beside the config file to inside the
// agent workspace), and the old profile was left behind -- a multi-hundred-megabyte Chrome
// profile nothing will ever open again.
const ManagedProfileDirName = "browser-profile"

// ResolveProfileDir returns the profile directory the browser will actually use.
//
// CDP automation REQUIRES a dedicated --user-data-dir: launching Chrome with the default profile
// (no user-data-dir) while the user's own Chrome is already running just opens a window in that
// existing process and SILENTLY ignores --remote-debugging-port, so no CDP endpoint ever appears
// ("CDP not ready"). The managed default lives UNDER THE AGENT'S WORKSPACE -- the browser is the
// agent acting AS its operator, so its browsing identity and persistent login sessions belong
// with the agent's other workspace state. An operator-set profile_dir is respected (it must be
// distinct from a running Chrome).
//
// This is the SINGLE source of that answer: the daemon uses it to launch, and the mechanic uses
// it to know which profile is live and therefore must never be proposed for reclaim. Two copies
// of this resolution would let the mechanic propose deleting the profile the agent is logged in
// with.
func ResolveProfileDir(cfg core.Config, configPath string) string {
	if p := strings.TrimSpace(cfg.Browser.ProfileDir); p != "" {
		return p
	}
	base := strings.TrimSpace(cfg.Agent.Workspace)
	if base == "" {
		base = filepath.Dir(configPath)
	}
	return filepath.Join(base, ManagedProfileDirName)
}
