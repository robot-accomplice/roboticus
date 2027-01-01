package routes

import (
	"context"
	"encoding/json"
	"net/http"

	"roboticus/internal/browser"
	"roboticus/internal/redact"
)

// BrowserStatus returns backend-aware browser runtime status. It is always registered
// (#15) so a disabled runtime reports a clear "disabled" status (200) rather than 404,
// letting the dashboard distinguish a disabled feature from a broken endpoint. The
// disabled case is handled by Browser.Status()'s nil-receiver guard (ServerState.Browser
// is a concrete *Browser, so a disabled runtime arrives here as a typed-nil). The
// mutating routes stay gated on a real runtime.
func BrowserStatus(b browser.Runtime) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, b.Status())
	}
}

// BrowserStart launches the browser process.
func BrowserStart(b browser.Runtime) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if browserLifecycleForbiddenForLoopback(w, r, "start") {
			return
		}
		if err := b.Start(); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "started"})
	}
}

// BrowserStop terminates the browser process.
func BrowserStop(b browser.Runtime) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if browserLifecycleForbiddenForLoopback(w, r, "stop") {
			return
		}
		if err := b.Stop(); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "stopped"})
	}
}

// browserLifecycleForbiddenForLoopback blocks browser process start/stop for a caller admitted only
// by the unauthenticated-loopback fallback (no api_key configured), the same gate the action
// endpoint applies to state-changing actions. A keyless local process has no business controlling
// the operator's Chrome lifecycle -- stopping it mid-workflow is a local DoS. Observation still auto-
// starts the browser via the action path, so this does not break keyless diagnostics. Returns true
// (and writes the 403) when the request must be refused.
func browserLifecycleForbiddenForLoopback(w http.ResponseWriter, r *http.Request, verb string) bool {
	if IsUnauthenticatedLoopback(r.Context()) {
		writeError(w, http.StatusForbidden,
			"browser "+verb+" over HTTP requires an API key: this request was admitted only because it came "+
				"from loopback with no api_key configured, which proves nothing about the caller. Configure "+
				"security.api_key to control the browser process lifecycle over HTTP.")
		return true
	}
	return false
}

// browserActionRequest is the JSON body for the action endpoint.
type browserActionRequest struct {
	Action   browser.ActionKind `json:"action"`
	URL      string             `json:"url,omitempty"`
	Ref      string             `json:"ref,omitempty"`
	Selector string             `json:"selector,omitempty"`
	Text     string             `json:"text,omitempty"`
	Script   string             `json:"script,omitempty"`
	// Target selects a tab for the switch_tab action: an index from list_tabs, or a URL substring.
	Target string `json:"target,omitempty"`
}

// BrowserAction executes a browser action through the selected runtime backend.
func BrowserAction(b browser.Runtime) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req browserActionRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
			return
		}
		if req.Action == "" {
			writeError(w, http.StatusBadRequest, "action is required")
			return
		}

		// A request admitted only by the loopback fallback proved NOTHING about who sent it:
		// any local process can produce one. This endpoint reaches Browser.Execute directly,
		// without the agent loop's approval manager or authority resolution, so letting such a
		// caller actuate would hand the operator's real, logged-in browser to anything running
		// on the machine -- submit a form, POST via evaluate, clear cookies -- with no approval,
		// no receipt and no ledger row. Observation stays open so local tooling and diagnostics
		// keep working; acting requires a configured API key.
		if browser.IsStateChangingKind(req.Action) && IsUnauthenticatedLoopback(r.Context()) {
			writeError(w, http.StatusForbidden,
				"state-changing browser actions over HTTP require an API key: this request was admitted only because it came "+
					"from loopback with no api_key configured, which proves nothing about the caller, and this endpoint reaches "+
					"the browser directly without the agent loop's approval and authority checks. Actuation, navigation, and tab "+
					"management are blocked; pure observation (read_page/screenshot/get_source/get_cookies/list_tabs) remains "+
					"available. Configure security.api_key to drive the browser over HTTP.")
			return
		}

		action := &browser.BrowserAction{
			Kind:     req.Action,
			URL:      req.URL,
			Ref:      req.Ref,
			Selector: req.Selector,
			Text:     req.Text,
			Script:   req.Script,
			Target:   req.Target,
		}

		ctx := r.Context()
		if ctx == nil {
			ctx = context.Background()
		}
		result := b.Execute(ctx, action)

		// Key-safety: this route is the OTHER consumer of the same CDP dispatch the agent tools use
		// (read_page/evaluate/get_cookies), so it must apply the same credential redaction before the
		// page content leaves the process — otherwise cookies/tokens/secrets flow out unredacted here.
		if len(result.Data) > 0 {
			data := result.Data
			// get_cookies returns a {"cookies":[{"name":..,"value":..}]} envelope whose secret sits under
			// a "value" key that the credential patterns (keyed on name<delim>value) cannot match; cookie
			// values are session credentials regardless of name, so scrub them structurally first.
			if req.Action == browser.ActionGetCookies {
				data = redact.RedactCookieValues(data)
			}
			red, _ := redact.RedactSecrets(string(data))
			meta := json.RawMessage(red)
			if !json.Valid(meta) {
				meta = json.RawMessage(`{"redacted":true}`)
			}
			result.Data = meta
		}

		status := http.StatusOK
		if !result.Success {
			status = http.StatusUnprocessableEntity
		}
		writeJSON(w, status, result)
	}
}
