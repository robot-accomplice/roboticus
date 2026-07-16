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
