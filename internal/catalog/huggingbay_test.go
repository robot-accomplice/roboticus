package catalog

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// hbFixture mirrors the real Hugging Bay /api/downloadable-files response shape
// (verified live 2026-07-09): a file-centric rows array mixing GGUF, non-GGUF,
// projector, and hash-less rows across repos, so the tests prove the exact
// filtering + mapping the source must do. Subdir downloadUrls are URL-encoded, as
// the live API returns them.
const hbFixture = `{
  "rows": [
    {"repo":"acme/chat-GGUF","filePath":"chat-Q4_K_M.gguf","format":"gguf","sizeBytes":300,"sha256":"AAA111","license":"apache-2.0","downloadUrl":"/api/downloads/hf-model-acme-chat-gguf/chat-Q4_K_M.gguf"},
    {"repo":"acme/chat-GGUF","filePath":"chat-Q8_0.gguf","format":"gguf","sizeBytes":900,"sha256":"BBB222","license":"apache-2.0","downloadUrl":"/api/downloads/hf-model-acme-chat-gguf/chat-Q8_0.gguf"},
    {"repo":"acme/chat-GGUF","filePath":"sub/chat-Q3_K_M.gguf","format":"gguf","sizeBytes":200,"sha256":"CCC333","license":"apache-2.0","downloadUrl":"/api/downloads/hf-model-acme-chat-gguf/sub%2Fchat-Q3_K_M.gguf"},
    {"repo":"acme/chat-GGUF","filePath":"mmproj-chat.gguf","format":"gguf","sizeBytes":50,"sha256":"DDD444","license":"apache-2.0","downloadUrl":"/api/downloads/hf-model-acme-chat-gguf/mmproj-chat.gguf"},
    {"repo":"acme/chat-GGUF","filePath":"config.json","format":"json","sizeBytes":10,"sha256":"EEE555","license":"apache-2.0","downloadUrl":"/api/downloads/hf-model-acme-chat-gguf/config.json"},
    {"repo":"acme/nohash-GGUF","filePath":"model-Q4_K_M.gguf","format":"gguf","sizeBytes":100,"sha256":"","license":"apache-2.0","downloadUrl":"/api/downloads/x/model.gguf"},
    {"repo":"other/restricted-GGUF","filePath":"model-Q4_K_M.gguf","format":"gguf","sizeBytes":100,"sha256":"FFF666","license":"cc-by-nc-4.0","downloadUrl":"/api/downloads/y/model.gguf"}
  ]
}`

func hbTestSource(t *testing.T) Source {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/downloadable-files" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(hbFixture))
	}))
	t.Cleanup(srv.Close)

	prev := huggingBayBaseURL
	huggingBayBaseURL = srv.URL
	t.Cleanup(func() { huggingBayBaseURL = prev })

	src, err := ByName("huggingbay", srv.Client())
	if err != nil {
		t.Fatalf("ByName(huggingbay): %v", err)
	}
	return src
}

func TestHuggingBaySearch_FiltersAndDedups(t *testing.T) {
	src := hbTestSource(t)
	got, err := src.Search(context.Background(), "chat", 24)
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	// Only acme/chat-GGUF: it has permissive GGUFs and matches "chat". acme/nohash
	// is dropped (no hash), other/restricted is dropped (non-permissive license) and
	// also would not match "chat".
	if len(got) != 1 || got[0].Repo != "acme/chat-GGUF" {
		t.Fatalf("Search = %+v, want single acme/chat-GGUF", got)
	}
	if got[0].License != "apache-2.0" {
		t.Errorf("license = %q, want apache-2.0", got[0].License)
	}
}

func TestHuggingBaySearch_DropsNonPermissive(t *testing.T) {
	src := hbTestSource(t)
	got, err := src.Search(context.Background(), "restricted", 24)
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("Search(restricted) = %+v, want none (non-permissive license hidden)", got)
	}
}

func TestHuggingBayListGGUFs_SkipsAndSortsAndBuildsURL(t *testing.T) {
	src := hbTestSource(t)
	got, err := src.ListGGUFs(context.Background(), "acme/chat-GGUF")
	if err != nil {
		t.Fatalf("ListGGUFs: %v", err)
	}
	// Kept: 3 real GGUFs (Q3_K_M 200, Q4_K_M 300, Q8_0 900), smallest first.
	// Dropped: mmproj (projector), config.json (non-gguf).
	if len(got) != 3 {
		t.Fatalf("ListGGUFs len = %d (%+v), want 3", len(got), got)
	}
	if got[0].File != "sub/chat-Q3_K_M.gguf" || got[1].File != "chat-Q4_K_M.gguf" || got[2].File != "chat-Q8_0.gguf" {
		t.Fatalf("not sorted smallest-first: %v / %v / %v", got[0].File, got[1].File, got[2].File)
	}
	// URL is absolute (base + root-relative row path), Revision empty, SHA lowercased.
	want := huggingBayBaseURL + "/api/downloads/hf-model-acme-chat-gguf/sub%2Fchat-Q3_K_M.gguf"
	if got[0].URL != want {
		t.Errorf("URL = %q, want %q", got[0].URL, want)
	}
	if got[0].Revision != "" {
		t.Errorf("Revision = %q, want empty (Hugging Bay hosts by URL)", got[0].Revision)
	}
	if got[0].SHA256 != "ccc333" {
		t.Errorf("SHA256 = %q, want lowercased ccc333", got[0].SHA256)
	}
	if got[1].Quant != "Q4_K_M" {
		t.Errorf("Quant = %q, want Q4_K_M", got[1].Quant)
	}
}

func TestHuggingBayResolve_PrefersQ4KM(t *testing.T) {
	src := hbTestSource(t)
	got, err := src.Resolve(context.Background(), "acme/chat-GGUF")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if got.File != "chat-Q4_K_M.gguf" {
		t.Fatalf("Resolve picked %q, want the Q4_K_M quant", got.File)
	}
}

func TestHuggingBayResolveFile_FoundAndMissing(t *testing.T) {
	src := hbTestSource(t)
	got, err := src.ResolveFile(context.Background(), "acme/chat-GGUF", "chat-Q8_0.gguf")
	if err != nil {
		t.Fatalf("ResolveFile: %v", err)
	}
	if got.File != "chat-Q8_0.gguf" || got.Size != 900 {
		t.Fatalf("ResolveFile = %+v, want chat-Q8_0.gguf/900", got)
	}
	if _, err := src.ResolveFile(context.Background(), "acme/chat-GGUF", "nope.gguf"); err == nil {
		t.Error("ResolveFile(nope.gguf) = nil error, want not-found error")
	}
}

func TestHuggingBayListGGUFs_UnknownRepoErrors(t *testing.T) {
	src := hbTestSource(t)
	_, err := src.ListGGUFs(context.Background(), "does/not-exist")
	if err == nil || !strings.Contains(err.Error(), "no hosted GGUF") {
		t.Fatalf("ListGGUFs(unknown) err = %v, want a no-hosted-GGUF error", err)
	}
}
