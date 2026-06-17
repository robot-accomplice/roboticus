package update

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

// voiceExtractor mirrors the cmd-side voice-runtime policy closely enough for
// the path-safety regression below (mode is immaterial to these cases).
func voiceExtractor() Extractor {
	return Extractor{Kind: "voice runtime", Mode: func(string) fs.FileMode { return 0o644 }}
}

// tarGzWith builds a .tar.gz in memory from headers (a Typeflag==TypeDir entry
// is a directory; otherwise a regular file with body) and writes it to a temp
// file, returning the path.
func tarGzWith(t *testing.T, headers []*tar.Header, bodies []string) string {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for i, h := range headers {
		if err := tw.WriteHeader(h); err != nil {
			t.Fatalf("write header %q: %v", h.Name, err)
		}
		if h.Typeflag != tar.TypeDir && bodies[i] != "" {
			if _, err := tw.Write([]byte(bodies[i])); err != nil {
				t.Fatalf("write body %q: %v", h.Name, err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("close tar: %v", err)
	}
	if err := gz.Close(); err != nil {
		t.Fatalf("close gzip: %v", err)
	}
	archive := filepath.Join(t.TempDir(), "voice.tar.gz")
	if err := os.WriteFile(archive, buf.Bytes(), 0o644); err != nil {
		t.Fatalf("write archive: %v", err)
	}
	return archive
}

// TestExtractor_TarGz_RootEntry pins the v1.1.6 hotfix: a voice-runtime tar
// carrying the conventional "./" root entry (most tar tools emit it as the
// first record) must extract cleanly. Before the fix SafeArchiveTarget rejected
// the "." root as "unsafe archive path", so the voice-runtime refresh failed on
// every upgrade since v1.1.0 with: `Warning: ... unsafe archive path "./"`.
func TestExtractor_TarGz_RootEntry(t *testing.T) {
	const body = "model-bytes"
	archive := tarGzWith(t,
		[]*tar.Header{
			{Name: "./", Mode: 0o755, Typeflag: tar.TypeDir},
			{Name: "./piper/en_US-lessac-low.onnx", Mode: 0o644, Size: int64(len(body))},
		},
		[]string{"", body},
	)

	dest := filepath.Join(t.TempDir(), "out")
	if err := voiceExtractor().TarGz(archive, dest); err != nil {
		t.Fatalf("extract failed on a './'-rooted archive: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(dest, "piper", "en_US-lessac-low.onnx"))
	if err != nil {
		t.Fatalf("expected extracted model file: %v", err)
	}
	if string(got) != body {
		t.Fatalf("model content = %q, want %q", got, body)
	}
}

// TestExtractor_TarGz_TraversalStillRejected confirms the hotfix does not weaken
// path-traversal protection: an entry escaping the dest root still errors.
func TestExtractor_TarGz_TraversalStillRejected(t *testing.T) {
	archive := tarGzWith(t,
		[]*tar.Header{
			{Name: "./", Mode: 0o755, Typeflag: tar.TypeDir},
			{Name: "../escape.txt", Mode: 0o644, Size: 5},
		},
		[]string{"", "pwned"},
	)
	if err := voiceExtractor().TarGz(archive, filepath.Join(t.TempDir(), "out")); err == nil {
		t.Fatal("expected a path-traversal entry to be rejected, got nil")
	}
}
