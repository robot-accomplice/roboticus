package browser

// The action type lives in its own file because browser.go is at the oversized-file
// ratchet's frozen ceiling, and a file past the cap may not grow. Raising the ratchet
// instead of splitting would be a lie in the same commit that claims the fix.

// BrowserAction represents an action to perform in the browser.
type BrowserAction struct {
	Kind ActionKind `json:"kind"`
	URL  string     `json:"url,omitempty"`
	// Ref is a stable element reference from a prior browser_read_page (data-rbt-ref value).
	// When set it takes precedence over Selector and resolves to [data-rbt-ref="<ref>"], so the
	// agent targets a REAL element it observed instead of authoring (guessing) a CSS selector.
	Ref      string `json:"ref,omitempty"`
	Selector string `json:"selector,omitempty"`
	Text     string `json:"text,omitempty"`
	Script   string `json:"script,omitempty"`
	// Files are absolute local paths set on a file <input> for ActionSetFileInput. Page JS
	// cannot set input.files (browser security), so this routes through privileged CDP.
	Files []string `json:"files,omitempty"`
	// Target selects a tab for ActionSwitchTab: an index from list_tabs, or a URL substring.
	Target string `json:"target,omitempty"`
	// ExpectOrigin, when set on ActionType, asserts the document's own location.origin
	// INSIDE the injected script, immediately before the value is written.
	//
	// It exists because a caller cannot safely check the origin beforehand. Browser.CurrentURL
	// is a CACHED value, written only by agent-initiated navigation (cdpNavigate,
	// recordFromReadResult, attachToTarget); this tree subscribes to no CDP navigation event,
	// so a page that moves ITSELF -- a 302 after a form post, a meta refresh, location.href, an
	// SSO handoff, a compromised third-party script -- leaves that cache naming the previous
	// page indefinitely. A credential gate denominated in it therefore validates the OLD origin
	// while the value lands on the NEW one, and the audit row records the old one too.
	//
	// Checking in-page closes that window: there is no gap between the assertion and the write
	// for a navigation to occur in.
	ExpectOrigin string `json:"expect_origin,omitempty"`
}
