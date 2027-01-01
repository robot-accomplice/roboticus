package llm

import (
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"roboticus/internal/core"
)

// The embedder GGUF tests (embedder_gguf_test.go) already prove the generic
// ProvisionGGUF lifecycle on a hand-built spec, and chat_sidecar_test.go proves
// EffectiveChatHost resolves the right spec from config. What neither covers is
// the SEAM between them: the chat host is the new v1.3.0 consumer of the shared
// GGUF lifecycle, and nothing exercises the spec a chat host actually RESOLVES
// (via EffectiveChatHost) all the way through provision/repair/fail-closed. These
// tests close that gap end-to-end: a resolved chat-host spec must download,
// verify, self-heal, and fail closed exactly like the embedder's, because the
// chat host introduces the same external trust boundary (a downloaded model file)
// and must enforce the same tamper-evidence and atomicity guarantees.

// chatHostConfig builds a config whose loaded LocalChatHost resolves, via
// EffectiveChatHost, to the given pinned spec. dbDir is used as InstanceDir so
// BundledGGUFPath places the file inside the test's TempDir, never the operator's
// ~/.roboticus (instance isolation).
func chatHostConfig(dbDir string, spec GGUFSpec) *core.Config {
	cfg := &core.Config{}
	cfg.Database.Path = filepath.Join(dbDir, "state.db")
	cfg.Models.LocalChatHost = core.LocalChatHostConfig{
		Enable: true,
		GGUF: core.GGUFSpecConfig{
			Repo:     spec.Repo,
			Revision: spec.Revision,
			File:     spec.File,
			SHA256:   spec.SHA256,
			Size:     spec.Size,
		},
	}
	return cfg
}

// resolveAndProvision runs the real chat-host resolution (EffectiveChatHost) and
// then provisions the resolved spec to its instance-local BundledGGUFPath through
// the test server. It returns the resolved spec, the dest path, and the provision
// error so each test can assert on the resolved path and on disk state.
func resolveAndProvision(ctx context.Context, t *testing.T, srv *httptest.Server, cfg *core.Config) (GGUFSpec, string, error) {
	t.Helper()
	spec, enabled := EffectiveChatHost(cfg)
	if !enabled {
		t.Fatalf("chat host must be enabled for this test; EffectiveChatHost returned disabled")
	}
	dest := BundledGGUFPath(cfg, spec)
	err := provisionFromServer(ctx, t, srv, spec, dest, nil)
	return spec, dest, err
}

// TestChatHostGGUF_ResolvedSpecProvisionsAndVerifies proves REPRODUCIBILITY end
// to end: the spec a chat host resolves from config downloads from the server and
// the on-disk bytes match the pinned SHA256 + size. This is the happy path of the
// new trust boundary — a configured chat model is fetched and the content is
// exactly what the pin promised, not whatever the server happened to serve.
func TestChatHostGGUF_ResolvedSpecProvisionsAndVerifies(t *testing.T) {
	body := []byte("chat-model-gguf-bytes-resolved-from-config")
	srv, hits := ggufServer(t, body)
	spec := GGUFSpec{
		Repo:     "example/chat-gguf",
		Revision: "0123456789abcdef0123456789abcdef01234567",
		File:     "chat.Q4_K_M.gguf",
		SHA256:   sha256Hex(body),
		Size:     int64(len(body)),
	}
	cfg := chatHostConfig(t.TempDir(), spec)

	resolved, dest, err := resolveAndProvision(context.Background(), t, srv, cfg)
	if err != nil {
		t.Fatalf("provision resolved chat-host spec: %v", err)
	}
	if resolved.SHA256 != spec.SHA256 {
		t.Fatalf("resolved spec SHA256 = %q, want config pin %q", resolved.SHA256, spec.SHA256)
	}
	got, err := os.ReadFile(dest)
	if err != nil {
		t.Fatalf("read placed chat GGUF: %v", err)
	}
	if string(got) != string(body) {
		t.Fatalf("placed content = %q, want %q", got, body)
	}
	if *hits != 1 {
		t.Fatalf("expected exactly 1 download, got %d", *hits)
	}
}

// TestChatHostGGUF_IdempotentNoRedownload proves COST + STABILITY: once the
// correct chat model is on disk, re-resolving and re-provisioning must NOT hit the
// network again. A redundant re-download of a multi-GB model on every daemon start
// would be a real regression; the SHA pin is the idempotency key, and this asserts
// the server handler is hit 0 times when the valid file already exists.
func TestChatHostGGUF_IdempotentNoRedownload(t *testing.T) {
	body := []byte("already-provisioned-chat-model")
	srv, hits := ggufServer(t, body)
	spec := GGUFSpec{
		Repo:     "example/chat-gguf",
		Revision: "0123456789abcdef0123456789abcdef01234567",
		File:     "chat.Q4_K_M.gguf",
		SHA256:   sha256Hex(body),
		Size:     int64(len(body)),
	}
	cfg := chatHostConfig(t.TempDir(), spec)

	// First provision populates the instance-local path.
	if _, _, err := resolveAndProvision(context.Background(), t, srv, cfg); err != nil {
		t.Fatalf("first provision: %v", err)
	}
	if *hits != 1 {
		t.Fatalf("first provision should download once, got %d", *hits)
	}
	// Second provision of the same resolved spec must be a no-op fetch.
	if _, _, err := resolveAndProvision(context.Background(), t, srv, cfg); err != nil {
		t.Fatalf("second provision: %v", err)
	}
	if *hits != 1 {
		t.Fatalf("valid existing chat GGUF must not be re-downloaded; total hits %d (want 1)", *hits)
	}
}

