package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/rs/zerolog/log"

	"roboticus/internal/browser"
	"roboticus/internal/textutil"
)

// maxBrowserOutputChars caps the text a browser read/eval tool injects into the model's
// context. The native CDP read_page/evaluate return the whole document.body.innerText (and
// the raw Runtime.evaluate envelope), which is unbounded — dumping it verbatim bloats context
// and degrades answer fidelity. Truncate with a visible marker instead.
const maxBrowserOutputChars = 20000

// clampBrowserOutput truncates oversized tool output, appending a byte-count marker so the
// truncation is visible (never a silent drop) to both the model and the transcript.
func clampBrowserOutput(s string) string {
	if len(s) <= maxBrowserOutputChars {
		return s
	}
	return textutil.TruncateBytes(s, maxBrowserOutputChars) + fmt.Sprintf("\n… [truncated %d bytes]", len(s)-maxBrowserOutputChars)
}

// scrubBrowserData is the key-safety pass for untrusted browser output (read_page / evaluate):
// it redacts credentials from the page content BEFORE truncation (so a secret can't be split
// across the cut) and returns the redacted Output (clamped) and Metadata (unclamped) plus the
// redaction-rule hits, so an operator's own secrets and page-exposed tokens never reach the model
// context, logs, or transcript. Redaction runs on the full data first, then the size clamp.
func scrubBrowserData(data []byte) (output string, metadata json.RawMessage, hits []string) {
	red, hits := RedactSecrets(string(data))
	meta := json.RawMessage(red)
	// Defense in depth: keyword/value redactions preserve JSON, but if any redaction left the
	// Metadata non-JSON, do NOT ship an invalid json.RawMessage (it breaks downstream Unmarshal in
	// replay-fingerprint / RCA). Fall back to a valid placeholder; the Output still carries the text.
	if !json.Valid(meta) {
		meta = json.RawMessage(`{"redacted":true}`)
	}
	return clampBrowserOutput(red), meta, hits
}

// scrubBrowserDataAsPage is scrubBrowserData for the READ_PAGE payload specifically: same redaction
// invariant (redact the whole document first, so a secret cannot be split across a cut or reordered
// out of the redactor's reach), but the model-facing Output is then rendered by salience instead of
// cut blind at a byte offset.
//
// The blind cut was wrong in three ways at once for this payload: it dropped in DOM order, so the
// controls that gate progress went first on any long page; it severed a JSON document mid-structure,
// so the model read something that does not parse; and it paid ~60 bytes of envelope per element for
// what renders in about 25. Metadata keeps the full, valid, redacted JSON for machine consumers.
//
// A payload that is not a page read (browser_evaluate shares this scrub path) falls back to the
// original clamp untouched.
func scrubBrowserDataAsPage(data []byte) (output string, metadata json.RawMessage, hits []string) {
	red, hits := RedactSecrets(string(data))
	meta := json.RawMessage(red)
	if !json.Valid(meta) {
		meta = json.RawMessage(`{"redacted":true}`)
	}
	if shaped, ok := browser.ShapeReadPageForModel([]byte(red), maxBrowserOutputChars); ok {
		return shaped, meta, hits
	}
	return clampBrowserOutput(red), meta, hits
}

// BrowserActuator is the managed browser the native web-actuation tools drive: the
// daemon injects a shared, lazily-started browser (operator-detected Chrome over CDP)
// so the agent can actuate the web WITHOUT the external Playwright MCP. A nil actuator
// disables the browser_* tools gracefully (a clear message, not an error) so a build or
// config without a browser degrades cleanly. Input is validated inside browser.Execute
// (scheme/selector/expression guards), so these wrappers stay thin.
type BrowserActuator interface {
	// Start lazily launches/attaches the browser; it is idempotent (a no-op once running).
	Start() error
	Execute(ctx context.Context, action *browser.BrowserAction) browser.ActionResult
	// CurrentRefs returns the live element-ref set from the latest browser_read_page (nil if none read
	// since the last navigation), so the actuation tool-call decode can be shaped to real refs.
	CurrentRefs() []string
	// CurrentURL returns the normalized page the agent is on ("" before any navigation). It is the
	// actuation ledger's page key: a terminal outcome is a fact about a PAGE. Without it this layer
	// could not name the page it was acting on, which is why the ledger sat built-but-unwired.
	CurrentURL() string
}

