package llm

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"roboticus/internal/core"
)

// GGUFSpec pins a single GGUF model file to an immutable HuggingFace revision
// and its content hash. Pinning the revision (a commit SHA, not a branch) plus
// the SHA256 makes the bundled embedder reproducible and tamper-evident: this is
// the one new external trust boundary the sidecar introduces, and the hash is
// its control. A mismatch is fatal, never silently accepted.
type GGUFSpec struct {
	Repo     string // HuggingFace repo id, e.g. "nomic-ai/nomic-embed-text-v1.5-GGUF"
	Revision string // immutable commit SHA (NOT a branch name)
	File     string // file name within the repo
	SHA256   string // lowercase hex SHA256 of the file content (the Git-LFS oid)
	Size     int64  // expected byte size (fast pre-hash sanity check)
	// URL, when set, is the exact download URL to fetch the bytes from, overriding
	// the HuggingFace-derived resolve URL. It exists for alternative catalog sources
	// (e.g. Hugging Bay) whose hosted files are addressed by a self-contained URL
	// rather than a repo/revision/file triple. The SHA256 pin still governs
	// tamper-evidence: the origin of the URL is untrusted, the content hash is the
	// control (identical fail-closed verification as the HF path).
	URL string
}

// BundledNomicGGUF is the embedder the sidecar bundles: nomic-embed-text-v1.5 in
// F16, matching the precision Ollama's default nomic-embed-text serves so the
// vector space stays compatible with already-persisted embeddings. Values are
// the real pinned HuggingFace metadata (revision + Git-LFS content SHA256).
var BundledNomicGGUF = GGUFSpec{
	Repo:     "nomic-ai/nomic-embed-text-v1.5-GGUF",
	Revision: "0188c9bf409793f810680a5a431e7b899c46104c",
	File:     "nomic-embed-text-v1.5.f16.gguf",
	SHA256:   "f7af6f66802f4df86eda10fe9bbcfc75c39562bed48ef6ace719a251cf1c2fdb",
	Size:     274290560,
}

// DownloadURL returns the URL to fetch the pinned bytes from. An explicit spec.URL
// (an alternative catalog source such as Hugging Bay) wins verbatim; otherwise it
// builds the pinned-revision HuggingFace resolve URL. Using the commit SHA (not
// /main) guarantees the HF bytes can't change under us; for a URL source the
// SHA256 pin is what guarantees the same.
func (s GGUFSpec) DownloadURL() string {
	if u := strings.TrimSpace(s.URL); u != "" {
		return u
	}
	return fmt.Sprintf("https://huggingface.co/%s/resolve/%s/%s", s.Repo, s.Revision, s.File)
}

// embedderDirName is the instance-local subdirectory that holds the bundled
// embedder + chat GGUFs and the llama-server binaries. Centralized so the path
// is defined once across the provision, sidecar, and gc paths.
const embedderDirName = "embedder"

// GGUFCacheDir returns the directory where GGUF model weights are stored for
// cfg. When models.gguf_cache_dir is configured (KOP-173), that shared cache
// directory is used (expanding a leading "~/"); otherwise the instance-local
// <instanceDir>/embedder directory is used.
func GGUFCacheDir(cfg *core.Config) string {
	if cfg != nil {
		if raw := strings.TrimSpace(cfg.Models.GGUFCacheDir); raw != "" {
			if strings.HasPrefix(raw, "~/") {
				if home, err := os.UserHomeDir(); err == nil && home != "" {
					raw = filepath.Join(home, raw[2:])
				}
			}
			return filepath.Clean(raw)
		}
	}
	return filepath.Join(core.InstanceDir(cfg), embedderDirName)
}

// GGUFCacheReadOnly reports whether cfg points at a shared GGUF cache that this
// non-primary instance is forbidden from modifying or garbage-collecting (KOP-173).
func GGUFCacheReadOnly(cfg *core.Config) bool {
	return cfg != nil && strings.TrimSpace(cfg.Models.GGUFCacheDir) != "" && cfg.Models.GGUFCacheReadOnly
}

