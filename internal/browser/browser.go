package browser

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os/exec"
	"sync"

	"roboticus/internal/httpx"

	"github.com/rs/zerolog/log"
)

// Browser defaults.
const (
	DefaultCDPPort          = 9222
	DefaultTimeoutSeconds   = 30
	BackendNativeCDP        = "native_cdp"
	BackendCarbonyl         = "carbonyl"
	BackendAgentBrowser     = "agent_browser"
	BackendAgentBrowserDash = "agent-browser"

	browserUnavailable = "browser backend unavailable"
)

type BackendStatus struct {
	Backend     string `json:"backend"`
	Available   bool   `json:"available"`
	Running     bool   `json:"running"`
	CDPPort     int    `json:"cdp_port,omitempty"`
	LastFailure string `json:"last_failure,omitempty"`
}

// ActionKind enumerates browser actions.
type ActionKind string

const (
	ActionNavigate     ActionKind = "navigate"
	ActionClick        ActionKind = "click"
	ActionType         ActionKind = "type"
	ActionSetFileInput ActionKind = "set_file_input"
	ActionScreenshot   ActionKind = "screenshot"
	ActionPDF          ActionKind = "pdf"
	ActionEvaluate     ActionKind = "evaluate"
	ActionGetCookies   ActionKind = "get_cookies"
	ActionClearCookies ActionKind = "clear_cookies"
	ActionReadPage     ActionKind = "read_page"
	// ActionReadText is the page's PROSE. Separate from ActionReadPage on purpose: "what can I act on"
	// and "what does this say" are different questions, and welding them made every actuation read
	// carry the page's narrative in front of its refs.
	ActionReadText ActionKind = "read_text"
	// ActionListTabs and ActionSwitchTab give the agent TAB AWARENESS. Following a click into a new
	// tab moves the session implicitly; without a way to see the open tabs and choose one, the agent
	// reasons about a page it is not on -- which breaks any workflow spanning two sites.
	ActionListTabs  ActionKind = "list_tabs"
	ActionSwitchTab ActionKind = "switch_tab"
	ActionCloseTab  ActionKind = "close_tab"
	ActionGoBack    ActionKind = "go_back"
	ActionGoForward ActionKind = "go_forward"
	ActionReload    ActionKind = "reload"
)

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
}

// ActionResult contains the outcome of a browser action.
type ActionResult struct {
	Success bool            `json:"success"`
	Action  ActionKind      `json:"action"`
	Error   string          `json:"error,omitempty"`
	Data    json.RawMessage `json:"data,omitempty"`
	// Notices are things the PAGE did on its own initiative that the framework answered
	// for the agent since its last read: an auto-answered JavaScript dialog, a refused
	// download. Reported so a dismissed confirm() is visible rather than presenting as a
	// click that silently did nothing.
	Notices []string `json:"notices,omitempty"`
	// Unconfirmed marks an actuation whose CDP command was delivered to Chrome but whose result
	// was not observed before cancellation/timeout (ErrSentUnconfirmed). The side effect MAY have
	// landed. Distinct from a plain failure: the caller must re-read to check state rather than
	// blindly re-submit, so a weak model does not double-fire a submit.
	Unconfirmed bool `json:"unconfirmed,omitempty"`
}

// PageInfo holds basic page metadata.
type PageInfo struct {
	ID    string `json:"id"`
	URL   string `json:"url"`
	Title string `json:"title"`
}

// ScreenshotResult holds screenshot data.
type ScreenshotResult struct {
	DataBase64 string `json:"data_base64"`
	Format     string `json:"format"`
	Width      int    `json:"width"`
	Height     int    `json:"height"`
}

// PageContent holds extracted page content.
type PageContent struct {
	URL        string `json:"url"`
	Title      string `json:"title"`
	Text       string `json:"text"`
	HTMLLength int    `json:"html_length"`
}

