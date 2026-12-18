package oauth

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestGeneratePKCEProducesS256Challenge(t *testing.T) {
	pkce, err := GeneratePKCE()
	if err != nil {
		t.Fatalf("GeneratePKCE: %v", err)
	}
	if len(pkce.Verifier) < 43 || len(pkce.Verifier) > 128 {
		t.Fatalf("verifier length = %d, want RFC7636 range", len(pkce.Verifier))
	}
	if pkce.Method != "S256" {
		t.Fatalf("method = %q, want S256", pkce.Method)
	}
	sum := sha256.Sum256([]byte(pkce.Verifier))
	want := base64.RawURLEncoding.EncodeToString(sum[:])
	if pkce.Challenge != want {
		t.Fatalf("challenge mismatch: got %q want %q", pkce.Challenge, want)
	}
	if strings.Contains(pkce.Verifier, "=") || strings.Contains(pkce.Challenge, "=") {
		t.Fatalf("PKCE values must use raw URL encoding without padding: %#v", pkce)
	}
}

func TestExchangeCodeForTokenPostsPKCEFormAndComputesExpiry(t *testing.T) {
	useUnguardedTokenClient(t)
	var got url.Values
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Fatalf("method = %s, want POST", r.Method)
		}
		if ct := r.Header.Get("Content-Type"); ct != "application/x-www-form-urlencoded" {
			t.Fatalf("content-type = %q", ct)
		}
		if err := r.ParseForm(); err != nil {
			t.Fatalf("ParseForm: %v", err)
		}
		got = r.PostForm
		_ = json.NewEncoder(w).Encode(OAuthToken{
			AccessToken:  "access-token",
			TokenType:    "Bearer",
			RefreshToken: "refresh-token",
			ExpiresIn:    60,
			Scope:        "read write",
		})
	}))
	defer srv.Close()

	before := time.Now()
	token, err := exchangeCodeForTokenWithSecret(context.Background(), srv.URL, "client-id", "", "auth-code", "http://localhost/callback", "verifier")
	if err != nil {
		t.Fatalf("exchangeCodeForToken: %v", err)
	}
	if got.Get("grant_type") != "authorization_code" ||
		got.Get("client_id") != "client-id" ||
		got.Get("code") != "auth-code" ||
		got.Get("redirect_uri") != "http://localhost/callback" ||
		got.Get("code_verifier") != "verifier" {
		t.Fatalf("unexpected token exchange form: %v", got)
	}
	if token.AccessToken != "access-token" || token.RefreshToken != "refresh-token" || token.TokenType != "Bearer" {
		t.Fatalf("unexpected token: %#v", token)
	}
	if token.ExpiresAt.Before(before) || token.ExpiresAt.After(time.Now().Add(2*time.Minute)) {
		t.Fatalf("ExpiresAt was not derived from ExpiresIn: %s", token.ExpiresAt)
	}
}

func TestRefreshOAuthTokenPostsRefreshGrant(t *testing.T) {
	useUnguardedTokenClient(t)
	var got url.Values
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			t.Fatalf("ParseForm: %v", err)
		}
		got = r.PostForm
		_, _ = w.Write([]byte(`{"access_token":"new-access","token_type":"Bearer","expires_in":30}`))
	}))
	defer srv.Close()

	token, err := RefreshOAuthToken(context.Background(), srv.URL, "client-id", "old-refresh")
	if err != nil {
		t.Fatalf("RefreshOAuthToken: %v", err)
	}
	if got.Get("grant_type") != "refresh_token" ||
		got.Get("client_id") != "client-id" ||
		got.Get("refresh_token") != "old-refresh" {
		t.Fatalf("unexpected refresh form: %v", got)
	}
	if token.AccessToken != "new-access" || token.TokenType != "Bearer" || token.ExpiresAt.IsZero() {
		t.Fatalf("unexpected refreshed token: %#v", token)
	}
}

func TestExchangeCodeForTokenHonorsContextCancellation(t *testing.T) {
	useUnguardedTokenClient(t)
	block := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-block
	}))
	defer srv.Close()
	defer close(block)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := exchangeCodeForTokenWithSecret(ctx, srv.URL, "client-id", "", "auth-code", "http://localhost/callback", "verifier"); err == nil {
		t.Fatalf("expected canceled exchange to fail")
	}
}

// TestTokenClientBlocksPrivateHost proves the SSRF guard is wired into the production
// token client (v1.3.10 ABORT C2a): a token_endpoint that resolves to a private/metadata
// address is refused, so an authorization server discovered from MCP metadata cannot
// point the token exchange/refresh at internal infrastructure. Uses the DEFAULT (guarded)
// client, not the unguarded test seam.
func TestTokenClientBlocksPrivateHost(t *testing.T) {
	for _, u := range []string{"http://127.0.0.1:1/token", "http://169.254.169.254/token"} {
		if _, err := RefreshOAuthToken(context.Background(), u, "client-id", "refresh"); err == nil || !strings.Contains(err.Error(), "egress blocked") {
			t.Errorf("refresh against %s must be egress-blocked, got %v", u, err)
		}
	}
}

// useUnguardedTokenClient points the token client at a plain client for the duration of a
// test so the protocol tests can reach a loopback httptest server. The production client
// is SSRF-guarded and blocks loopback by design (covered by TestTokenClientBlocksPrivateHost
// and internal/netguard).
func useUnguardedTokenClient(t *testing.T) {
	t.Helper()
	prev := tokenHTTPClient
	tokenHTTPClient = &http.Client{}
	t.Cleanup(func() { tokenHTTPClient = prev })
}

// Google installed-app clients must send client_secret on a refresh, or the token endpoint
// answers invalid_client. A public client (MCP, Microsoft) has no secret and must not send an
// empty client_secret field: some servers refuse a blank secret as a bad credential.
func TestRefreshOAuthTokenWithSecretSendsTheSecretOnlyWhenSet(t *testing.T) {
	useUnguardedTokenClient(t)
	var got url.Values
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			t.Fatalf("ParseForm: %v", err)
		}
		got = r.PostForm
		_, _ = w.Write([]byte(`{"access_token":"a","expires_in":60}`))
	}))
	defer srv.Close()

	if _, err := RefreshOAuthTokenWithSecret(context.Background(), srv.URL, "cid", "s3cret", "rt"); err != nil {
		t.Fatalf("refresh with secret: %v", err)
	}
	if got.Get("client_secret") != "s3cret" {
		t.Fatalf("client_secret = %q, want s3cret", got.Get("client_secret"))
	}
	if _, err := RefreshOAuthToken(context.Background(), srv.URL, "cid", "rt"); err != nil {
		t.Fatalf("refresh without secret: %v", err)
	}
	if _, present := got["client_secret"]; present {
		t.Fatalf("a public-client refresh sent client_secret: %v", got)
	}
}
