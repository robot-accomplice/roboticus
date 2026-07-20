// Code organization: part of package browser, split from browser.go (~500-line cap).
package browser

import (
	"fmt"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

// minCDPReadySeconds floors the CDP-readiness wait so a tiny operator-set action timeout can't
// starve a real Chrome cold start.
const minCDPReadySeconds = 15

// cdpReadyTimeout bounds how long Start waits for a freshly spawned Chrome to expose its CDP
// endpoint. Config-driven (the browser timeout, default 30s) with a floor — never a magic number.
func (b *Browser) cdpReadyTimeout() time.Duration {
	secs := b.cfg.TimeoutSeconds
	if secs < minCDPReadySeconds {
		secs = minCDPReadySeconds
	}
	return time.Duration(secs) * time.Second
}

func (b *Browser) waitForCDP(timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		resp, err := b.httpGet(b.cdpURL("/json/version"))
		if err == nil {
			_ = resp.Body.Close()
			return nil
		}
		time.Sleep(200 * time.Millisecond)
	}
	return fmt.Errorf("timeout waiting for CDP")
}

// cdpEndpointResponds reports whether a CDP HTTP endpoint is already answering on the configured
// port. Start uses it as a pre-flight (QA-2): a positive result means another browser or an orphaned
// daemon already owns the port, so spawning-and-attaching would silently target the wrong browser. A
// closed port fails fast (connection refused), so the negative path adds no meaningful start latency.
func (b *Browser) cdpEndpointResponds() bool {
	resp, err := b.httpGet(b.cdpURL("/json/version"))
	if err != nil {
		return false
	}
	_ = resp.Body.Close()
	return true
}

// recover tears down and re-establishes the session after a recoverable CDP error. It is
// called only from Execute, which already holds actionMu, so it uses the *Locked variants
// to avoid re-acquiring (deadlocking on) actionMu.
func (b *Browser) recover() error {
	_ = b.stopLocked()
	return b.startLocked()
}

// isRecoverable checks if the error indicates a session disconnect that
// warrants a recovery attempt. Rust parity: 6 error patterns.
func isRecoverable(errMsg string) bool {
	if errMsg == "" {
		return false
	}
	lower := strings.ToLower(errMsg)
	// Don't attempt recovery for "not started" — that's a precondition, not a disconnect.
	if strings.Contains(lower, "not started") || strings.Contains(lower, "not running") {
		return false
	}
	// NOT a bare "closed": Chrome returns "Inspected target navigated or closed" for a routine
	// mid-navigation evaluate -- an SPA route change racing a read_page hits it constantly. Treating
	// that as a disconnect KILLED and relaunched Chrome, destroying every open tab, then retried the
	// read against a blank browser and reported success. settleProbeFatal already documents this exact
	// string as transient. Match only genuine socket teardown.
	if strings.Contains(lower, "target navigated or closed") {
		return false
	}
	return strings.Contains(lower, "websocket") ||
		strings.Contains(lower, "connection closed") ||
		strings.Contains(lower, "use of closed network connection") ||
		strings.Contains(lower, "connection reset") ||
		strings.Contains(lower, "broken pipe") ||
		strings.Contains(lower, "cdp read error") ||
		strings.Contains(lower, "cdp send failed") ||
		strings.Contains(lower, "connection refused")
}

func isIdempotent(kind ActionKind) bool {
	switch kind {
	// ActionEvaluate is deliberately NOT here: isActuationKind (browser_mode.go) classes it as
	// actuation because arbitrary JS can submit a form or issue a POST, and it is approval-gated
	// as the one RCE-equivalent surface. Auto-re-running it on socket recovery would fire that
	// side effect a SECOND time below the approval layer (the model never chose the retry) --
	// a double-submit with no receipt. A read/observe kind is safe to replay; an actuation kind
	// is not.
	case ActionNavigate, ActionScreenshot, ActionPDF,
		ActionGetCookies, ActionReadPage, ActionGoBack, ActionGoForward, ActionReload:
		return true
	default:
		return false
	}
}

// detectChromium finds Chromium/Chrome on the system.
func detectChromium() string {
	candidates := []string{"chromium", "chromium-browser", "google-chrome", "google-chrome-stable"}
	if runtime.GOOS == "darwin" {
		candidates = append(candidates, "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome")
	}
	if runtime.GOOS == "windows" {
		candidates = append(candidates,
			`C:\Program Files\Google\Chrome\Application\chrome.exe`,
			`C:\Program Files (x86)\Google\Chrome\Application\chrome.exe`,
		)
	}
	for _, c := range candidates {
		if path, err := exec.LookPath(c); err == nil {
			return path
		}
	}
	return ""
}
