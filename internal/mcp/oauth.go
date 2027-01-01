package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/rs/zerolog/log"

	"roboticus/internal/core"
	"roboticus/internal/httpx"
	"roboticus/internal/keystore"
	"roboticus/internal/oauth"
	"roboticus/internal/textutil"
)

// MCP OAuth turnkey discovery + registration.
//
// The reusable PKCE flow (internal/oauth.RunOAuthPKCEFlow) already handles the
// browser authorize step, the localhost callback listener, and the code→token
// exchange/refresh. The piece it cannot do on its own is figure out WHERE to send
// the user and WHAT client_id to use for a server the operator has never registered
// with — which is exactly what makes token-pasting necessary today. This file closes
// that gap with the standard MCP authorization discovery chain so the operator only
// ever clicks "authorize":
//
//	RFC 9728  protected-resource metadata  (which authorization server guards this MCP?)
//	RFC 8414  authorization-server metadata (its authorize/token/registration endpoints)
//	RFC 7591  dynamic client registration   (mint a public client_id for THIS install)
//
// DiscoverAndRegister returns an oauth.OAuthPKCEConfig the caller passes straight to
// RunOAuthPKCEFlow. Nothing here is MCP-transport specific: it operates on the server
// URL and plain HTTP metadata, so it works for SSE and streamable-HTTP MCP servers.

// oauthDiscoveryTimeout bounds each metadata/registration HTTP hop. Discovery is a
// small handful of GET/POSTs to well-known endpoints; a wedged endpoint must not hang
// the operator's `mcp add` indefinitely.
const oauthDiscoveryTimeout = 20 * time.Second

// oauthHTTPClient guards every discovery/registration/token-endpoint call against SSRF:
// the authorization server, registration endpoint, and token endpoint are all read from
// metadata a (potentially compromised or DNS-rebound) MCP server returns, so they must
// not be able to point the daemon at a private/reserved/cloud-metadata address. The
// guarded client validates the dial IP and every redirect hop (netguard) — the same
// egress control http_fetch/web_search enforce.
var oauthHTTPClient = httpx.GuardedHTTPClient(oauthDiscoveryTimeout)

// protectedResourceMetadata is the RFC 9728 document served at
// <resource>/.well-known/oauth-protected-resource. AuthorizationServers lists the
// issuer URL(s) whose tokens the MCP server accepts.
type protectedResourceMetadata struct {
	Resource             string   `json:"resource"`
	AuthorizationServers []string `json:"authorization_servers"`
}

// authServerMetadata is the RFC 8414 authorization-server metadata served at
// <issuer>/.well-known/oauth-authorization-server (or openid-configuration).
type authServerMetadata struct {
	Issuer                string   `json:"issuer"`
	AuthorizationEndpoint string   `json:"authorization_endpoint"`
	TokenEndpoint         string   `json:"token_endpoint"`
	RegistrationEndpoint  string   `json:"registration_endpoint"`
	ScopesSupported       []string `json:"scopes_supported"`
}

// clientRegistrationResponse is the subset of the RFC 7591 dynamic-client-registration
// response we need: the minted public client_id.
type clientRegistrationResponse struct {
	ClientID string `json:"client_id"`
}

// DiscoverAndRegister runs the MCP authorization discovery chain for serverURL and
// dynamically registers a public PKCE client, returning a ready-to-run PKCE config.
// redirectPort is the localhost callback port RunOAuthPKCEFlow will listen on; the
// same redirect_uri is registered with the authorization server so the callback is
// accepted. scopes may be nil (the server's advertised scopes are used when present).
func DiscoverAndRegister(ctx context.Context, serverURL string, redirectPort int, scopes []string) (oauth.OAuthPKCEConfig, error) {
	if redirectPort == 0 {
		redirectPort = 18788
	}
	redirectURI := fmt.Sprintf("http://localhost:%d/callback", redirectPort)

	authServerURL, err := discoverAuthorizationServer(ctx, serverURL)
	if err != nil {
		return oauth.OAuthPKCEConfig{}, err
	}
	meta, err := fetchAuthServerMetadata(ctx, authServerURL)
	if err != nil {
		return oauth.OAuthPKCEConfig{}, err
	}
	if meta.AuthorizationEndpoint == "" || meta.TokenEndpoint == "" {
		return oauth.OAuthPKCEConfig{}, fmt.Errorf("mcp oauth: authorization server %q metadata is missing authorization/token endpoints", authServerURL)
	}
	if meta.RegistrationEndpoint == "" {
		return oauth.OAuthPKCEConfig{}, fmt.Errorf("mcp oauth: authorization server %q does not advertise dynamic client registration (RFC 7591); a pre-registered client_id is required for this server", authServerURL)
	}
	clientID, err := registerClient(ctx, meta.RegistrationEndpoint, redirectURI)
	if err != nil {
		return oauth.OAuthPKCEConfig{}, err
	}
	if len(scopes) == 0 {
		scopes = meta.ScopesSupported
	}
	return oauth.OAuthPKCEConfig{
		AuthURL:      meta.AuthorizationEndpoint,
		TokenURL:     meta.TokenEndpoint,
		ClientID:     clientID,
		RedirectPort: redirectPort,
		Scopes:       scopes,
	}, nil
}

