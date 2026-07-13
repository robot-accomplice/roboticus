package browser

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/rs/zerolog/log"

	"roboticus/internal/core"
	"roboticus/internal/httpx"
)

// Browser defaults.
const (
	DefaultCDPPort          = 9222
	DefaultTimeoutSeconds   = 30
	BackendNativeCDP        = core.DefaultBrowserBackend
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
	ActionGoBack       ActionKind = "go_back"
	ActionGoForward    ActionKind = "go_forward"
	ActionReload       ActionKind = "reload"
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
}

// ActionResult contains the outcome of a browser action.
type ActionResult struct {
	Success bool            `json:"success"`
	Action  ActionKind      `json:"action"`
	Error   string          `json:"error,omitempty"`
	Data    json.RawMessage `json:"data,omitempty"`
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
}

// NewBrowser creates a browser automation instance.
func NewBrowser(cfg BrowserConfig) *Browser {
	return NewBrowserWithHTTP(cfg, nil)
}

// NewBrowserWithHTTP creates a browser with an injected HTTP client.
func NewBrowserWithHTTP(cfg BrowserConfig, httpClient httpx.HTTPDoer) *Browser {
	cfg.Backend = normalizeBackend(cfg.Backend)
	if cfg.CDPPort == 0 {
		cfg.CDPPort = DefaultCDPPort
	}
	if cfg.TimeoutSeconds == 0 {
		cfg.TimeoutSeconds = DefaultTimeoutSeconds
	}
	if httpClient == nil {
		httpClient = &http.Client{
			Timeout: time.Duration(cfg.TimeoutSeconds) * time.Second,
		}
	}
	b := &Browser{
		cfg:    cfg,
		client: httpClient,
	}
	switch cfg.Backend {
	case BackendCarbonyl:
		b.backend = NewCarbonylBackend(CarbonylConfig{
			BinaryPath:     cfg.CarbonylPath,
			ExtraArgs:      strings.Fields(cfg.CarbonylArgs),
			TimeoutSeconds: cfg.TimeoutSeconds,
			Sandbox:        cfg.Sandbox,
		})
	case BackendAgentBrowser:
		b.backend = NewAgentBrowserBackend(AgentBrowserConfig{
			BinaryPath:     cfg.ExecutablePath,
			TimeoutSeconds: cfg.TimeoutSeconds,
		})
	}
	return b
}

func normalizeBackend(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", BackendNativeCDP:
		return BackendNativeCDP
	case BackendCarbonyl:
		return BackendCarbonyl
	case BackendAgentBrowser, BackendAgentBrowserDash:
		return BackendAgentBrowser
	default:
		return strings.ToLower(strings.TrimSpace(raw))
	}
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

	// Correct-attach guard (QA-2): if the CDP port is ALREADY serving, a prior browser or a crashed
	// daemon's orphaned Chrome owns it. Spawning ours now would fail to bind --remote-debugging-port,
	// yet waitForCDP/FindPageTarget would still find the pre-existing endpoint and silently attach to
	// that UNRELATED browser — after which Stop() kills the wrong (our) process and leaks the orphan.
	// Refuse loudly instead of attaching to an unknown browser (single-instance discipline, fail-loud).
	if b.cdpEndpointResponds() {
		return fmt.Errorf("browser: CDP port %d is already serving; a prior browser or an orphaned daemon may be running; stop it before starting", b.cfg.CDPPort)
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
	target, err := FindPageTarget(b.cdpURL(""))
	if err != nil {
		_ = proc.Process.Kill()
		return fmt.Errorf("browser: find page target: %w", err)
	}
	if target.WebSocketDebuggerURL == "" {
		_ = proc.Process.Kill()
		return fmt.Errorf("browser: no debuggable page target")
	}
	timeout := time.Duration(b.cfg.TimeoutSeconds) * time.Second
	sess, sessErr := ConnectCdp(context.Background(), target.WebSocketDebuggerURL, timeout)
	if sessErr != nil {
		_ = proc.Process.Kill()
		return fmt.Errorf("browser: connect CDP session: %w", sessErr)
	}

	// Live session established: publish state only now, so running implies a usable session.
	b.setState(true, sess, "")

	// Enable required domains (non-fatal; some may be optional).
	ctx := context.Background()
	if _, err := sess.SendCommand(ctx, "Page.enable", nil); err != nil {
		log.Warn().Err(err).Msg("browser: failed to enable Page domain")
	}
	if _, err := sess.SendCommand(ctx, "Runtime.enable", nil); err != nil {
		log.Warn().Err(err).Msg("browser: failed to enable Runtime domain")
	}
	if _, err := sess.SendCommand(ctx, "Network.enable", nil); err != nil {
		log.Warn().Err(err).Msg("browser: failed to enable Network domain")
	}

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

	// Fail-closed input validation for EVERY backend, before any dispatch.
	if err := validateAction(action); err != nil {
		b.mu.Lock()
		b.lastErr = err.Error()
		b.mu.Unlock()
		return ActionResult{Action: action.Kind, Success: false, Error: err.Error()}
	}

	// CODE-ENFORCED shadow mode at the single actuation chokepoint. In shadow (the default, and the
	// fail-closed resolution of any unknown/unset mode) the framework REFUSES to actuate: a form
	// submit, a portal filing, a keystroke into a field — any state-mutating action — is STAGED, not
	// executed, so a prompt-injection or a model slip cannot take an irreversible real-world action.
	// Read/observe actions still run so the agent can navigate and plan. This is not model-trusted.
	if NormalizeMode(b.cfg.Mode) == ModeShadow && isActuationKind(action.Kind) {
		return ActionResult{
			Action:  action.Kind,
			Success: false,
			Error:   fmt.Sprintf("shadow mode: %q is plan-only and was STAGED, not executed. Record the intended action in your plan; the operator must promote the browser execution mode to assisted or autonomous to actuate.", action.Kind),
		}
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

	result := b.executeAction(ctx, action)

	// Session recovery for idempotent actions.
	if !result.Success && isRecoverable(result.Error) && isIdempotent(action.Kind) {
		log.Debug().Str("action", string(action.Kind)).Msg("browser: attempting recovery")
		if err := b.recover(); err == nil {
			result = b.executeAction(ctx, action)
		}
	}

	return result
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
	default:
		return ActionResult{Action: action.Kind, Error: "unknown action"}
	}
}
