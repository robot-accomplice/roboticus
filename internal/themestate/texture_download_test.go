package themestate

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"roboticus/internal/httpx"
)

// A texture over the size cap is refused and its partial file removed: a theme install must
// not fill the disk from one oversized or endless response.
func TestDownloadThemeTextureFileRefusesOversizedBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(strings.Repeat("x", 64)))
	}))
	defer srv.Close()
	saved := themeTextureClient
	themeTextureClient = srv.Client() // the guard refuses loopback; this test checks the size cap
	defer func() { themeTextureClient = saved }()

	path := filepath.Join(t.TempDir(), "tex.png")
	err := downloadThemeTextureFile(context.Background(), srv.URL, path, 32)
	if !errors.Is(err, httpx.ErrBodyTooLarge) {
		t.Fatalf("err = %v, want ErrBodyTooLarge", err)
	}
	if _, statErr := os.Stat(path); !os.IsNotExist(statErr) {
		t.Errorf("partial texture left on disk: %v", statErr)
	}
	if err := downloadThemeTextureFile(context.Background(), srv.URL, path, 64); err != nil {
		t.Errorf("body at the cap refused: %v", err)
	}
}

// The texture client goes through the egress guard, so a texture URL cannot reach a loopback or
// metadata address.
func TestThemeTextureClientRefusesLoopback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer srv.Close()
	err := downloadThemeTextureFile(context.Background(), srv.URL, filepath.Join(t.TempDir(), "t"), 1<<10)
	if err == nil || !strings.Contains(err.Error(), "egress blocked") {
		t.Fatalf("err = %v, want an egress-blocked refusal", err)
	}
}