// discoverAuthorizationServer resolves the authorization-server issuer for an MCP
// resource via RFC 9728 protected-resource metadata. It first tries the well-known
// path on the resource origin; the metadata's authorization_servers[0] is the issuer.
func discoverAuthorizationServer(ctx context.Context, serverURL string) (string, error) {
	metaURL, err := wellKnown(serverURL, "oauth-protected-resource")
	if err != nil {
		return "", err
	}
	var prm protectedResourceMetadata
	if err := getJSON(ctx, metaURL, &prm); err != nil {
		return "", fmt.Errorf("mcp oauth: fetch protected-resource metadata (%s): %w", metaURL, err)
	}
	if len(prm.AuthorizationServers) == 0 {
		return "", fmt.Errorf("mcp oauth: protected-resource metadata at %s advertises no authorization servers", metaURL)
	}
	return strings.TrimRight(prm.AuthorizationServers[0], "/"), nil
}

// fetchAuthServerMetadata retrieves RFC 8414 authorization-server metadata for an
// issuer, trying the oauth-authorization-server well-known path then the OpenID
// Connect discovery path as a fallback (many servers only serve the latter).
func fetchAuthServerMetadata(ctx context.Context, issuer string) (authServerMetadata, error) {
	var meta authServerMetadata
	for _, suffix := range []string{"oauth-authorization-server", "openid-configuration"} {
		metaURL, err := wellKnown(issuer, suffix)
		if err != nil {
			return authServerMetadata{}, err
		}
		if err := getJSON(ctx, metaURL, &meta); err == nil && meta.TokenEndpoint != "" {
			return meta, nil
		}
	}
	return authServerMetadata{}, fmt.Errorf("mcp oauth: could not fetch authorization-server metadata for issuer %q", issuer)
}

// registerClient performs RFC 7591 dynamic client registration, requesting a public
// (no-secret) PKCE client bound to redirectURI, and returns the minted client_id.
func registerClient(ctx context.Context, registrationEndpoint, redirectURI string) (string, error) {
	body, err := json.Marshal(map[string]any{
		"client_name":                "Roboticus",
		"redirect_uris":              []string{redirectURI},
		"grant_types":                []string{"authorization_code", "refresh_token"},
		"response_types":             []string{"code"},
		"token_endpoint_auth_method": "none", // public PKCE client, no secret
	})
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, oauthDiscoveryTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, registrationEndpoint, bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	resp, err := oauthHTTPClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("mcp oauth: dynamic client registration POST %s: %w", registrationEndpoint, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := httpx.ReadAllLimited(resp.Body, maxSSEEventBytes) // one MCP server message, same cap as an SSE event
	if err != nil {
		return "", fmt.Errorf("mcp oauth: read client registration response: %w", err)
	}
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		return "", fmt.Errorf("mcp oauth: dynamic client registration failed (%d): %s", resp.StatusCode, string(raw))
	}
	var reg clientRegistrationResponse
	if err := json.Unmarshal(raw, &reg); err != nil {
		return "", fmt.Errorf("mcp oauth: parse client registration response: %w", err)
	}
	if strings.TrimSpace(reg.ClientID) == "" {
		return "", fmt.Errorf("mcp oauth: dynamic client registration returned no client_id")
	}
	return reg.ClientID, nil
}

// wellKnown builds a <origin>/.well-known/<suffix> URL from a base URL, preserving
// only scheme+host (RFC 8414/9728 place metadata at the origin, not under a path).
func wellKnown(base, suffix string) (string, error) {
	u, err := url.Parse(base)
	if err != nil {
		return "", fmt.Errorf("mcp oauth: invalid URL %q: %w", base, err)
	}
	return fmt.Sprintf("%s://%s/.well-known/%s", u.Scheme, u.Host, suffix), nil
}

