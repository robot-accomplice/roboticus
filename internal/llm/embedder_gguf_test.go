package llm

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
)

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// ggufServer serves fixed bytes at the resolve path and counts hits so tests can
// assert idempotency (no re-download when the file is already valid).
func ggufServer(t *testing.T, body []byte) (*httptest.Server, *int64) {
	t.Helper()
	var hits int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt64(&hits, 1)
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)
	return srv, &hits
}

// specFor builds a spec whose DownloadURL points at the test server by encoding
// the full URL into Repo and leaving revision/file as path segments the handler
// ignores.
func specFor(srv *httptest.Server, body []byte) GGUFSpec {
	return GGUFSpec{
		Repo:     "x", // unused: handler serves the same body for any path
		Revision: "rev",
		File:     "model.gguf",
		SHA256:   sha256Hex(body),
		Size:     int64(len(body)),
	}
}

// provisionFromServer rewrites the spec's URL to the test server by overriding
// via a tiny client transport, since DownloadURL is fixed to huggingface.co.
func provisionFromServer(ctx context.Context, t *testing.T, srv *httptest.Server, spec GGUFSpec, dest string, onStatus func(string)) error {
	t.Helper()
	client := &http.Client{Transport: redirectTransport{target: srv.URL}}
	return ProvisionGGUF(ctx, spec, dest, client, onStatus, nil)
}

// redirectTransport sends every request to the test server regardless of the
// pinned huggingface.co URL, so production URL construction stays untouched.
type redirectTransport struct{ target string }

func (rt redirectTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	u, err := req.URL.Parse(rt.target)
	if err != nil {
		return nil, err
	}
	req.URL.Scheme, req.URL.Host = u.Scheme, u.Host
	return http.DefaultTransport.RoundTrip(req)
}

func TestProvisionGGUF_DownloadsAndVerifies(t *testing.T) {
	body := []byte("fake-gguf-content-bytes")
	srv, hits := ggufServer(t, body)
	spec := specFor(srv, body)
	dest := filepath.Join(t.TempDir(), "sub", "model.gguf")

	if err := provisionFromServer(context.Background(), t, srv, spec, dest, nil); err != nil {
		t.Fatalf("provision: %v", err)
	}
	got, err := os.ReadFile(dest)
	if err != nil {
		t.Fatalf("read placed file: %v", err)
	}
	if string(got) != string(body) {
		t.Fatalf("placed content = %q, want %q", got, body)
	}
	if *hits != 1 {
		t.Fatalf("expected 1 download, got %d", *hits)
	}
}

func TestProvisionGGUF_FailsClosedOnHashMismatch(t *testing.T) {
	body := []byte("the-actual-served-bytes")
	srv, _ := ggufServer(t, body)
	spec := specFor(srv, body)
	spec.SHA256 = sha256Hex([]byte("a-different-expected-content")) // pin won't match
	dest := filepath.Join(t.TempDir(), "model.gguf")

	err := provisionFromServer(context.Background(), t, srv, spec, dest, nil)
	if err == nil {
		t.Fatal("expected hash-mismatch error")
	}
	if _, statErr := os.Stat(dest); !os.IsNotExist(statErr) {
		t.Fatal("a mismatched download must not leave a file at dest (fail-closed)")
	}
}

func TestProvisionGGUF_FailsClosedOnSizeMismatch(t *testing.T) {
	body := []byte("twelve-bytes-here-and-more")
	srv, _ := ggufServer(t, body)
	spec := specFor(srv, body)
	spec.Size = spec.Size + 999 // wrong size, hash would also differ
	dest := filepath.Join(t.TempDir(), "model.gguf")

	if err := provisionFromServer(context.Background(), t, srv, spec, dest, nil); err == nil {
		t.Fatal("expected size-mismatch error")
	}
	if _, statErr := os.Stat(dest); !os.IsNotExist(statErr) {
		t.Fatal("size mismatch must not leave a file at dest")
	}
}

func TestProvisionGGUF_IdempotentSkipsValidFile(t *testing.T) {
	body := []byte("already-on-disk-and-valid")
	srv, hits := ggufServer(t, body)
	spec := specFor(srv, body)
	dest := filepath.Join(t.TempDir(), "model.gguf")
	if err := os.WriteFile(dest, body, 0o644); err != nil {
		t.Fatal(err)
	}

	if err := provisionFromServer(context.Background(), t, srv, spec, dest, nil); err != nil {
		t.Fatalf("provision: %v", err)
	}
	if *hits != 0 {
		t.Fatalf("valid existing file must not be re-downloaded; got %d hits", *hits)
	}
}

func TestProvisionGGUF_ReplacesCorruptFile(t *testing.T) {
	body := []byte("the-correct-bytes-now")
	srv, hits := ggufServer(t, body)
	spec := specFor(srv, body)
	dest := filepath.Join(t.TempDir(), "model.gguf")
	if err := os.WriteFile(dest, []byte("corrupt-truncated-junk"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := provisionFromServer(context.Background(), t, srv, spec, dest, nil); err != nil {
		t.Fatalf("provision: %v", err)
	}
	got, _ := os.ReadFile(dest)
	if string(got) != string(body) {
		t.Fatalf("corrupt file not replaced: got %q", got)
	}
	if *hits != 1 {
		t.Fatalf("expected 1 re-download for corrupt file, got %d", *hits)
	}
}

func TestBundledNomicGGUF_DownloadURLIsPinnedRevision(t *testing.T) {
	want := "https://huggingface.co/nomic-ai/nomic-embed-text-v1.5-GGUF/resolve/0188c9bf409793f810680a5a431e7b899c46104c/nomic-embed-text-v1.5.f16.gguf"
	if got := BundledNomicGGUF.DownloadURL(); got != want {
		t.Fatalf("download URL = %q, want %q", got, want)
	}
	// Guard the pin: a 64-hex SHA256 and the F16 size, so an accidental edit to
	// the spec that breaks reproducibility fails loudly here.
	if len(BundledNomicGGUF.SHA256) != 64 {
		t.Fatalf("pinned SHA256 must be 64 hex chars, got %d", len(BundledNomicGGUF.SHA256))
	}
	if BundledNomicGGUF.Size != 274290560 {
		t.Fatalf("pinned size changed unexpectedly: %d", BundledNomicGGUF.Size)
	}
}
