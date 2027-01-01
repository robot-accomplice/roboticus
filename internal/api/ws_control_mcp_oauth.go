// Code organization: the dashboard MCP OAuth "Connect" control, split from
// ws_control_dispatch.go by responsibility to honor the ~500-line cap.
package api

import (
	"context"
	"strings"
	"time"

	"github.com/rs/zerolog/log"

	"roboticus/internal/core"
	"roboticus/internal/mcp"
)

// mcpOAuthStartTimeout bounds how long the control waits for the authorization URL
// (protected-resource + auth-server discovery + dynamic client registration) before it
// returns an error. The OAuth flow itself continues in the background waiting on the
// localhost callback after the URL is surfaced.
const mcpOAuthStartTimeout = 45 * time.Second

// mcpAuthorizeWithAuthURL is the OAuth-flow seam — mcp.AuthorizeMCPServerWithAuthURL in
// production, overridable in tests so the control can be exercised without real discovery.
var mcpAuthorizeWithAuthURL = mcp.AuthorizeMCPServerWithAuthURL

// handleMCPOAuthStartControl is the dashboard "Connect (OAuth)" seam — the non-CLI
// equivalent of `roboticus mcp auth <name>`. It starts the turnkey OAuth flow for a
// configured MCP server (discover the authorization server + dynamically register a public
// client), returns the authorization URL for the dashboard to open, and completes the
// localhost callback, token storage, and config persistence in the background so the
// operator pastes no token. Operator-gated at the control-plane connection level (localhost
// or APIKey ticket), like every control.
func handleMCPOAuthStartControl(_ context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID := stringFromPatch(cmd.Patch, wsFieldRequestID)
	name := strings.TrimSpace(stringFromPatch(cmd.Patch, "name"))
	if name == "" {
		return controlErrorWithRequest("mcp.oauth.start.error", "bad_request", "a server name is required", nil, requestID)
	}
	cfg := deps.CurrentConfig()
	if cfg == nil {
		return controlErrorWithRequest("mcp.oauth.start.error", "unavailable", "config is not available", nil, requestID)
	}
	var server core.MCPServerEntry
	found := false
	for _, s := range cfg.MCP.Servers {
		if s.Name == name {
			server, found = s, true
			break
		}
	}
	if !found {
		return controlErrorWithRequest("mcp.oauth.start.error", "not_found", "MCP server not found: "+name, nil, requestID)
	}
	if deps.Keystore == nil {
		return controlErrorWithRequest("mcp.oauth.start.error", "no_keystore", "keystore unavailable; cannot store the OAuth token", nil, requestID)
	}
	if strings.TrimSpace(server.URL) == "" {
		return controlErrorWithRequest("mcp.oauth.start.error", "no_url", "server has no URL to discover an authorization server from", nil, requestID)
	}

	urlCh := make(chan string, 1)
	errCh := make(chan error, 1)
	ks := deps.Keystore
	// The flow OUTLIVES this control request (the operator authorizes in a browser and
	// the localhost callback completes it later), but it must NOT outlive the daemon —
	// bind it to the server-lifecycle ctx so shutdown cancels the flow (RunOAuthPKCEFlow
	// has a <-ctx.Done() arm) instead of the goroutine leaking. Falls back to Background
	// outside the daemon (tests), where the flow's own timeout still bounds it.
	flowCtx := deps.BackgroundCtx
	if flowCtx == nil {
		flowCtx = context.Background()
	}
	go func() {
		updated, err := mcpAuthorizeWithAuthURL(flowCtx, server, ks, func(u string) {
			select {
			case urlCh <- u: // buffered(1), non-blocking so the flow never stalls on us
			default:
			}
		})
		if err != nil {
			select {
			case errCh <- err:
			default:
			}
			log.Warn().Err(err).Str("server", name).Msg("mcp oauth: authorize flow failed")
			return
		}
		if perr := mcp.PersistOAuthEntry(name, updated); perr != nil {
			log.Warn().Err(perr).Str("server", name).Msg("mcp oauth: token stored but config persist failed; re-run authorize or restart")
		}
	}()

	select {
	case u := <-urlCh:
		return ServerMessage{
			Type:      "mcp.oauth.start.response",
			Data:      map[string]any{wsFieldRequestID: requestID, "server": name, "authorize_url": u},
			Timestamp: time.Now().UTC().Format(time.RFC3339),
		}
	case err := <-errCh:
		return controlErrorWithRequest("mcp.oauth.start.error", "discovery_failed", err.Error(), nil, requestID)
	case <-time.After(mcpOAuthStartTimeout):
		return controlErrorWithRequest("mcp.oauth.start.error", "timeout", "timed out discovering the authorization server", nil, requestID)
	}
}