func getJSON(ctx context.Context, u string, out any) error {
	ctx, cancel := context.WithTimeout(ctx, oauthDiscoveryTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := oauthHTTPClient.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := httpx.ReadAllLimited(resp.Body, maxSSEEventBytes) // one MCP server message, same cap as an SSE event
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		// Carry the status AND a bounded body snippet so a failed discovery hop is
		// diagnosable from the returned/printed error (Rule 14), not just "returned 4xx".
		return fmt.Errorf("GET %s returned %d: %s", u, resp.StatusCode, snippet(raw, 256))
	}
	return json.Unmarshal(raw, out)
}

// snippet returns a bounded, single-line view of a response body for error messages.
func snippet(b []byte, maxLen int) string {
	s := strings.TrimSpace(string(b))
	s = strings.ReplaceAll(s, "\n", " ")
	if len(s) > maxLen {
		return textutil.TruncateBytes(s, maxLen) + "…"
	}
	return s
}

// MCPOAuthTokenKey is the keystore key holding the OAuth token JSON for an MCP server.
func MCPOAuthTokenKey(serverName string) string {
	return "mcp_oauth_" + strings.TrimSpace(serverName)
}

// AuthorizeMCPServer runs the turnkey OAuth flow for an MCP server end to end: discover
// its authorization server + dynamically register a client (DiscoverAndRegister), open
// the browser authorize page and exchange the callback for tokens (RunOAuthPKCEFlow),
// and store the token JSON in the keystore. It returns the entry updated with the
// non-secret OAuth fields to persist so later connects can auto-refresh without
// re-authorizing. The operator pastes NO token.
func AuthorizeMCPServer(ctx context.Context, entry core.MCPServerEntry, ks *keystore.Keystore) (core.MCPServerEntry, error) {
	return AuthorizeMCPServerWithAuthURL(ctx, entry, ks, nil)
}

// AuthorizeMCPServerWithAuthURL is AuthorizeMCPServer with a hook that receives the
// authorization URL the user must visit. The CLI passes nil (the URL prints to stdout);
// the dashboard passes a hook so it can surface the URL to the browser while the callback
// is awaited in the background. onAuthURL may be called from within the flow before it
// returns; it must not block.
func AuthorizeMCPServerWithAuthURL(ctx context.Context, entry core.MCPServerEntry, ks *keystore.Keystore, onAuthURL func(string)) (core.MCPServerEntry, error) {
	if strings.TrimSpace(entry.URL) == "" {
		return entry, fmt.Errorf("mcp oauth: server %q has no URL to discover an authorization server from", entry.Name)
	}
	if ks == nil {
		return entry, fmt.Errorf("mcp oauth: a keystore is required to store the OAuth token")
	}
	pkceCfg, err := DiscoverAndRegister(ctx, entry.URL, 0, nil)
	if err != nil {
		return entry, err
	}
	pkceCfg.OnAuthURL = onAuthURL
	token, err := oauth.RunOAuthPKCEFlow(ctx, pkceCfg)
	if err != nil {
		return entry, err
	}
	if err := storeMCPOAuthToken(ks, entry.Name, token); err != nil {
		return entry, err
	}
	entry.OAuth = true
	entry.OAuthClientID = pkceCfg.ClientID
	entry.OAuthTokenURL = pkceCfg.TokenURL
	entry.AuthTokenEnv = "" // the OAuth Bearer supersedes any static token env for this server
	return entry, nil
}

// PersistOAuthEntry is a deliberate, reviewed exception to "a domain package does not know about
// TOML" (the mail/mailruntime boundary this codebase follows elsewhere). Managing MCP server
// entries IS this subsystem's job -- the entries are config -- so relocating this one function
// behind an injected persist-callback would buy indirection, not clarity. Reviewed 2026-07-16
// during the H2 config-boundary work and left as-is on purpose.
//
// What keeps it honest: the write is serialized against every other config writer (no lost
// updates), and the SECRET never lands here -- the OAuth token goes to the keystore
// (storeMCPOAuthToken); only non-secret pointers reach the config file.
//
// PersistOAuthEntry writes one MCP server's updated OAuth fields (OAuth/OAuthClientID/
// OAuthTokenURL) back to the config file after AuthorizeMCPServer succeeds, so a later
// connect can auto-refresh without re-authorizing. It loads fresh from disk (never mutating
// a caller's shared in-memory config) and is the config-ownership seam the dashboard OAuth
// route delegates to, keeping config I/O out of the route layer. The token itself already
// lives in the keystore; this only persists the non-secret pointers.
func PersistOAuthEntry(name string, updated core.MCPServerEntry) error {
	// Serialize the whole load->mutate->write against every other config writer in
	// this process (config_writer.go): a write-only guard would let this reload stale
	// and drop a concurrent set_config/model-install change (lost update). The inner
	// WriteConfigRawWithOptions is the unwrapped leaf write, so there is no re-entry.
	return core.RunSerializedConfigWrite(context.Background(), func() error {
		cfg, err := core.LoadConfigFromFile(core.ConfigFilePath())
		if err != nil {
			return err
		}
		for i := range cfg.MCP.Servers {
			if cfg.MCP.Servers[i].Name == name {
				cfg.MCP.Servers[i] = updated
				content, err := core.MarshalTOML(&cfg)
				if err != nil {
					return err
				}
				_, err = core.WriteConfigRawWithOptions(content, core.ConfigPatchOptions{})
				return err
			}
		}
		return fmt.Errorf("mcp oauth: server %q no longer in config", name)
	})
}