// runBrowserAction lazy-starts the injected browser and runs one action, centralizing
// the nil-actuator graceful degrade and the start/failure handling. Returns an "early"
// *Result when the tool should short-circuit (no browser, start failed, action failed);
// otherwise returns the successful ActionResult for the caller to render.
func runBrowserAction(ctx context.Context, tctx *Context, action *browser.BrowserAction) (browser.ActionResult, *Result) {
	if tctx == nil || tctx.Browser == nil {
		return browser.ActionResult{}, &Result{
			Output:  "Native browser actuation is not available: no managed browser is configured on this instance.",
			Source:  "builtin",
			Outcome: OutcomeFailed,
		}
	}
	if err := tctx.Browser.Start(); err != nil {
		return browser.ActionResult{}, &Result{Output: "The browser could not start: " + err.Error(), Source: "builtin", Outcome: OutcomeFailed}
	}
	res := tctx.Browser.Execute(ctx, action)
	recordActuationOutcome(ctx, tctx, action, res)
	// A delivered-but-unconfirmed actuation (CANCEL-1) is NOT a failure and must not be framed as
	// one: it may have taken effect, so "Browser action failed" would pull a weak model to re-click
	// and double-fire a submit, and would misrecord the state. res.Error already carries the "may
	// have taken effect; read the page" instruction; keep the resolved-target audit (res.Data, folded
	// into the durable output via describeClickAudit) as the RCA evidence for a possibly-real action.
	if res.Unconfirmed {
		out := res.Error + describeClickAudit(res.Data)
		if rp := captureActuationReceipt(ctx, tctx, "unconfirmed-"+string(action.Kind)); rp != "" {
			out += "\nReceipt saved: " + rp
		}
		return res, &Result{Output: out, Source: "builtin", Outcome: OutcomeUnconfirmed, Metadata: res.Data}
	}
	if !res.Success {
		// The browser layer KNOWS (ActionResult.Success). Report it structurally instead of only in
		// prose: this is the site that used to destroy the fact. Returning a Go error here is not an
		// option -- the dispatcher would replace the Output below, and the freshly re-read page in it
		// is exactly what lets the agent re-target on the next turn.
		out := "Browser action failed: " + res.Error
		// A stale-ref recovery attaches the freshly re-read page; surface it (redacted) so the agent can
		// re-target a CURRENT ref in its next action instead of spending a separate browser_read_page turn.
		if len(res.Data) > 0 {
			if rendered, _, _ := scrubBrowserData(res.Data); strings.TrimSpace(rendered) != "" {
				out += "\n" + rendered
			}
		}
		// Capture the FAILURE too. This early-return is why the receipt machinery was failure-blind:
		// all three consequential call sites (navigate, click, set_file_input) capture their receipt
		// AFTER this point, so a mechanical failure -- a stale ref, a CDP error, a timeout -- returned
		// here and produced no evidence at all. The one case where a reviewer most needs to see the
		// page is the one we did not photograph.
		//
		// That is not academic: the frame that proved the agent had fabricated a filed record was
		// captured only incidentally, by a click that happened to succeed. Had the decisive action
		// failed mechanically, there would have been nothing to look at.
		//
		// Tagged "failed-" so the filename alone flags it as failure evidence.
		if rp := captureActuationReceipt(ctx, tctx, "failed-"+string(action.Kind)); rp != "" {
			out += "\nReceipt saved: " + rp
		}
		return res, &Result{Output: out, Source: "builtin", Outcome: OutcomeFailed}
	}
	return res, nil
}

// --- browser_navigate (read-tier) ------------------------------------------------

type BrowserNavigateTool struct{}