// EnsureGGUFCacheWritable checks whether cfg may write spec into its GGUF cache.
// When GGUFCacheReadOnly(cfg) is true, an existing SHA256-verified weight returns
// (alreadyValid=true, err=nil) so the caller skips ProvisionGGUF without writing;
// a missing or invalid weight fails loud so a non-primary instance never writes to
// the primary's shared cache (KOP-173).
func EnsureGGUFCacheWritable(cfg *core.Config, spec GGUFSpec) (alreadyValid bool, err error) {
	if !GGUFCacheReadOnly(cfg) {
		return false, nil
	}
	dest := BundledGGUFPath(cfg, spec)
	if existing, hashErr := FileSHA256(dest); hashErr == nil && existing == spec.SHA256 {
		return true, nil
	}
	return false, fmt.Errorf("shared GGUF cache %s is read-only and %s is missing or failed SHA256 verification; provision it from the primary instance",
		GGUFCacheDir(cfg), SafeArtifactBasename(spec.File))
}

// BundledGGUFPath is where a provisioned GGUF lives for a given config. It uses
// GGUFCacheDir(cfg) — the shared cache when models.gguf_cache_dir is set, or the
// instance-local embedder directory by default.
//
// The local file is stored under a CONTAINED basename: spec.File can originate from
// an untrusted HuggingFace repo tree path (the recursive=true tree carries verbatim
// paths), so a crafted "../../roboticus.toml" or an absolute path must never escape
// the cache dir as a write destination. SafeArtifactBasename collapses
// any directory/traversal segments to a single flat filename that filepath.Join
// cannot climb out of. The download URL still uses the full spec.File (see
// DownloadURL); only the on-disk destination is flattened. ProvisionGGUF fail-closes
// the residual empty/traversal-only case.
func BundledGGUFPath(cfg *core.Config, spec GGUFSpec) string {
	return filepath.Join(GGUFCacheDir(cfg), SafeArtifactBasename(spec.File))
}