// Browser manages a headless Chromium process and CDP session.
type Browser struct {
	cfg BrowserConfig
	// actionMu is the single-active-holder lock: Start, Execute, and Stop each hold it
	// for their whole duration, so exactly one lifecycle op runs at a time and the shared
	// CDP session is never read (executeAction -> cdp* helpers) while another goroutine
	// mutates it (Start/Stop/recover). Lock order is always actionMu -> mu; the short mu
	// critical sections below exist only for concurrent Status()/IsRunning() readers.
	actionMu sync.Mutex
	mu       sync.Mutex
	process  *exec.Cmd
	backend  Backend
	client   httpx.HTTPDoer
	running  bool
	session  *CdpSession
	lastErr  string
	// nav is the read-first navigation contract: it tracks observed URLs so cdpNavigate can refuse a
	// fabricated deep link. Always constructed; enforcement is gated by cfg.RequireObservedNavigation.
	nav *navProvenance
	// currentTargetID is the CDP target the session is attached to -- the one authoritative tab
	// identity. Tab identity used to be inferred from nav.current() (the URL last NAVIGATED to),
	// which stops matching the live tab after any redirect, pushState or SPA route change: two
	// tabs on one URL were indistinguishable, list_tabs could mark none or several as current, and
	// close_tab could close the session's own target and still report success. Guarded by mu.
	currentTargetID string
	// notices records page-initiated events the framework answered on the agent's behalf
	// (auto-answered JavaScript dialogs, refused downloads). Drained into browser_read_page
	// so they are observed state rather than a silent swallow. Guarded by mu.
	notices []browserNotice
}

// httpGet is a helper that wraps Do() for GET requests (HTTPDoer doesn't have Get).
func (b *Browser) httpGet(url string) (*http.Response, error) {
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	return b.client.Do(req)
}

// Start launches the Chromium process with CDP enabled.
// Start lazily launches/attaches the browser. It is idempotent (a no-op once running)
// and serialized against Execute/Stop by actionMu, so a concurrent turn cannot read the
// CDP session while Start is (re)building it.
func (b *Browser) Start() error {
	b.actionMu.Lock()
	defer b.actionMu.Unlock()
	return b.startLocked()
}

