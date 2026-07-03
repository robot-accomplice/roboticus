package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"roboticus/internal/oauth"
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
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("mcp oauth: dynamic client registration POST %s: %w", registrationEndpoint, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(resp.Body)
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
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("GET %s returned %d", u, resp.StatusCode)
	}
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, out)
}
