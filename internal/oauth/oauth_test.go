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
	token, err := exchangeCodeForToken(context.Background(), srv.URL, "client-id", "auth-code", "http://localhost/callback", "verifier")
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
	block := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-block
	}))
	defer srv.Close()
	defer close(block)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := exchangeCodeForToken(ctx, srv.URL, "client-id", "auth-code", "http://localhost/callback", "verifier"); err == nil {
		t.Fatalf("expected canceled exchange to fail")
	}
}