// startLocked is the body of Start; callers MUST hold actionMu (Start and recover do).
func (b *Browser) startLocked() error {
	if b.IsRunning() {
		return nil
	}
	// A misrepresented safety mode must be loud, not silent: warn once per start that "assisted"
	// does not gate anything and has been downgraded to shadow.
	if w := AssistedModeUnavailableWarning(b.cfg.Mode); w != "" {
		log.Warn().Str("configured_mode", b.cfg.Mode).Msg(w)
	}
	// MODE-1: an unrecognized mode string (a typo like "autonomus") silently resolves to shadow, so
	// the operator thinks the agent is actuating while it plans only. Say so loudly at start.
	if w := UnrecognizedModeWarning(b.cfg.Mode); w != "" {
		log.Warn().Str("configured_mode", b.cfg.Mode).Msg(w)
	}
	if b.cfg.Backend != BackendNativeCDP {
		if b.backend == nil || !b.backend.IsAvailable() {
			err := b.unsupportedBackendError()
			b.setState(false, nil, err.Error())
			return err
		}
		b.setState(true, nil, "")
		log.Info().Str("backend", b.cfg.Backend).Msg("browser external backend ready")
		return nil
	}

	execPath := b.cfg.ExecutablePath
	if execPath == "" {
		execPath = detectChromium()
	}
	if execPath == "" {
		return fmt.Errorf("browser: chromium not found")
	}

	// Connect-or-launch: if the CDP port is ALREADY serving, it is a prior browser or a crashed daemon's
	// orphaned Chrome. If our ownership marker confirms WE launched it (our dedicated profile), ADOPT it
	// instead of refusing: a daemon restart then reuses the already-running, already-logged-in browser
	// (login preserved) rather than failing to bind the port. We did NOT spawn it, so b.process stays nil
	// and Stop() will never kill it, so it persists for the next daemon (that persistence IS the reuse).
	// An endpoint WITHOUT our marker is still refused (QA-2): adopting it would let us drive, and later
	// misattribute, an unknown browser.
	if b.cdpEndpointResponds() {
		if !b.ownsRunningCDPEndpoint() {
			return fmt.Errorf("browser: CDP port %d is already serving a browser this daemon did not launch; stop it before starting", b.cfg.CDPPort)
		}
		if err := b.connectRunningCDP(); err != nil {
			return fmt.Errorf("browser: adopt running CDP endpoint on port %d: %w", b.cfg.CDPPort, err)
		}
		log.Info().Int("port", b.cfg.CDPPort).Msg("browser adopted an existing CDP endpoint (login preserved across restart)")
		return nil
	}

	args := []string{
		fmt.Sprintf("--remote-debugging-port=%d", b.cfg.CDPPort),
		"--no-first-run",
		"--no-default-browser-check",
		"--disable-background-networking",
		"--disable-sync",
	}
	if b.cfg.ProfileDir != "" {
		args = append(args, "--user-data-dir="+b.cfg.ProfileDir)
	}
	if b.cfg.Headless {
		args = append(args, "--headless=new")
	}

	proc := exec.Command(execPath, args...)
	if b.cfg.Sandbox != nil {
		b.cfg.Sandbox(proc)
	}
	if err := proc.Start(); err != nil {
		return fmt.Errorf("browser: start: %w", err)
	}
	b.process = proc

	// Wait for CDP to be ready. A freshly spawned Chrome — especially a non-headless cold start on
	// macOS (app launch + window server) — routinely needs more than a few seconds to expose its
	// CDP endpoint. A hardcoded 5s here made Start kill a browser that HAD in fact launched
	// ("CDP not ready: timeout waiting for CDP"), so use the configured browser timeout with a
	// floor instead of a magic number.
	if err := b.waitForCDP(b.cdpReadyTimeout()); err != nil {
		_ = proc.Process.Kill()
		return fmt.Errorf("browser: CDP not ready: %w", err)
	}

	// Connect the CDP WebSocket session to the first page target. A failure here is
	// FATAL to Start (kill the process, return the error) rather than swallowed: leaving
	// running=true with a nil session wedged the browser permanently, because a later
	// Start() short-circuits on running and never retries the connect (no-silent-failure).
	if err := b.connectRunningCDP(); err != nil {
		_ = proc.Process.Kill()
		b.process = nil
		return fmt.Errorf("browser: %w", err)
	}

	// Record that we own this endpoint so a later daemon restart adopts it (login preserved) instead of
	// refusing the still-running orphan, and WHICH process it is so a Chrome that outlives this daemon
	// can be found by PID rather than by probing whatever holds the port.
	b.writeCdpOwnerMarker(proc.Process.Pid, execPath)

	log.Info().Int("port", b.cfg.CDPPort).Msg("browser started")
	return nil
}

// Stop terminates the browser process. Serialized against Start/Execute by actionMu so
// shutdown waits for any in-flight action instead of racing its CDP session.
func (b *Browser) Stop() error {
	b.actionMu.Lock()
	defer b.actionMu.Unlock()
	return b.stopLocked()
}

// stopLocked is the body of Stop; callers MUST hold actionMu (Stop and recover do).
func (b *Browser) stopLocked() error {
	if !b.IsRunning() {
		return nil
	}
	if b.cfg.Backend != BackendNativeCDP {
		b.mu.Lock()
		b.running = false
		b.mu.Unlock()
		log.Info().Str("backend", b.cfg.Backend).Msg("browser external backend stopped")
		return nil
	}

	b.mu.Lock()
	sess := b.session
	proc := b.process
	b.session = nil
	b.running = false
	b.mu.Unlock()

	if sess != nil {
		sess.Close()
	}
	if proc != nil && proc.Process != nil {
		_ = proc.Process.Kill()
		_ = proc.Wait()
	}
	log.Info().Msg("browser stopped")
	return nil
}

