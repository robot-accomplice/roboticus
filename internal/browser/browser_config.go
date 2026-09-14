// Code organization: part of package browser, split from browser.go (~500-line cap).
package browser

import "os/exec"

// BrowserConfig holds browser automation configuration.
type BrowserConfig struct {
	Enabled bool
	// Mode is the CODE-ENFORCED actuation posture (shadow|assisted|autonomous); empty/unknown
	// fail-closes to shadow (block actuation). Enforced at Browser.Execute.
	Mode           string
	Headless       bool   // default true
	CDPPort        int    // default 9222
	ExecutablePath string // custom chromium binary
	ProfileDir     string // Chrome --user-data-dir; empty = ephemeral
	Backend        string
	CarbonylPath   string
	CarbonylArgs   string
	TimeoutSeconds int // default 30
	// RequireObservedNavigation is the read-first contract: when true (default), browser_navigate
	// refuses a URL the agent has not observed on a page it read (a fabricated deep link), permitting
	// only a site's first entry and links it can actually see. Set false to allow free-form navigation.
	RequireObservedNavigation bool
	// Sandbox confines spawned browser child processes before they start. Nil
	// leaves them unconfined (sandboxing disabled). Set from
	// core.Config.SandboxApplier where this config is built. Not a mapstructure
	// field — it is a runtime hook, not operator-set config.
	Sandbox func(*exec.Cmd)
}
