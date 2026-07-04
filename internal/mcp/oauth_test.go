package mcp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestDiscoverAndRegister_TurnkeyChain drives the full turnkey path a user gets when
// they only click "authorize": RFC 9728 protected-resource metadata → RFC 8414
// authorization-server metadata → RFC 7591 dynamic client registration → a ready PKCE
// config. One test server plays both the MCP resource and its authorization server.
func TestDiscoverAndRegister_TurnkeyChain(t *testing.T) {
	useUnguardedOAuthClient(t)
	var gotRegBody map[string]any
	mux := http.NewServeMux()
	srv := httptest.NewServer(mux)
	defer srv.Close()

	// RFC 9728: the MCP resource points at its authorization server (itself here).
	mux.HandleFunc("/.well-known/oauth-protected-resource", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(protectedResourceMetadata{
			Resource:             srv.URL,
			AuthorizationServers: []string{srv.URL},
		})
	})
	// RFC 8414: the authorization server's endpoints.
	mux.HandleFunc("/.well-known/oauth-authorization-server", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(authServerMetadata{
			Issuer:                srv.URL,
			AuthorizationEndpoint: srv.URL + "/authorize",
			TokenEndpoint:         srv.URL + "/token",
			RegistrationEndpoint:  srv.URL + "/register",
			ScopesSupported:       []string{"read", "write"},
		})
	})
	// RFC 7591: dynamic client registration mints a public client_id.
	mux.HandleFunc("/register", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&gotRegBody)
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(clientRegistrationResponse{ClientID: "dyn-client-123"})
	})

	cfg, err := DiscoverAndRegister(context.Background(), srv.URL, 18790, nil)
	if err != nil {
		t.Fatalf("DiscoverAndRegister: %v", err)
	}
	if cfg.ClientID != "dyn-client-123" {
		t.Errorf("client_id = %q, want dyn-client-123", cfg.ClientID)
	}
	if cfg.AuthURL != srv.URL+"/authorize" || cfg.TokenURL != srv.URL+"/token" {
		t.Errorf("endpoints = %q / %q", cfg.AuthURL, cfg.TokenURL)
	}
	if cfg.RedirectPort != 18790 {
		t.Errorf("redirect port = %d, want 18790", cfg.RedirectPort)
	}
	if len(cfg.Scopes) != 2 { // fell back to the server's advertised scopes
		t.Errorf("scopes = %v, want the server-advertised [read write]", cfg.Scopes)
	}
	// DCR must register a PUBLIC (no-secret) PKCE client bound to the exact callback
	// RunOAuthPKCEFlow will listen on — else the authorization server rejects the redirect.
	if gotRegBody["token_endpoint_auth_method"] != "none" {
		t.Errorf("DCR must request a public client (auth_method none), got %v", gotRegBody["token_endpoint_auth_method"])
	}
	if ru, _ := gotRegBody["redirect_uris"].([]any); len(ru) != 1 || ru[0] != "http://localhost:18790/callback" {
		t.Errorf("DCR redirect_uris = %v, want [http://localhost:18790/callback]", gotRegBody["redirect_uris"])
	}
}

// TestDiscoverAndRegister_NoDynamicRegistration: a server that advertises no
// registration_endpoint cannot be onboarded token-free — the error must say so clearly
// (a pre-registered client_id is required) rather than fail obscurely.
func TestDiscoverAndRegister_NoDynamicRegistration(t *testing.T) {
	useUnguardedOAuthClient(t)
	mux := http.NewServeMux()
	srv := httptest.NewServer(mux)
	defer srv.Close()
	mux.HandleFunc("/.well-known/oauth-protected-resource", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(protectedResourceMetadata{AuthorizationServers: []string{srv.URL}})
	})
	mux.HandleFunc("/.well-known/oauth-authorization-server", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(authServerMetadata{
			AuthorizationEndpoint: srv.URL + "/authorize",
			TokenEndpoint:         srv.URL + "/token",
			// no registration_endpoint
		})
	})
	_, err := DiscoverAndRegister(context.Background(), srv.URL, 18790, nil)
	if err == nil || !strings.Contains(err.Error(), "dynamic client registration") {
		t.Fatalf("want a clear 'no dynamic client registration' error, got %v", err)
	}
}

// TestDiscoverAndRegister_BlocksPrivateHost proves the SSRF guard is wired into the
// production discovery client (v1.3.10 ABORT C2a): a server URL that points discovery at
// a private/loopback/metadata address must be refused, so a compromised or DNS-rebound
// MCP endpoint cannot drive the daemon at internal infrastructure. Uses the DEFAULT
// (guarded) client, not the unguarded test seam.
func TestDiscoverAndRegister_BlocksPrivateHost(t *testing.T) {
	for _, host := range []string{"http://127.0.0.1:1/", "http://169.254.169.254/", "http://10.0.0.5/"} {
		_, err := DiscoverAndRegister(context.Background(), host, 18790, nil)
		if err == nil || !strings.Contains(err.Error(), "egress blocked") {
			t.Errorf("discovery against %s must be egress-blocked, got %v", host, err)
		}
	}
}

// useUnguardedOAuthClient points the OAuth discovery client at a plain client for the
// duration of a test so the RFC-chain protocol tests can reach a loopback httptest
// server. The production client is SSRF-guarded and blocks loopback by design (covered by
// TestDiscoverAndRegister_BlocksPrivateHost and internal/netguard).
func useUnguardedOAuthClient(t *testing.T) {
	t.Helper()
	prev := oauthHTTPClient
	oauthHTTPClient = &http.Client{}
	t.Cleanup(func() { oauthHTTPClient = prev })
}