// SafeArtifactBasename reduces an untrusted remote artifact path (a GGUF file, a
// whisper ggml model) to a single filename that cannot escape the directory it is
// joined onto. Exported because every caller that builds a ProvisionGGUF destination
// needs the same containment, and a second copy of this rule is a traversal hole
// waiting to be reintroduced. Anchoring with a leading "/" before Clean means
// leading ".." segments are discarded (climb above root is a no-op) rather than
// surviving as a ".." basename, so filepath.Base then yields a contained name for
// every input; an empty/traversal-only path collapses to the separator (rejected on write).
// Leading separators are trimmed first: on Windows "//host/share" is a UNC volume, so an
// input that already starts with "/" would gain a second one and Base would return `\`.
func SafeArtifactBasename(file string) string {
	return filepath.Base(filepath.Clean("/" + strings.TrimLeft(file, `/\`)))
}

// ProvisionGGUF ensures destPath holds the exact pinned GGUF, downloading it
// from HuggingFace if missing or content-mismatched. It is idempotent and
// self-healing: an existing file is accepted only if its SHA256 matches the
// pin, so a truncated or corrupt prior download is re-fetched rather than
// trusted. The download streams to a temp file, is verified by size then
// SHA256, and is atomically renamed into place only on success — a failed or
// mismatched download never leaves a usable-looking file (fail-closed).
//
// client must be timeout-free for the body read: a 274MB fetch can take minutes
// and a fixed http.Client.Timeout would abort it mid-stream; cancellation rides
// on ctx instead (same contract as the Ollama pull path).
func ProvisionGGUF(ctx context.Context, spec GGUFSpec, destPath string, client *http.Client, onStatus func(string), onProgress func(written, total int64)) error {
	// Fail-closed on a filename that is not a usable single file. BundledGGUFPath
	// flattens spec.File to a contained basename so the write cannot escape the
	// embedder dir, but an empty/traversal-only path collapses to "/" or "." with no
	// real filename — refuse rather than write to the embedder dir itself.
	base := SafeArtifactBasename(spec.File)
	if base == "." || base == ".." || base == "" || base == string(filepath.Separator) {
		return fmt.Errorf("refusing to provision GGUF with unsafe filename %q", spec.File)
	}

	if existing, err := FileSHA256(destPath); err == nil {
		if existing == spec.SHA256 {
			emitStatus(onStatus, "already provisioned")
			return nil
		}
		emitStatus(onStatus, "existing embedder file failed hash check; re-downloading")
	}

	if err := os.MkdirAll(filepath.Dir(destPath), 0o755); err != nil {
		return fmt.Errorf("create embedder dir: %w", err)
	}
	tmp, err := os.CreateTemp(filepath.Dir(destPath), base+".part-*")
	if err != nil {
		return fmt.Errorf("create temp file: %w", err)
	}
	tmpPath := tmp.Name()
	// On any failure below, never leave a partial file behind.
	defer func() {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
	}()

	emitStatus(onStatus, fmt.Sprintf("downloading %s (%d MB)", spec.File, spec.Size/(1024*1024)))
	if err := downloadGGUF(ctx, spec, tmp, client, onStatus, onProgress); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("flush embedder download: %w", err)
	}
	if err := os.Rename(tmpPath, destPath); err != nil {
		return fmt.Errorf("place embedder file: %w", err)
	}
	emitStatus(onStatus, "provisioned and verified")
	return nil
}

// downloadGGUF streams the body into w, hashing as it goes, and fails closed if
// the size or SHA256 does not match the pin.
func downloadGGUF(ctx context.Context, spec GGUFSpec, w io.Writer, client *http.Client, onStatus func(string), onProgress func(written, total int64)) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, spec.DownloadURL(), nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("fetch %s: %w", spec.File, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("fetch %s: status %d", spec.File, resp.StatusCode)
	}

	hasher := sha256.New()
	progress := &progressWriter{total: spec.Size, onStatus: onStatus, onProgress: onProgress}
	n, err := io.Copy(io.MultiWriter(w, hasher, progress), resp.Body)
	if err != nil {
		return fmt.Errorf("download %s: %w", spec.File, err)
	}
	if spec.Size > 0 && n != spec.Size {
		return fmt.Errorf("download %s: size mismatch: got %d bytes, want %d", spec.File, n, spec.Size)
	}
	got := hex.EncodeToString(hasher.Sum(nil))
	if got != spec.SHA256 {
		return fmt.Errorf("download %s: hash mismatch: got %s, want %s", spec.File, got, spec.SHA256)
	}
	return nil
}

// FileSHA256 returns the lowercase-hex SHA256 of a file, or an error if it
// cannot be read. It is exported because it is the MEASURED digest of the bytes
// on disk: the whisper sidecar attests this value rather than echoing its own
// configured pin, which is what makes the transcriber's comparison capable of
// failing (see internal/daemon/whisper_attest.go).
func FileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// progressWriter reports download progress in coarse percentage steps so a
// minutes-long fetch isn't silent, without flooding the status channel.
type progressWriter struct {
	total       int64
	written     int64
	lastPct     int
	lastFinePct int
	onStatus    func(string)
	onProgress  func(written, total int64)
}

func (p *progressWriter) Write(b []byte) (int, error) {
	n := len(b)
	p.written += int64(n)
	if p.total > 0 {
		pct := int(p.written * 100 / p.total)
		if p.onStatus != nil && pct >= p.lastPct+10 {
			p.lastPct = pct - pct%10
			p.onStatus(fmt.Sprintf("downloading… %d%%", p.lastPct))
		}
		if p.onProgress != nil && pct != p.lastFinePct {
			p.lastFinePct = pct
			p.onProgress(p.written, p.total)
		}
	}
	return n, nil
}
