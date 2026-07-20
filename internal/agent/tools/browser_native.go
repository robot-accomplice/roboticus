package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/rs/zerolog/log"

	"roboticus/internal/browser"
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
	return s[:maxBrowserOutputChars] + fmt.Sprintf("\n… [truncated %d bytes]", len(s)-maxBrowserOutputChars)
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

func (t *BrowserNavigateTool) Name() string { return "browser_navigate" }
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
		log.Warn().Str("tool", "browser_navigate").Str("url", p.URL).Str("reason", reason).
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
	return "Read the current page in the managed browser as an ACTIONABLE MAP: its url, title, and a bounded list of every visible element you can click or enter text into, each with a stable `ref` (e0, e1, ...), its tag/role, and its name (an input's name is its LABEL). ALWAYS call this before a browser_click, browser_type, or browser_set_file_input, and act ONLY on a ref you can see in the latest result -- do not guess a ref, and do not assume a form appeared at the next refs in sequence. This returns NO page prose: to read what the page SAYS (to summarize it, extract facts, or read a description), call browser_read_text."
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
	out, meta, _ := scrubBrowserData(res.Data)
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

// --- browser_click (execution-tier) ----------------------------------------------

type BrowserClickTool struct{}

func (t *BrowserClickTool) Name() string { return "browser_click" }
func (t *BrowserClickTool) Description() string {
	return "Click an element in the managed browser. Prefer `ref` (a stable ref from the latest browser_read_page). Use `selector` only as a fallback, and only a valid standard CSS selector: :contains() and :has-text() are NOT valid CSS and will fail. If you have not read the page this turn, call browser_read_page first. Provide exactly one of ref or selector."
}
func (t *BrowserClickTool) Risk() RiskLevel { return RiskDangerous }
func (t *BrowserClickTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"ref":{"type":"string","description":"Stable element ref from the latest browser_read_page (e.g. \"e12\"). PREFERRED. Do not guess a ref you did not see in a read_page listing."},"selector":{"type":"string","description":"CSS selector, fallback only when no ref matches. Must be valid standard CSS (no :contains()/:has-text())."}},"required":[]}`)
}
func (t *BrowserClickTool) Execute(ctx context.Context, params string, tctx *Context) (*Result, error) {
	var p struct {
		Ref      string `json:"ref"`
		Selector string `json:"selector"`
	}
	if err := json.Unmarshal([]byte(params), &p); err != nil {
		return nil, fmt.Errorf("invalid params: %w", err)
	}
	ref, sel := strings.TrimSpace(p.Ref), strings.TrimSpace(p.Selector)
	if (ref == "") == (sel == "") {
		return &Result{Output: "provide exactly one of ref (preferred, from browser_read_page) or selector", Source: "builtin"}, nil
	}
	res, early := runBrowserAction(ctx, tctx, &browser.BrowserAction{Kind: browser.ActionClick, Ref: ref, Selector: sel})
	if early != nil {
		return early, nil
	}
	target := sel
	if ref != "" {
		target = "ref " + ref
	}
	out := "Clicked " + target + "."
	if rp := captureActuationReceipt(ctx, tctx, "click-"+target); rp != "" {
		out += " Receipt saved: " + rp
	}
	return &Result{Output: out, Metadata: res.Data, Source: "builtin"}, nil
}

// --- browser_type (execution-tier) -----------------------------------------------

type BrowserTypeTool struct{}

func (t *BrowserTypeTool) Name() string { return "browser_type" }
func (t *BrowserTypeTool) Description() string {
	return "Set the value of a form field in the managed browser and fire an input event. TARGET the field with `ref` (a stable ref from the latest browser_read_page; preferred) or `selector` (valid CSS, fallback). " +
		"For the OPERATOR'S OWN personal data (name, email, phone, address, and other keystore identity fields), pass an identity reference in `identity_ref` (e.g. \"identity.email\") as the VALUE, NOT `text`. For a LOGIN SECRET the operator authorized (username/password on a sign-in form), pass a credential reference in `credential_ref` (e.g. \"credential.portal_password\") as the VALUE, NOT `text`. In both cases the framework resolves the reference to the real value at actuation: you never see the value, and it never leaves the machine or reaches the model. Do NOT recall_memory personal or secret values and do NOT type them literally. Use `text` only for non-personal, page-derived values. Provide exactly one of ref/selector (target) and exactly one of text/identity_ref/credential_ref (value)."
}
func (t *BrowserTypeTool) Risk() RiskLevel { return RiskDangerous }
func (t *BrowserTypeTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"ref":{"type":"string","description":"Stable element ref from the latest browser_read_page (e.g. \"e14\"). PREFERRED target. Provide exactly one of ref or selector."},"selector":{"type":"string","description":"CSS selector of the input field, fallback target. Provide exactly one of ref or selector."},"text":{"type":"string","description":"Literal, non-personal value to enter. Provide exactly one of text, identity_ref, or credential_ref."},"identity_ref":{"type":"string","description":"An identity reference like \"identity.email\" for the operator's own personal data; resolved to the real value at actuation and never exposed to you. Provide exactly one of text, identity_ref, or credential_ref."},"credential_ref":{"type":"string","description":"A credential reference like \"credential.portal_password\" for an operator-authorized login secret; resolved at actuation and never exposed to you. Provide exactly one of text, identity_ref, or credential_ref."}},"required":[]}`)
}
func (t *BrowserTypeTool) Execute(ctx context.Context, params string, tctx *Context) (*Result, error) {
	var p struct {
		Ref           string `json:"ref"`
		Selector      string `json:"selector"`
		Text          string `json:"text"`
		IdentityRef   string `json:"identity_ref"`
		CredentialRef string `json:"credential_ref"`
	}
	if err := json.Unmarshal([]byte(params), &p); err != nil {
		return nil, fmt.Errorf("invalid params: %w", err)
	}
	targetRef, targetSel := strings.TrimSpace(p.Ref), strings.TrimSpace(p.Selector)
	if (targetRef == "") == (targetSel == "") {
		return &Result{Output: "provide exactly one of ref (preferred, from browser_read_page) or selector to target the field", Source: "builtin"}, nil
	}
	targetDesc := targetSel
	if targetRef != "" {
		targetDesc = "ref " + targetRef
	}

	// Exactly one value source: a literal, an identity reference (operator PII), or a credential
	// reference (operator-authorized login secret). The two reference kinds share one resolution path
	// (tctx.Identity), differing only in the namespace-validity check and the label they report.
	idRef, credRef := strings.TrimSpace(p.IdentityRef), strings.TrimSpace(p.CredentialRef)
	literal := strings.TrimSpace(p.Text)
	sources := 0
	for _, present := range []bool{literal != "", idRef != "", credRef != ""} {
		if present {
			sources++
		}
	}
	if sources != 1 {
		return &Result{Output: "provide exactly one value source: text (literal, non-personal), identity_ref (operator PII), or credential_ref (login secret)", Source: "builtin"}, nil
	}
	// A reference passed as literal TEXT is a misuse, not a value. The one-of-sources check above
	// counts `text` for PRESENCE only, so `text: "identity.first_name"` sailed through as a valid
	// single source and got typed VERBATIM into the page -- the literal characters
	// "identity.first_name", reported as success.
	//
	// Recorded: that is what a real run did on a live form, and nothing objected, because
	// IsIdentityRef/IsCredentialRef were already here and simply never applied to this field. No new
	// namespace logic; the existing guard, on the parameter it was never pointed at.
	//
	// Refuse rather than silently re-route: which reference the agent meant is its decision, and a
	// framework that guesses would be inventing a value on the operator's behalf.
	// The operator's own identity VALUE passed as literal text is a misuse too, and a worse one: the
	// reference-name guard below catches text:"identity.first_name", never text:"<their actual name>".
	//
	// Recorded, gate run 5: refused on identity_ref because the TARGET was not typeable, the agent
	// retried the same field with the operator's real name as literal text -- the one thing the task
	// forbids. It failed only because the element was still a link. Had it been an input, the PII would
	// have gone in and nothing here would have objected. It read the name off the page: on a site the
	// operator is signed in to, their name is ON SCREEN, so the keystore's "never handed to the model"
	// guarantee cannot cover what the page shows.
	//
	// Refuse and steer to the reference, rather than silently substituting it: which field this is
	// remains the agent's call, and a framework that guessed would be authoring the operator's data for
	// them. The refusal names the REFERENCE and never echoes the value -- echoing it would leak the
	// value into the recorded trail this exists to keep it out of.
	if literal != "" && tctx != nil && tctx.Identity != nil {
		if ref, ok := tctx.Identity.MatchesIdentity(literal); ok {
			return &Result{
				Output: fmt.Sprintf("text refused: that value is your own personal data (%s). Do NOT type "+
					"the operator's personal data literally -- pass identity_ref: %q instead and the "+
					"framework resolves it at actuation. If this field is not %s, use the identity_ref that "+
					"names the right field. If the field will not accept typing, fix the TARGET (re-read the "+
					"page and pick an input), do not change the value source.", ref, ref, ref),
				Source:  "builtin",
				Outcome: OutcomeFailed,
			}, nil
		}
	}
	if literal != "" && (IsIdentityRef(literal) || IsCredentialRef(literal)) {
		return &Result{
			Output: fmt.Sprintf("text %q is a reference name, not a value: passing it as text would type "+
				"those literal characters into the page. Pass it as identity_ref (operator PII) or "+
				"credential_ref (login secret) so the framework resolves it.", literal),
			Source:  "builtin",
			Outcome: OutcomeFailed,
		}, nil
	}

	text := p.Text
	refValue, refKind := idRef, "identity"
	if credRef != "" {
		refValue, refKind = credRef, "credential"
	}
	usingRef := idRef != "" || credRef != ""
	if usingRef {
		// Resolve the operator's value AT ACTUATION. The plaintext lives only in the BrowserAction.Text
		// below and the CDP command; it never enters the recorded tool-input (execArgs carries the
		// reference, not the value) nor the output string.
		validRef := (refKind == "identity" && IsIdentityRef(refValue)) || (refKind == "credential" && IsCredentialRef(refValue))
		if !validRef {
			return &Result{Output: fmt.Sprintf("%s_ref %q is not a valid %s reference (must be %s<field>)", refKind, refValue, refKind, refKind+"."), Source: "builtin"}, nil
		}
		if tctx == nil || tctx.Identity == nil {
			return &Result{Output: "identity resolver unavailable; cannot fill " + refValue, Source: "builtin"}, nil
		}
		v, ok := tctx.Identity.Resolve(refValue)
		if !ok || v == "" {
			// FAIL LOUD: never type an empty string into a form on an unresolved reference.
			return &Result{Output: fmt.Sprintf("%s reference %q did not resolve to a stored value; refusing to type an empty value. Store it with `roboticus keystore set %s`.", refKind, refValue, refValue), Source: "builtin"}, nil
		}
		text = v
	}
	res, early := runBrowserAction(ctx, tctx, &browser.BrowserAction{Kind: browser.ActionType, Ref: targetRef, Selector: targetSel, Text: text})
	if early != nil {
		return early, nil
	}
	if usingRef {
		// Name the reference, never the resolved value. Drop res.Data: the CDP eval envelope for a
		// type action could echo the injected script (which contains the value) into Metadata.
		return &Result{Output: fmt.Sprintf("Entered the %s value for %s into %s.", refKind, refValue, targetDesc), Source: "builtin"}, nil
	}
	return &Result{Output: "Entered text into " + targetDesc + ".", Metadata: res.Data, Source: "builtin"}, nil
}

