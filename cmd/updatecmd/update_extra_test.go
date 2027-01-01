package updatecmd

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"roboticus/internal/update"
)

func TestCheckForUpdate_NonOKStatus(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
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

	_, _, err := checkForUpdate(context.Background(), "1.0.0")
	if err == nil {
		t.Fatal("expected error for 403 response")
	}
}

func TestCheckForUpdate_EmptyTagName(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"tag_name":"","html_url":"https://example.com"}`))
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

	_, _, err := checkForUpdate(context.Background(), "1.0.0")
	if err == nil {
		t.Fatal("expected error for empty tag_name")
	}
}

func TestCheckForUpdate_InvalidJSON(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`not valid json`))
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

	_, _, err := checkForUpdate(context.Background(), "1.0.0")
	if err == nil {
		t.Fatal("expected error for invalid JSON")
	}
}

func TestCheckForUpdate_UpToDate(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"tag_name":"v1.0.0","html_url":"https://example.com"}`))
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

	_, upToDate, err := checkForUpdate(context.Background(), "1.0.0")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !upToDate {
		t.Fatal("expected up to date when versions match")
	}
}

func TestCheckForUpdate_NoHTMLURL(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"tag_name":"v2.0.0"}`))
	}))
	defer server.Close()

	origURL := updateCheckURL
	origClient := UpdateHTTPClient
	origReleases := updateReleasesURL
	updateCheckURL = server.URL
	UpdateHTTPClient = server.Client()
	defer func() {
		updateCheckURL = origURL
		UpdateHTTPClient = origClient
		updateReleasesURL = origReleases
	}()

	rel, _, err := checkForUpdate(context.Background(), "1.0.0")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	// When html_url is empty, it should default to updateReleasesURL.
	if rel.HTMLURL != updateReleasesURL {
		t.Errorf("expected HTMLURL=%q, got %q", updateReleasesURL, rel.HTMLURL)
	}
}

func TestCompareVersions_Extended(t *testing.T) {
	tests := []struct {
		a, b string
		want int
	}{
		// Equal versions.
		{"1.0.0", "1.0.0", 0},
		{"v1.0.0", "1.0.0", 0},
		// Different lengths.
		{"1.0", "1.0.0", 0},
		{"1.0.1", "1.0", 1},
		{"1.0", "1.0.1", -1},
		// Numeric vs string comparison.
		{"1.2.3", "1.10.3", -1},
		// Non-numeric parts.
		{"1.0.0-alpha", "1.0.0-beta", -1},
		{"1.0.0-beta", "1.0.0-alpha", 1},
	}
	for _, tt := range tests {
		if got := compareVersions(tt.a, tt.b); got != tt.want {
			t.Errorf("compareVersions(%q, %q) = %d, want %d", tt.a, tt.b, got, tt.want)
		}
	}
}

func TestParseChecksumFile_EmptyLines(t *testing.T) {
	dir := t.TempDir()
	content := "\n\nabc123  roboticus-linux-amd64\n\n\ndef456  roboticus-darwin-arm64\n\n"
	path := dir + "/SHA256SUMS.txt"
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	checksums, err := update.ParseChecksumFile(path)
	if err != nil {
		t.Fatalf("parseChecksumFile: %v", err)
	}
	if len(checksums) != 2 {
		t.Fatalf("expected 2 entries, got %d", len(checksums))
	}
}

func TestParseChecksumFile_NonExistent(t *testing.T) {
	_, err := update.ParseChecksumFile("/nonexistent/path/SHA256SUMS.txt")
	if err == nil {
		t.Fatal("expected error for nonexistent file")
	}
}

func TestVerifyChecksum_NonExistentFile(t *testing.T) {
	err := update.VerifyChecksum("/nonexistent/path/binary", "abc123")
	if err == nil {
		t.Fatal("expected error for nonexistent file")
	}
}

func TestDownloadFile_ConnectionRefused(t *testing.T) {
	origClient := UpdateHTTPClient
	UpdateHTTPClient = &http.Client{}
	defer func() { UpdateHTTPClient = origClient }()

	_, err := downloadFile(context.Background(), "http://127.0.0.1:1/binary")
	if err == nil {
		t.Fatal("expected connection error")
	}
}

func TestDownloadFile_RetriesTransientHTTPFailure(t *testing.T) {
	attempts := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts++
		if attempts == 1 {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		_, _ = w.Write([]byte("ok"))
	}))
	defer server.Close()

	origClient := UpdateHTTPClient
	origDelays := updateDownloadRetryDelays
	origWarning := updateDownloadRetryWarning
	UpdateHTTPClient = server.Client()
	updateDownloadRetryDelays = []time.Duration{0}
	updateDownloadRetryWarning = func(string, ...any) {}
	defer func() {
		UpdateHTTPClient = origClient
		updateDownloadRetryDelays = origDelays
		updateDownloadRetryWarning = origWarning
	}()

	path, err := downloadFile(context.Background(), server.URL+"/asset")
	if err != nil {
		t.Fatalf("downloadFile: %v", err)
	}
	defer func() { _ = os.Remove(path) }()
	if attempts != 2 {
		t.Fatalf("attempts = %d, want 2", attempts)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read downloaded file: %v", err)
	}
	if string(data) != "ok" {
		t.Fatalf("downloaded data = %q, want ok", data)
	}
}

func TestDownloadReleaseAsset_FallsBackToAPIURLAfterTransientBrowserFailure(t *testing.T) {
	var browserAttempts int
	var apiAttempts int
	var apiAcceptHeader string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/browser":
			browserAttempts++
			w.WriteHeader(http.StatusBadGateway)
		case "/api":
			apiAttempts++
			apiAcceptHeader = r.Header.Get("Accept")
			_, _ = w.Write([]byte("checksum-data"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	origClient := UpdateHTTPClient
	origDelays := updateDownloadRetryDelays
	origWarning := updateDownloadRetryWarning
	UpdateHTTPClient = server.Client()
	updateDownloadRetryDelays = nil
	updateDownloadRetryWarning = func(string, ...any) {}
	defer func() {
		UpdateHTTPClient = origClient
		updateDownloadRetryDelays = origDelays
		updateDownloadRetryWarning = origWarning
	}()

	path, err := downloadReleaseAsset(context.Background(), ReleaseAsset{
		Name:               "SHA256SUMS.txt",
		BrowserDownloadURL: server.URL + "/browser",
		APIURL:             server.URL + "/api",
	})
	if err != nil {
		t.Fatalf("downloadReleaseAsset: %v", err)
	}
	defer func() { _ = os.Remove(path) }()
	if browserAttempts != 1 {
		t.Fatalf("browserAttempts = %d, want 1", browserAttempts)
	}
	if apiAttempts != 1 {
		t.Fatalf("apiAttempts = %d, want 1", apiAttempts)
	}
	if apiAcceptHeader != "application/octet-stream" {
		t.Fatalf("Accept header = %q, want application/octet-stream", apiAcceptHeader)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read downloaded file: %v", err)
	}
	if string(data) != "checksum-data" {
		t.Fatalf("downloaded data = %q, want checksum-data", data)
	}
}

func TestCopyFile_SourceNotFound(t *testing.T) {
	err := copyFile("/nonexistent/src", t.TempDir()+"/dst")
	if err == nil {
		t.Fatal("expected error for nonexistent source")
	}
}

func TestCopyFile_BadDest(t *testing.T) {
	dir := t.TempDir()
	src := dir + "/src"
	if err := os.WriteFile(src, []byte("data"), 0o644); err != nil {
		t.Fatal(err)
	}

	err := copyFile(src, "/nonexistent/dir/dst")
	if err == nil {
		t.Fatal("expected error for bad destination directory")
	}
}