func (t *BrowserNavigateTool) Name() string { return toolNameBrowserNavigate }
func (t *BrowserNavigateTool) Description() string {
	return "Navigate the managed browser to an http/https URL and load the page. Use browser_read_page or browser_screenshot afterwards to observe the result."
}
func (t *BrowserNavigateTool) Risk() RiskLevel { return RiskCaution }
func (t *BrowserNavigateTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"url":{"type":"string","description":"Absolute http/https URL to navigate to."}},"required":["url"]}`)
}
func (t *BrowserNavigateTool) Execute(ctx context.Context, params string, tctx *Context) (*Result, error) {
	var p struct {
		URL string `json:"url"`
	}
	if err := json.Unmarshal([]byte(params), &p); err != nil {
		return nil, fmt.Errorf("invalid params: %w", err)
	}
	if strings.TrimSpace(p.URL) == "" {
		return &Result{Output: "url is required", Source: "builtin"}, nil
	}
	// SSRF posture (swarm D3 = warn-not-block): the web-workflow use case deliberately reaches
	// localhost/RFC1918 internal apps, so we do NOT block; we record a loud diagnostic (captured
	// by the daemon log ring buffer) and annotate the tool output so an internal/metadata hit
	// leaves an RCA trail without breaking intentional internal navigation.
	note := ""
	if internal, reason := browser.ClassifyNavigateHost(p.URL); internal {
		log.Warn().Str("tool", toolNameBrowserNavigate).Str("url", p.URL).Str("reason", reason).
			Msg("browser navigating to internal/metadata host (allowed; SSRF-shaped)")
		note = fmt.Sprintf(" (note: internal target: %s)", reason)
	}
	res, early := runBrowserAction(ctx, tctx, &browser.BrowserAction{Kind: browser.ActionNavigate, URL: p.URL})
	if early != nil {
		return early, nil
	}
	out := "Navigated to " + p.URL + "." + note
	if rp := captureActuationReceipt(ctx, tctx, "nav-"+p.URL); rp != "" {
		out += " Receipt saved: " + rp
	}
	return &Result{Output: out, Metadata: res.Data, Source: "builtin"}, nil
}

// --- browser_read_page (read-tier) -----------------------------------------------

type BrowserReadPageTool struct{}

func (t *BrowserReadPageTool) Name() string { return "browser_read_page" }

// Description names the map and points prose at the tool that now owns it. A description that still
// promised "extracted text" would be advertising a field the map no longer carries -- the tool
// equivalent of an invented success.
func (t *BrowserReadPageTool) Description() string {
	return "Read the current page in the managed browser as an ACTIONABLE MAP: its url, title, and a bounded list of every visible element you can click or enter text into, each with a stable `ref` (e.g. edf1, e0do, ...), its tag/role, and its name (an input's name is its LABEL). ALWAYS call this before a browser_click, browser_type, or browser_set_file_input, and act ONLY on a ref you can see in the latest result -- do not guess a ref. For input/file elements, use browser_set_file_input (never browser_type). This returns NO page prose: to read what the page SAYS (to summarize it, extract facts, or read a description), call browser_read_text."
}

func (t *BrowserReadPageTool) Risk() RiskLevel { return RiskCaution }
func (t *BrowserReadPageTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{}}`)
}
func (t *BrowserReadPageTool) Execute(ctx context.Context, params string, tctx *Context) (*Result, error) {
	res, early := runBrowserAction(ctx, tctx, &browser.BrowserAction{Kind: browser.ActionReadPage})
	if early != nil {
		return early, nil
	}
	out, meta, _ := scrubBrowserDataAsPage(res.Data)
	// Lead with anything the page raised on its own that the framework answered (an
	// auto-dismissed confirm, a refused download). Buried at the end these read as
	// trivia; the agent needs them to explain why a control it just used appeared to
	// do nothing.
	if len(res.Notices) > 0 {
		out = "PAGE EVENTS since your last read (handled by the framework):\n- " +
			strings.Join(res.Notices, "\n- ") + "\n\n" + out
	}
	return &Result{Output: out, Metadata: meta, Source: "builtin"}, nil
}

// --- browser_screenshot (read-tier) ----------------------------------------------

type BrowserScreenshotTool struct{}

func (t *BrowserScreenshotTool) Name() string { return "browser_screenshot" }
func (t *BrowserScreenshotTool) Description() string {
	return "Capture a screenshot of the current page in the managed browser. Returns capture metadata (the image bytes are recorded, not inlined into the reply)."
}
func (t *BrowserScreenshotTool) Risk() RiskLevel { return RiskCaution }
func (t *BrowserScreenshotTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{}}`)
}
func (t *BrowserScreenshotTool) Execute(ctx context.Context, params string, tctx *Context) (*Result, error) {
	res, early := runBrowserAction(ctx, tctx, &browser.BrowserAction{Kind: browser.ActionScreenshot})
	if early != nil {
		return early, nil
	}
	// Summarize rather than dump the base64 into the model's context. The native CDP
	// Page.captureScreenshot result is {"data":"<base64 png>"} (not the ScreenshotResult
	// shape), so read the CDP field directly and report the captured image size.
	var shot struct {
		Data string `json:"data"`
	}
	if err := json.Unmarshal(res.Data, &shot); err == nil && shot.Data != "" {
		return &Result{
			Output:   fmt.Sprintf("Captured a PNG screenshot (%d bytes of base64 image data recorded).", len(shot.Data)),
			Metadata: res.Data,
			Source:   "builtin",
		}, nil
	}
	return &Result{Output: "Screenshot captured.", Metadata: res.Data, Source: "builtin"}, nil
}