// --- browser_set_file_input (execution-tier) -------------------------------------

type BrowserSetFileInputTool struct{}

func (t *BrowserSetFileInputTool) Name() string { return "browser_set_file_input" }
func (t *BrowserSetFileInputTool) Description() string {
	return "Attach one or more local files to a file <input>, targeted by `ref` (from browser_read_page; preferred) or `selector` (CSS, fallback), so a document (e.g. a résumé) can be uploaded without a native file dialog. Provide absolute file paths. The form is still submitted separately (browser_click)."
}
func (t *BrowserSetFileInputTool) Risk() RiskLevel { return RiskDangerous }
func (t *BrowserSetFileInputTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"ref":{"type":"string","description":"Stable element ref of the file input from the latest browser_read_page (e.g. \"e9\"). PREFERRED. Provide exactly one of ref or selector."},"selector":{"type":"string","description":"CSS selector of the file input element, fallback. Provide exactly one of ref or selector."},"files":{"type":"array","items":{"type":"string"},"description":"Absolute local file paths to attach."}},"required":["files"]}`)
}
func (t *BrowserSetFileInputTool) Execute(ctx context.Context, params string, tctx *Context) (*Result, error) {
	var p struct {
		Ref      string   `json:"ref"`
		Selector string   `json:"selector"`
		Files    []string `json:"files"`
	}
	if err := json.Unmarshal([]byte(params), &p); err != nil {
		return nil, fmt.Errorf("invalid params: %w", err)
	}
	targetRef, targetSel := strings.TrimSpace(p.Ref), strings.TrimSpace(p.Selector)
	if (targetRef == "") == (targetSel == "") {
		return &Result{Output: "provide exactly one of ref (preferred, from browser_read_page) or selector to target the file input", Source: "builtin"}, nil
	}
	if len(p.Files) == 0 {
		return &Result{Output: "at least one file path is required", Source: "builtin"}, nil
	}
	if tctx == nil {
		return &Result{Output: "Native browser actuation is not available: no managed browser is configured on this instance.", Source: "builtin"}, nil
	}
	// Sandbox confinement (key-safety A-1): a file attached to a page input can be exfiltrated by a
	// subsequent form submit, so the files this tool hands to the browser MUST be confined to the same
	// path sandbox (workspace + allowed_paths) that every other host-file tool enforces via ResolvePath.
	// Without this, an injected page ("upload your résumé at ~/.config/solana/id.json") can direct the
	// agent to attach an out-of-sandbox secret (e.g. a wallet keystore). Reject the whole call if any
	// path escapes the sandbox — never partial-attach — and forward the resolved (cleaned) paths.
	resolved := make([]string, len(p.Files))
	for i, f := range p.Files {
		r, err := ResolvePath(f, tctx.Workspace, &ToolSandboxSnapshot{AllowedPaths: tctx.AllowedPaths})
		if err != nil {
			return &Result{Output: fmt.Sprintf("Cannot attach %q: it is outside the allowed path sandbox (%s). Only workspace files or explicitly allowed paths can be uploaded.", f, err), Source: "builtin"}, nil
		}
		resolved[i] = r
	}
	res, early := runBrowserAction(ctx, tctx, &browser.BrowserAction{Kind: browser.ActionSetFileInput, Ref: targetRef, Selector: targetSel, Files: resolved})
	if early != nil {
		return early, nil
	}
	// Report the ACTUAL target: on the preferred ref path targetSel is empty, so interpolating it printed
	// "Attached N file(s) to ." (blank target) - a misleading recorded state on the gate-critical document
	// upload. A file attach is a consequential stage, so capture a receipt of the result too.
	target := targetSel
	if targetRef != "" {
		target = "ref " + targetRef
	}
	out := fmt.Sprintf("Attached %d file(s) to %s.", len(p.Files), target)
	if rp := captureActuationReceipt(ctx, tctx, "attach-"+target); rp != "" {
		out += " Receipt saved: " + rp
	}
	return &Result{Output: out, Metadata: res.Data, Source: "builtin"}, nil
}

// --- browser_evaluate (execution-tier) -------------------------------------------

type BrowserEvaluateTool struct{}

func (t *BrowserEvaluateTool) Name() string { return "browser_evaluate" }
func (t *BrowserEvaluateTool) Description() string {
	return "Read computed state from the current page in the managed browser and return the result: a value, a count, whether an element exists, a computed style. READ-ONLY. Never use it to click, type, submit, or otherwise change the page, and it will refuse such scripts. A JavaScript .click() is an untrusted event that many real controls ignore, and acting this way also skips following a click into a new tab and the actuation receipt trail, so it tends to silently do nothing. To ACT on the page, call browser_read_page and then browser_click / browser_type / browser_set_file_input with the element's ref."
}
func (t *BrowserEvaluateTool) Risk() RiskLevel { return RiskDangerous }
func (t *BrowserEvaluateTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"script":{"type":"string","description":"JavaScript expression to evaluate in the page."}},"required":["script"]}`)
}
func (t *BrowserEvaluateTool) Execute(ctx context.Context, params string, tctx *Context) (*Result, error) {
	var p struct {
		Script string `json:"script"`
	}
	if err := json.Unmarshal([]byte(params), &p); err != nil {
		return nil, fmt.Errorf("invalid params: %w", err)
	}
	if strings.TrimSpace(p.Script) == "" {
		return &Result{Output: "script is required", Source: "builtin"}, nil
	}
	res, early := runBrowserAction(ctx, tctx, &browser.BrowserAction{Kind: browser.ActionEvaluate, Script: p.Script})
	if early != nil {
		return early, nil
	}
	out, meta, _ := scrubBrowserData(res.Data)
	return &Result{Output: out, Metadata: meta, Source: "builtin"}, nil
}