func storeMCPOAuthToken(ks *keystore.Keystore, name string, token *oauth.OAuthToken) error {
	b, err := json.Marshal(token)
	if err != nil {
		return err
	}
	return ks.Set(MCPOAuthTokenKey(name), string(b))
}

// resolveMCPOAuthBearer loads the stored OAuth token for an MCP server, refreshes it if
// expired and refreshable (re-storing the new token), and returns the Authorization
// header value. Returns "" (no error) when no token is stored yet — the server is
// simply unauthorized until `mcp auth` runs.
func resolveMCPOAuthBearer(ctx context.Context, entry core.MCPServerEntry, ks *keystore.Keystore) (string, error) {
	if ks == nil {
		return "", nil
	}
	raw := ks.GetOrEmpty(MCPOAuthTokenKey(entry.Name))
	if strings.TrimSpace(raw) == "" {
		return "", nil
	}
	var token oauth.OAuthToken
	if err := json.Unmarshal([]byte(raw), &token); err != nil {
		return "", fmt.Errorf("mcp oauth: stored token for %q is corrupt: %w", entry.Name, err)
	}
	if token.IsExpired() && strings.TrimSpace(token.RefreshToken) != "" && strings.TrimSpace(entry.OAuthTokenURL) != "" {
		refreshed, err := oauth.RefreshOAuthToken(ctx, entry.OAuthTokenURL, entry.OAuthClientID, token.RefreshToken)
		if err != nil {
			return "", fmt.Errorf("mcp oauth: refresh token for %q: %w", entry.Name, err)
		}
		if strings.TrimSpace(refreshed.RefreshToken) == "" {
			refreshed.RefreshToken = token.RefreshToken // some servers omit it on refresh; keep the old one
		}
		token = *refreshed
		_ = storeMCPOAuthToken(ks, entry.Name, &token)
	}
	if strings.TrimSpace(token.AccessToken) == "" {
		return "", nil
	}
	return "Bearer " + token.AccessToken, nil
}

// ConfigsFromCoreEntriesWithAuth is ConfigsFromCoreEntries plus per-server OAuth Bearer
// resolution from the keystore (with auto-refresh) for OAuth-enabled entries. The daemon
// uses this on connect; the pure ConfigsFromCoreEntries stays for validation/tests with
// no keystore. A failed/absent token connects the server WITHOUT the Bearer rather than
// dropping it (the server itself then returns 401, which is diagnosable). It also RETURNS
// the per-server bearer-resolution errors so the daemon records them through its
// structured error bus — a token that won't refresh must be diagnosable as a token
// problem, not only as a generic downstream 401 (Rule 14).
func ConfigsFromCoreEntriesWithAuth(ctx context.Context, entries []core.MCPServerEntry, ks *keystore.Keystore) ([]McpServerConfig, []error) {
	out := ConfigsFromCoreEntries(entries)
	var authErrs []error
	for i := range entries {
		if !entries[i].OAuth {
			continue
		}
		bearer, err := resolveMCPOAuthBearer(ctx, entries[i], ks)
		if err != nil {
			log.Error().
				Str("event", "mcp_oauth_bearer_unresolved").
				Str("server", entries[i].Name).
				Err(err).
				Msg("mcp: OAuth bearer resolution failed; connecting without it (server will 401)")
			authErrs = append(authErrs, err)
			continue
		}
		if bearer == "" {
			continue
		}
		if out[i].Headers == nil {
			out[i].Headers = map[string]string{}
		}
		out[i].Headers["Authorization"] = bearer
	}
	return out, authErrs
}
