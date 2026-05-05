package updatecmd

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestCompareVersions(t *testing.T) {
	tests := []struct {
		a, b string
		want int
	}{
		{"2026.04.05", "2026.04.05", 0},
		{"2026.04.06", "2026.04.05", 1},
		{"2026.04.04", "2026.04.05", -1},
		{"v1.2.0", "1.10.0", -1},
	}

	for _, tt := range tests {
		if got := compareVersions(tt.a, tt.b); got != tt.want {
			t.Fatalf("compareVersions(%q, %q) = %d, want %d", tt.a, tt.b, got, tt.want)
		}
	}
}

func TestCheckForUpdate(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"tag_name":"v2026.04.10","html_url":"https://example.com/release"}`))
	}))
	defer server.Close()

	origURL := updateCheckURL
	origClient := UpdateHTTPClient
	updateCheckURL = server.URL
	UpdateHTTPClient = server.Client()
	defer func() {
		updateCheckURL = origURL
		UpdateHTTPClient = origClient
	}()

	rel, upToDate, err := checkForUpdate(context.Background(), "2026.04.05")
	if err != nil {
		t.Fatalf("checkForUpdate returned error: %v", err)
	}
	if rel.TagName != "v2026.04.10" {
		t.Fatalf("tag_name = %q", rel.TagName)
	}
	if upToDate {
		t.Fatal("expected update to be available")
	}
}

func TestCheckForUpdate_DevBuildNeverClaimsUpToDate(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"tag_name":"v2026.04.10","html_url":"https://example.com/release"}`))
	}))
	defer server.Close()

	origURL := updateCheckURL
	origClient := UpdateHTTPClient
	updateCheckURL = server.URL
	UpdateHTTPClient = server.Client()
	defer func() {
		updateCheckURL = origURL
		UpdateHTTPClient = origClient
	}()

	_, upToDate, err := checkForUpdate(context.Background(), "dev")
	if err != nil {
		t.Fatalf("checkForUpdate returned error: %v", err)
	}
	if upToDate {
		t.Fatal("dev build should not report up to date")
	}
}

func TestCheckForUpdate_404ClassifiedAsReleaseLookupFailure(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer server.Close()

	origURL := updateCheckURL
	origClient := UpdateHTTPClient
	updateCheckURL = server.URL
	UpdateHTTPClient = server.Client()
	defer func() {
		updateCheckURL = origURL
		UpdateHTTPClient = origClient
	}()

	_, _, err := checkForUpdate(context.Background(), "1.0.3")
	if err == nil {
		t.Fatal("expected release lookup error")
	}
	msg := err.Error()
	if !strings.Contains(msg, "release lookup failed") || !strings.Contains(msg, "404 Not Found") || !strings.Contains(msg, server.URL) {
		t.Fatalf("unexpected 404 error: %v", err)
	}
}

func TestRunUpdateMaintenance_DoesNotUseDaemonAPILoopback(t *testing.T) {
	src, err := os.ReadFile("update.go")
	if err != nil {
		t.Fatalf("read update.go: %v", err)
	}
	text := string(src)
	for _, banned := range []string{
		`APIGet("/api/health"`,
		`APIGet("/api/config"`,
		`APIGet("/api/keystore/status"`,
		"func refreshOAuthTokens(",
	} {
		if strings.Contains(text, banned) {
			t.Fatalf("update maintenance still contains daemon API/no-op path %q", banned)
		}
	}
}