// --- browser_tabs / browser_switch_tab (tab awareness) ---------------------------
//
// Following a click into a new tab moves the session implicitly. Without these two the
// agent cannot see that a second tab exists, cannot tell which one it is driving, and
// cannot get back -- so a workflow spanning two sites (apply on one portal, file the
// record on another) reasons about a page it is not on.

type BrowserTabsTool struct{}

func (t *BrowserTabsTool) Name() string { return "browser_tabs" }
func (t *BrowserTabsTool) Description() string {
	return "List the browser's open tabs with their index, URL and title, marking which one you are currently driving. Use it whenever you are unsure which page you are on, or after a click may have opened a new tab."
}
func (t *BrowserTabsTool) Risk() RiskLevel { return RiskCaution }
func (t *BrowserTabsTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{}}`)
}
func (t *BrowserTabsTool) Execute(ctx context.Context, params string, tctx *Context) (*Result, error) {
	res, early := runBrowserAction(ctx, tctx, &browser.BrowserAction{Kind: browser.ActionListTabs})
	if early != nil {
		return early, nil
	}
	out, meta, _ := scrubBrowserData(res.Data)
	return &Result{Output: out, Metadata: meta, Source: "builtin"}, nil
}

type BrowserSwitchTabTool struct{}

func (t *BrowserSwitchTabTool) Name() string { return "browser_switch_tab" }
func (t *BrowserSwitchTabTool) Description() string {
	return "Switch to an already-open browser tab, by its index from browser_tabs or by a substring of its URL. Only moves between tabs that are already open; it does not navigate anywhere. Read the page again after switching -- element refs belong to the page they came from."
}
func (t *BrowserSwitchTabTool) Risk() RiskLevel { return RiskCaution }
func (t *BrowserSwitchTabTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"target":{"type":"string","description":"Tab index from browser_tabs (e.g. \"1\"), or a substring of the tab's URL (e.g. \"example-filing.test\")."}},"required":["target"]}`)
}
func (t *BrowserSwitchTabTool) Execute(ctx context.Context, params string, tctx *Context) (*Result, error) {
	var p struct {
		Target string `json:"target"`
	}
	if err := json.Unmarshal([]byte(params), &p); err != nil {
		return &Result{Output: "Invalid parameters: " + err.Error(), Source: "builtin", Outcome: OutcomeFailed}, nil
	}
	res, early := runBrowserAction(ctx, tctx, &browser.BrowserAction{Kind: browser.ActionSwitchTab, Target: p.Target})
	if early != nil {
		return early, nil
	}
	out, meta, _ := scrubBrowserData(res.Data)
	return &Result{Output: "Switched tab. " + out, Metadata: meta, Source: "builtin"}, nil
}
