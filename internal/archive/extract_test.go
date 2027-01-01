package archive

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

// TestExtractor_TarGz_Symlink pins the embedder/voice runtime regression: the
// release runtime archives carry versioned-dylib symlink chains
// (libggml-cpu.dylib -> libggml-cpu.0.dylib -> libggml-cpu.0.15.1.dylib). Before
// this fix the extractor's typeflag switch had no TypeSymlink case, so the first
// symlink hit the default and aborted with `unsupported voice runtime archive
// entry "..."`, leaving a partial bin/ missing llama-server — the embedder then
// silently fell back to the n-gram floor on every install.
func TestExtractor_TarGz_Symlink(t *testing.T) {
	const body = "real-lib-bytes"
	archive := tarGzWith(t,
		[]*tar.Header{
			{Name: "./", Mode: 0o755, Typeflag: tar.TypeDir},
			{Name: "./bin/libggml-cpu.0.15.1.dylib", Mode: 0o755, Size: int64(len(body))},
			{Name: "./bin/libggml-cpu.0.dylib", Typeflag: tar.TypeSymlink, Linkname: "libggml-cpu.0.15.1.dylib"},
		},
		[]string{"", body, ""},
	)

	dest := filepath.Join(t.TempDir(), "out")
	if err := voiceExtractor().TarGz(archive, dest); err != nil {
		t.Fatalf("extract failed on an archive with a dylib symlink: %v", err)
	}
	link := filepath.Join(dest, "bin", "libggml-cpu.0.dylib")
	gotTarget, err := os.Readlink(link)
	if err != nil {
		t.Fatalf("expected an extracted symlink at %s: %v", link, err)
	}
	if gotTarget != "libggml-cpu.0.15.1.dylib" {
		t.Fatalf("symlink target = %q, want %q", gotTarget, "libggml-cpu.0.15.1.dylib")
	}
	// The link must resolve to the real file's bytes (chain intact).
	got, err := os.ReadFile(link)
	if err != nil {
		t.Fatalf("symlink does not resolve to a readable file: %v", err)
	}
	if string(got) != body {
		t.Fatalf("resolved content = %q, want %q", got, body)
	}
}

// TestExtractor_TarGz_RealEmbedderArchive extracts an actual published embedder
// runtime archive end to end, proving the symlink fix handles the real 60+ entry
// dylib tree (not just a synthetic one). It is env-guarded so CI without the
// artifact skips it: point ROBOTICUS_TEST_RUNTIME_ARCHIVE at a downloaded
// roboticus-embedder-*.tar.gz (or voice-piper-*.tar.gz) to run it.
func TestExtractor_TarGz_RealEmbedderArchive(t *testing.T) {
	archive := os.Getenv("ROBOTICUS_TEST_RUNTIME_ARCHIVE")
	if archive == "" {
		t.Skip("set ROBOTICUS_TEST_RUNTIME_ARCHIVE to a real runtime tar.gz to run this")
	}
	dest := filepath.Join(t.TempDir(), "out")
	if err := voiceExtractor().TarGz(archive, dest); err != nil {
		t.Fatalf("real runtime archive failed to extract: %v", err)
	}
	entries, err := os.ReadDir(filepath.Join(dest, "bin"))
	if err != nil {
		t.Fatalf("expected a populated bin/ after extraction: %v", err)
	}
	var sawRegular, sawResolvedSymlink bool
	for _, ent := range entries {
		full := filepath.Join(dest, "bin", ent.Name())
		if ent.Type()&os.ModeSymlink != 0 {
			// A symlink that stat()s without error resolves to a real target.
			if _, err := os.Stat(full); err == nil {
				sawResolvedSymlink = true
			}
			continue
		}
		if ent.Type().IsRegular() {
			if fi, err := os.Stat(full); err == nil && fi.Size() > 0 {
				sawRegular = true
			}
		}
	}
	if !sawRegular {
		t.Fatal("expected at least one non-empty regular file in bin/")
	}
	if !sawResolvedSymlink {
		t.Fatal("expected at least one extracted symlink to resolve to a real file")
	}
}

// TestExtractor_TarGz_SymlinkTraversalRejected confirms symlink support does not
// open a traversal hole: a symlink whose target escapes the dest root (absolute
// or via "..") must be rejected, never written.
func TestExtractor_TarGz_SymlinkTraversalRejected(t *testing.T) {
	for _, tc := range []struct {
		name     string
		linkname string
	}{
		{"absolute", "/etc/passwd"},
		{"dotdot-escape", "../../../../etc/passwd"},
		{"backslash-rooted", `\\server\share\evil`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			archive := tarGzWith(t,
				[]*tar.Header{
					{Name: "./", Mode: 0o755, Typeflag: tar.TypeDir},
					{Name: "./bin/evil.dylib", Typeflag: tar.TypeSymlink, Linkname: tc.linkname},
				},
				[]string{"", ""},
			)
			dest := filepath.Join(t.TempDir(), "out")
			if err := voiceExtractor().TarGz(archive, dest); err == nil {
				t.Fatalf("expected an escaping symlink target %q to be rejected, got nil", tc.linkname)
			}
			if _, err := os.Lstat(filepath.Join(dest, "bin", "evil.dylib")); err == nil {
				t.Fatal("escaping symlink must not be written to disk")
			}
		})
	}
}

// TestExtractor_TarGz_RejectsWriteThroughSymlinkedParent is the regression test
// for the v1.3.3 ABORT dealbreaker: lexical path validation keeps the entry NAME
// inside destRoot, but the kernel follows symlinks at write time. If a path
// component is a symlink (planted by an earlier entry, a prior extraction, or a
// concurrent writer) pointing outside the tree, a regular-file entry written
// "through" it would escape. ensureContainedParent must reject that, and nothing
// may land in the escaped location.
func TestExtractor_TarGz_RejectsWriteThroughSymlinkedParent(t *testing.T) {
	outside := t.TempDir() // attacker-controlled location outside destRoot
	dest := filepath.Join(t.TempDir(), "out")
	if err := os.MkdirAll(dest, 0o755); err != nil {
		t.Fatal(err)
	}
	// Simulate a symlinked parent component: dest/bin -> outside.
	if err := os.Symlink(outside, filepath.Join(dest, "bin")); err != nil {
		t.Fatalf("setup symlink: %v", err)
	}
	archive := tarGzWith(t,
		[]*tar.Header{
			{Name: "./bin/payload", Mode: 0o644, Typeflag: tar.TypeReg, Size: int64(len("PWNED"))},
		},
		[]string{"PWNED"},
	)
	if err := voiceExtractor().TarGz(archive, dest); err == nil {
		t.Fatal("expected a write through a symlinked parent to be rejected, got nil")
	}
	if _, err := os.Stat(filepath.Join(outside, "payload")); err == nil {
		t.Fatal("payload escaped destRoot through the symlinked parent")
	}
}
