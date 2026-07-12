package browser

import (
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

// ClassifyNavigateHost reports whether a navigation URL targets an internal, loopback,
// link-local, or cloud-metadata host. The swarm chose warn-not-block (D3): the web-workflow
// use case deliberately targets localhost/RFC1918 internal apps, so a hard deny-list would
// break the product. Instead the navigate tool records a loud diagnostic when it reaches an
// internal host — preserving intentional internal navigation while flagging SSRF-shaped hits
// (e.g. 169.254.169.254 metadata) for the RCA trail. A non-internal or unparseable host
// returns (false, ""); DNS-rebinding is out of scope for a warn-only guard.
func ClassifyNavigateHost(rawURL string) (internal bool, reason string) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Host == "" {
		return false, ""
	}
	host := strings.ToLower(u.Hostname())
	switch host {
	case "169.254.169.254", "metadata.google.internal", "metadata":
		return true, "cloud metadata endpoint"
	case "localhost", "localhost.localdomain":
		return true, "loopback host"
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return false, ""
	}
	switch {
	case ip.IsLoopback():
		return true, "loopback address"
	case ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast():
		return true, "link-local address"
	case ip.IsPrivate():
		return true, "private (RFC1918/ULA) address"
	case ip.IsUnspecified():
		return true, "unspecified address"
	}
	return false, ""
}

// blockedSchemes lists URL schemes that must not be navigated to.
var blockedSchemes = []string{
	"file",
	"javascript",
	"data",
	"ftp",
	"chrome",
	"chrome-extension",
	"about",
	"blob",
}

// isSchemeAllowed returns true if the URL does not use a blocked scheme.
func isSchemeAllowed(url string) bool {
	lower := strings.ToLower(strings.TrimSpace(url))
	for _, scheme := range blockedSchemes {
		prefix := scheme + ":"
		if strings.HasPrefix(lower, prefix) {
			return false
		}
	}
	return true
}

// Selector and expression length limits.
const (
	MaxSelectorLength   = 500
	MaxExpressionLength = 100_000
)

// validateSelector checks a CSS selector for safety.
// It rejects selectors that are too long or contain curly braces (potential injection).
func validateSelector(sel string) error {
	if len(sel) > MaxSelectorLength {
		return fmt.Errorf("browser: selector exceeds maximum length of %d characters", MaxSelectorLength)
	}
	if strings.ContainsAny(sel, "{}") {
		return fmt.Errorf("browser: selector must not contain curly braces")
	}
	return nil
}

// validateExpression checks a JavaScript expression for safety.
// It rejects expressions that exceed the maximum length.
func validateExpression(expr string) error {
	if len(expr) > MaxExpressionLength {
		return fmt.Errorf("browser: expression exceeds maximum length of %d characters", MaxExpressionLength)
	}
	return nil
}

// validateAction runs the per-action input guards before an action is dispatched to ANY
// backend: navigation scheme allow-list (blocks file://javascript://data:// etc.),
// selector safety (length + no curly-brace injection into the click/type JS), and
// expression length. These guards existed but were never wired into the action path, so
// every caller — /api/browser/action today, agent tools next — accepted unvalidated
// input. Gating in Execute (not just the native-CDP branch) covers every backend.
func validateAction(action *BrowserAction) error {
	if action == nil {
		return fmt.Errorf("browser: nil action")
	}
	switch action.Kind {
	case ActionNavigate:
		if !isSchemeAllowed(action.URL) {
			return fmt.Errorf("browser: navigation blocked (disallowed scheme): %q", action.URL)
		}
	case ActionEvaluate:
		return validateExpression(action.Script)
	case ActionClick, ActionType:
		return validateSelector(action.Selector)
	case ActionSetFileInput:
		if err := validateSelector(action.Selector); err != nil {
			return err
		}
		return validateFileInputPaths(action.Files)
	}
	return nil
}

// validateFileInputPaths guards the files handed to a file <input>: at least one, each an
// absolute path to an existing regular file. This bounds a file-upload action to real local files
// (no directories, no relative-path ambiguity) before it reaches privileged CDP.
func validateFileInputPaths(files []string) error {
	if len(files) == 0 {
		return fmt.Errorf("browser: set_file_input requires at least one file path")
	}
	for _, f := range files {
		if !filepath.IsAbs(f) {
			return fmt.Errorf("browser: file input path must be absolute: %q", f)
		}
		info, err := os.Stat(f)
		if err != nil {
			return fmt.Errorf("browser: file input path not accessible: %q: %w", f, err)
		}
		if info.IsDir() {
			return fmt.Errorf("browser: file input path is a directory, not a file: %q", f)
		}
	}
	return nil
}
