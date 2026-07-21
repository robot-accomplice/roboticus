package browser

import (
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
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

// validateRefOrSelector enforces that a click/type/set-file action targets EXACTLY ONE of a
// read_page ref (preferred) or a raw CSS selector (fallback), and validates whichever is present.
func validateRefOrSelector(action *BrowserAction) error {
	hasRef := strings.TrimSpace(action.Ref) != ""
	hasSel := strings.TrimSpace(action.Selector) != ""
	if hasRef == hasSel {
		return fmt.Errorf("browser: provide exactly one of ref or selector")
	}
	if hasRef {
		return validateRef(action.Ref)
	}
	return validateSelector(action.Selector)
}

// validateRef bounds a stable element ref to a short alphanumeric/underscore token, so it can be
// safely interpolated into the [data-rbt-ref="..."] attribute selector with no injection surface.
func validateRef(ref string) error {
	if len(ref) == 0 || len(ref) > 32 {
		return fmt.Errorf("browser: invalid ref length (expected a short token from browser_read_page)")
	}
	for _, r := range ref {
		isAlnum := r == '_' || (r >= '0' && r <= '9') || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')
		if !isAlnum {
			return fmt.Errorf("browser: invalid ref %q (alphanumeric/underscore only, from browser_read_page)", ref)
		}
	}
	return nil
}

// validateExpression checks a JavaScript expression for safety.
// It rejects expressions that exceed the maximum length.
// actuationInEvaluate matches JavaScript that ACTS on the page instead of reading it:
// invoking click/submit/dispatchEvent, or ASSIGNING to value/checked/selectedIndex.
// Assignment only -- `return el.value` is a read and must stay allowed, so the pattern
// requires a single `=` not followed by another (excluding == and ===).
// Network mutation is the most direct irreversible action available to page JS -- a single
// authenticated POST commits an order, a transfer, a filing -- and it looks nothing like a
// DOM write, so the element-mutation patterns above never saw it.
var actuationInEvaluate = regexp.MustCompile(
	`\.(click|submit|requestSubmit|dispatchEvent)\s*\(` + // element actuation
		`|\.(value|checked|selectedIndex)\s*=[^=]` + // element mutation (assignment, not ==)
		`|\bfetch\s*\(` + // network mutation
		`|\bXMLHttpRequest\b` +
		`|\bsendBeacon\s*\(` +
		`|\bsubmit\s*\(\s*\)`) // form.submit() reached via a local alias

// credentialReadInEvaluate matches reads of the browser's credential stores. A cookie value is
// a session credential REGARDLESS of its name, so name-keyed redaction cannot catch it once it
// is a bare string: `document.cookie` returns "li_at=AQED...; _gh_sess=..." which no
// name-pattern matches. Left alone it lands verbatim in model context, the persisted
// transcript, and whatever provider serves the turn -- letting an injected page exfiltrate a
// live session by asking the agent to "check your cookies". Blocking the read is the fix;
// scrubbing arbitrary output afterwards is not winnable.
var credentialReadInEvaluate = regexp.MustCompile(`\bdocument\s*\.\s*cookie\b|\blocalStorage\b|\bsessionStorage\b|\bindexedDB\b`)

func validateExpression(expr string) error {
	if len(expr) > MaxExpressionLength {
		return fmt.Errorf("browser: expression exceeds maximum length of %d characters", MaxExpressionLength)
	}
	if m := credentialReadInEvaluate.FindString(expr); m != "" {
		return fmt.Errorf("browser: refusing to read the browser's credential store via evaluate "+
			"(found %q). Cookie and web-storage values are live session credentials regardless of their "+
			"names, so reading them would place the operator's logged-in session into model context and "+
			"the transcript. Nothing about a page's content requires them: read the page with "+
			"browser_read_page instead", strings.TrimSpace(m))
	}
	// Refuse actuation through evaluate, and say why. This is not style policing: acting
	// through raw JS bypasses the machinery that makes an action actually land. A JS
	// .click() is an UNTRUSTED event that many real controls ignore outright (example-target.test
	// "Quick submit" among them), it skips following a click into a new tab, and it leaves
	// no actuation receipt -- so it tends to silently do nothing while reporting success.
	// The refusal names the tool to use instead, so it teaches rather than merely blocks.
	//
	// SCOPE, stated honestly: this is a STEERING CURB over arbitrary JavaScript, NOT a security
	// boundary, and must never be documented as one. A denylist cannot contain a Turing-complete
	// input: el["cli"+"ck"](), Reflect.set, a prototype descriptor's setter and many other
	// spellings walk straight past it. The real boundary is the execution mode enforced at
	// Browser.Execute, which refuses ActionEvaluate wholesale outside autonomous. Widening this
	// pattern buys better steering, never containment.
	if m := actuationInEvaluate.FindString(expr); m != "" {
		return fmt.Errorf("browser: browser_evaluate reads page state, it does not act on it "+
			"(found %q). A JavaScript click is an untrusted event that many controls ignore, and acting "+
			"this way also skips new-tab following and the actuation receipt trail. Call browser_read_page, "+
			"then browser_click / browser_type / browser_set_file_input with the element's ref",
			strings.TrimSpace(m))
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
		return validateRefOrSelector(action)
	case ActionSetFileInput:
		if err := validateRefOrSelector(action); err != nil {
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
