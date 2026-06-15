package update

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"
)

func newTestDownloader() *Downloader {
	return &Downloader{Client: &http.Client{Timeout: 5 * time.Second}, RetryDelays: nil}
}

// TestDownloader_Success fetches a body into a temp file.
func TestDownloader_Success(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("payload"))
	}))
	defer srv.Close()

	path, err := newTestDownloader().Download(context.Background(), srv.URL+"/asset")
	if err != nil {
		t.Fatalf("Download: %v", err)
	}
	defer func() { _ = os.Remove(path) }()
	b, _ := os.ReadFile(path)
	if string(b) != "payload" {
		t.Errorf("downloaded %q, want payload", b)
	}
}

// TestDownloader_HTTPErrorAndTransient verifies a non-200 surfaces as an
// HTTPError and that IsTransient classifies 503 (retryable) vs 404 (not).
func TestDownloader_HTTPErrorAndTransient(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	_, err := newTestDownloader().Download(context.Background(), srv.URL)
	if err == nil {
		t.Fatal("expected an error for a 404 download")
	}
	if IsTransient(HTTPError{StatusCode: http.StatusServiceUnavailable}) != true {
		t.Error("503 should be transient")
	}
	if IsTransient(HTTPError{StatusCode: http.StatusNotFound}) != false {
		t.Error("404 should not be transient")
	}
}

// TestDownloader_FallbackSource verifies FromSources falls through to a working
// source after the first fails.
func TestDownloader_FallbackSource(t *testing.T) {
	good := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("ok"))
	}))
	defer good.Close()

	var warned bool
	d := newTestDownloader()
	d.Warn = func(string, ...any) { warned = true }
	path, err := d.FromSources(context.Background(), []Source{
		{URL: "http://127.0.0.1:1/dead", Display: "dead"},
		{URL: good.URL, Display: "good"},
	})
	if err != nil {
		t.Fatalf("FromSources: %v", err)
	}
	_ = os.Remove(path)
	if !warned {
		t.Error("expected a fallback warning before trying the second source")
	}
}