// setState atomically publishes the running flag, session pointer, and last error for
// concurrent Status()/IsRunning() readers. Callers hold actionMu; this only guards the
// short field window against the mu-only readers.
func (b *Browser) setState(running bool, sess *CdpSession, lastErr string) {
	b.mu.Lock()
	b.running = running
	b.session = sess
	b.lastErr = lastErr
	b.mu.Unlock()
}

// IsRunning returns whether the browser is active.
func (b *Browser) IsRunning() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.running
}

// CDPPort returns the configured CDP port.
func (b *Browser) CDPPort() int {
	return b.cfg.CDPPort
}

func (b *Browser) BackendName() string {
	return b.cfg.Backend
}

func (b *Browser) Status() BackendStatus {
	// Nil-receiver safe: ServerState.Browser is a concrete *Browser, so a disabled
	// runtime reaches the always-registered status route as a typed-nil (#15). Report
	// disabled instead of dereferencing nil.
	if b == nil {
		return BackendStatus{Backend: "disabled"}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	available := b.cfg.Backend == BackendNativeCDP || (b.backend != nil && b.backend.IsAvailable())
	return BackendStatus{
		Backend:     b.cfg.Backend,
		Available:   available,
		Running:     b.running,
		CDPPort:     b.cfg.CDPPort,
		LastFailure: b.lastErr,
	}
}

// Execute performs a browser action via CDP. It holds actionMu for the whole action so
// the shared CDP session cannot be torn down (Stop/recover) mid-action by a concurrent
// turn, and so two turns cannot interleave CDP commands on the one shared page.
func (b *Browser) Execute(ctx context.Context, action *BrowserAction) ActionResult {
	b.actionMu.Lock()
	defer b.actionMu.Unlock()

	b.mu.Lock()
	running := b.running
	backend := b.backend
	b.mu.Unlock()

	// CODE-ENFORCED shadow mode at the single actuation chokepoint. In shadow (the default, and the
	// fail-closed resolution of any unknown/unset mode) the framework REFUSES to actuate: a form
	// submit, a portal filing, a keystroke into a field — any state-mutating action — is STAGED, not
	// executed, so a prompt-injection or a model slip cannot take an irreversible real-world action.
	// Read/observe actions still run so the agent can navigate and plan. This is not model-trusted.
	//
	// Checked BEFORE input validation on purpose: in shadow mode the only true statement about an
	// actuation is that shadow refused it. Letting an input-shape complaint answer first would report
	// a lesser reason for the refusal, and would advise a different tool that shadow mode also refuses.
	if NormalizeMode(b.cfg.Mode) == ModeShadow && isActuationKind(action.Kind) {
		return ActionResult{
			Action:  action.Kind,
			Success: false,
			Error:   fmt.Sprintf("shadow mode: %q is plan-only and was STAGED, not executed. Record the intended action in your plan; the operator must set browser.mode to \"autonomous\" to actuate.", action.Kind),
		}
	}

	// Fail-closed input validation for EVERY backend, before any dispatch.
	if err := validateAction(action); err != nil {
		b.mu.Lock()
		b.lastErr = err.Error()
		b.mu.Unlock()
		return ActionResult{Action: action.Kind, Success: false, Error: err.Error()}
	}

	if b.cfg.Backend != BackendNativeCDP {
		if backend == nil || !backend.IsAvailable() {
			err := b.unsupportedBackendError()
			b.mu.Lock()
			b.lastErr = err.Error()
			b.mu.Unlock()
			return ActionResult{Action: action.Kind, Success: false, Error: err.Error()}
		}
		if !running {
			return ActionResult{Action: action.Kind, Success: false, Error: "browser not running"}
		}
		result := backend.Execute(ctx, action)
		if !result.Success && result.Error != "" {
			b.mu.Lock()
			b.lastErr = result.Error
			b.mu.Unlock()
		}
		return result
	}
	if !running {
		return ActionResult{
			Action:  action.Kind,
			Success: false,
			Error:   "browser not running",
		}
	}

	// Snapshot open tabs before any action that can open a window, so a window the page
	// opens in response can be detected and followed below.
	var targetsBefore map[string]struct{}
	if canOpenWindow(action.Kind) {
		targetsBefore = b.pageTargetIDs()
	}

	result := b.executeAction(ctx, action)

	// Session recovery for idempotent actions.
	if !result.Success && isRecoverable(result.Error) && isIdempotent(action.Kind) {
		log.Debug().Str("action", string(action.Kind)).Msg("browser: attempting recovery")
		if err := b.recover(); err == nil {
			result = b.executeAction(ctx, action)
		}
	}

	// Follow a window the action opened -- a new TAB or a POPUP (both are page targets):
	// example-target.test "Quick submit" opens the record form in a new tab, and OAuth/SSO login
	// flows open popups. Without this the session stays pinned to the old page and every
	// later read is blind to the flow that actually opened, so the action reads as a
	// silent no-op. Applies to every window-opening action, not clicks alone: a popup is
	// just as easily raised by an Enter keypress or page script.
	if targetsBefore != nil && result.Success {
		b.followNewTab(ctx, targetsBefore)
	}

	return result
}

// canOpenWindow reports whether an action can cause the page to open a new tab or
// popup. Pure reads (read_page, screenshot, cookie reads) cannot, so they skip the
// target diff and pay nothing for it.
func canOpenWindow(k ActionKind) bool {
	switch k {
	case ActionClick, ActionType, ActionEvaluate, ActionSetFileInput, ActionNavigate:
		return true
	default:
		return false
	}
}

func (b *Browser) unsupportedBackendError() error {
	switch b.cfg.Backend {
	case BackendCarbonyl:
		return fmt.Errorf("%s: carbonyl executable not available", browserUnavailable)
	case BackendAgentBrowser:
		return fmt.Errorf("%s: agent-browser adapter is not configured", browserUnavailable)
	default:
		return fmt.Errorf("%s: %s", browserUnavailable, b.cfg.Backend)
	}
}

func (b *Browser) executeAction(ctx context.Context, action *BrowserAction) ActionResult {
	// CDP command dispatch.
	switch action.Kind {
	case ActionNavigate:
		return b.cdpNavigate(ctx, action.URL)
	case ActionEvaluate:
		return b.cdpEvaluate(ctx, action.Script)
	case ActionScreenshot:
		return b.cdpScreenshot(ctx)
	case ActionReadPage:
		return b.cdpReadPage(ctx)
	case ActionGoBack:
		return b.cdpSimpleCommand(ctx, "Page.goBack", action.Kind)
	case ActionGoForward:
		return b.cdpSimpleCommand(ctx, "Page.goForward", action.Kind)
	case ActionReload:
		return b.cdpSimpleCommand(ctx, "Page.reload", action.Kind)
	case ActionGetCookies:
		return b.cdpGetCookies(ctx)
	case ActionClearCookies:
		return b.cdpSimpleCommand(ctx, "Network.clearBrowserCookies", action.Kind)
	case ActionClick:
		return b.cdpClick(ctx, action)
	case ActionType:
		return b.cdpType(ctx, action)
	case ActionSetFileInput:
		return b.cdpSetFileInput(ctx, action)
	case ActionReadText:
		return b.cdpReadText(ctx)
	case ActionListTabs:
		return b.cdpListTabs(ctx)
	case ActionSwitchTab:
		return b.cdpSwitchTab(ctx, action)
	case ActionCloseTab:
		return b.cdpCloseTab(ctx, action)
	default:
		return ActionResult{Action: action.Kind, Error: "unknown action"}
	}
}
