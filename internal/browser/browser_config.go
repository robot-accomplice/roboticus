// Code organization: part of package browser, split from browser.go (~500-line cap).
package browser

import (
	"os/exec"

	"roboticus/internal/core"
)

// BrowserConfig holds browser automation configuration.
type BrowserConfig struct {
	Enabled bool `mapstructure:"enabled"`
	// Mode is the CODE-ENFORCED actuation posture (shadow|assisted|autonomous); empty/unknown
	// fail-closes to shadow (block actuation). Enforced at Browser.Execute.
	Mode           string `mapstructure:"mode"`
	Headless       bool   `mapstructure:"headless"`        // default true
	CDPPort        int    `mapstructure:"cdp_port"`        // default 9222
	ExecutablePath string `mapstructure:"executable_path"` // custom chromium binary
	ProfileDir     string `mapstructure:"profile_dir"`     // Chrome --user-data-dir; empty = ephemeral
	Backend        string `mapstructure:"backend"`
	CarbonylPath   string `mapstructure:"carbonyl_path"`
	CarbonylArgs   string `mapstructure:"carbonyl_args"`
	TimeoutSeconds int    `mapstructure:"timeout_seconds"` // default 30
	// RequireObservedNavigation is the read-first contract: when true (default), browser_navigate
	// refuses a URL the agent has not observed on a page it read (a fabricated deep link), permitting
	// only a site's first entry and links it can actually see. Set false to allow free-form navigation.
	RequireObservedNavigation bool `mapstructure:"require_observed_navigation"`
	// Sandbox confines spawned browser child processes before they start. Nil
	// leaves them unconfined (sandboxing disabled). Set from
	// core.Config.SandboxApplier where this config is built. Not a mapstructure
	// field — it is a runtime hook, not operator-set config.
	Sandbox func(*exec.Cmd) `mapstructure:"-"`
}

// ConfigFromCore is the single translation seam from the operator-facing
// core.BrowserConfig to the browser runtime's config (mirrors the
// mailruntime/voice ConfigFromCore idiom). It installs the sandbox hook that
// confines any spawned browser child process; pass core.Config.SandboxApplier()
// (nil leaves child processes unconfined).
func ConfigFromCore(c core.BrowserConfig, sandbox func(*exec.Cmd)) BrowserConfig {
	return BrowserConfig{
		Enabled:        c.Enabled,
		Mode:           c.Mode,
		Headless:       c.Headless,
		CDPPort:        c.CDPPort,
		ExecutablePath: c.ExecutablePath,
		ProfileDir:     c.ProfileDir,
		Backend:        c.Backend,
		CarbonylPath:   c.CarbonylPath,
		CarbonylArgs:   c.CarbonylArgs,
		TimeoutSeconds: c.TimeoutSeconds,

		RequireObservedNavigation: c.RequireObservedNavigation,
		Sandbox:                   sandbox,
	}
}