// TestChatHostGGUF_SelfHealsCorruptedFile proves SELF-HEALING tamper-evidence: a
// chat model file that no longer matches the pin (truncated download, bit-rot, or
// tampering) is detected by the hash check and re-fetched, repairing the install
// rather than trusting corrupt bytes. Without this, a corrupt local chat model
// would either fail to load or, worse, load and serve wrong output silently.
func TestChatHostGGUF_SelfHealsCorruptedFile(t *testing.T) {
	body := []byte("the-correct-chat-model-bytes")
	srv, hits := ggufServer(t, body)
	spec := GGUFSpec{
		Repo:     "example/chat-gguf",
		Revision: "0123456789abcdef0123456789abcdef01234567",
		File:     "chat.Q4_K_M.gguf",
		SHA256:   sha256Hex(body),
		Size:     int64(len(body)),
	}
	cfg := chatHostConfig(t.TempDir(), spec)

	// Plant a corrupt file at the exact resolved dest before provisioning.
	dest := BundledGGUFPath(cfg, spec)
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dest, []byte("corrupt-wrong-hash-junk"), 0o644); err != nil {
		t.Fatal(err)
	}

	if _, _, err := resolveAndProvision(context.Background(), t, srv, cfg); err != nil {
		t.Fatalf("provision over corrupt file: %v", err)
	}
	got, _ := os.ReadFile(dest)
	if string(got) != string(body) {
		t.Fatalf("corrupt chat GGUF not repaired: got %q, want %q", got, body)
	}
	if *hits != 1 {
		t.Fatalf("corrupt file must trigger exactly 1 re-download, got %d", *hits)
	}
}

// TestChatHostGGUF_FailsClosedOnSHAMismatch proves ATOMICITY + fail-closed on the
// chat-host path: if the server serves bytes whose SHA256 does not match the
// chat-host's pinned SHA256 (a supply-chain swap or a wrong pin), ProvisionGGUF
// must return an error AND leave NO file at dest. A partially-installed or
// wrong-content chat model must never appear usable — the chat host degrades
// honestly instead of serving an unverified model.
func TestChatHostGGUF_FailsClosedOnSHAMismatch(t *testing.T) {
	served := []byte("server-served-these-bytes")
	srv, _ := ggufServer(t, served)
	spec := GGUFSpec{
		Repo:     "example/chat-gguf",
		Revision: "0123456789abcdef0123456789abcdef01234567",
		File:     "chat.Q4_K_M.gguf",
		SHA256:   sha256Hex([]byte("a-DIFFERENT-pinned-content")), // pin won't match served bytes
		Size:     int64(len(served)),
	}
	cfg := chatHostConfig(t.TempDir(), spec)

	_, dest, err := resolveAndProvision(context.Background(), t, srv, cfg)
	if err == nil {
		t.Fatal("expected SHA-mismatch error for tampered/wrong chat model bytes")
	}
	if _, statErr := os.Stat(dest); !os.IsNotExist(statErr) {
		t.Fatalf("SHA mismatch must leave NO file at %s (fail-closed atomicity)", dest)
	}
}

// TestChatHostGGUF_FailsClosedOnSizeMismatch proves the cheap pre-hash size guard
// fails closed on the chat-host path too: a size that disagrees with the pin is
// rejected and no file is installed. Size is the fast sanity check before the full
// hash; a chat host must not install a model whose byte count already contradicts
// its pin.
func TestChatHostGGUF_FailsClosedOnSizeMismatch(t *testing.T) {
	served := []byte("served-chat-bytes-of-some-length")
	srv, _ := ggufServer(t, served)
	spec := GGUFSpec{
		Repo:     "example/chat-gguf",
		Revision: "0123456789abcdef0123456789abcdef01234567",
		File:     "chat.Q4_K_M.gguf",
		SHA256:   sha256Hex(served),
		Size:     int64(len(served)) + 4096, // declared size disagrees with served bytes
	}
	cfg := chatHostConfig(t.TempDir(), spec)

	_, dest, err := resolveAndProvision(context.Background(), t, srv, cfg)
	if err == nil {
		t.Fatal("expected size-mismatch error for chat model whose bytes contradict the pin")
	}
	if _, statErr := os.Stat(dest); !os.IsNotExist(statErr) {
		t.Fatalf("size mismatch must leave NO file at %s (fail-closed)", dest)
	}
}
