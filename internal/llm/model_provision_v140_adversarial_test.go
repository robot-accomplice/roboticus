package llm

// v1.4.0 ADVERSARIAL point-tests (release gate). Written by the Adversarial swarm role to
// BREAK the new model-selection + local-runtime guards before release. Each test states the
// attack, drives the REAL code path, and asserts the guard holds fail-closed. A RED here is a
// release BLOCKER. Kept in a single file per the adversarial-exercise charter; touches no
// production code.

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"roboticus/internal/core"
)

// ATTACK 1 — GPU-binary provisioning integrity.
// A fetched GPU archive whose bytes do NOT match the pinned SHA256 must be REJECTED
// fail-closed: never extracted, never promoted into bin-gpu, no llama-server left on disk.
// This is the fund-safety-by-absence analogue for the auto-fetched executable: an
// attacker who can MITM/replace the release asset must not get code execution.
func TestAdversary_GPUBinary_WrongSHA256_RejectedFailClosed(t *testing.T) {
	// A well-formed archive that DOES contain llama-server — so the ONLY thing standing
	// between the attacker and an extracted binary is the SHA256 pin.
	archive, realSum := makeGPUTarGz(t, map[string]string{
		gpuServerBinaryName(): "#!/bin/sh\necho pwned", // hostile payload
	})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(archive)
	}))
	defer srv.Close()
	old := llamaCppReleaseBaseURL
	llamaCppReleaseBaseURL = srv.URL
	defer func() { llamaCppReleaseBaseURL = old }()

	binDir := filepath.Join(t.TempDir(), "embedder", "bin-gpu")
	// Pin a DIFFERENT (wrong) sha than the archive actually hashes to.
	wrong := strings.Repeat("0", 64)
	if wrong == realSum {
		t.Fatal("test setup: wrong sha collided with real sha")
	}
	asset := gpuBinaryAsset{name: "llama-" + LlamaCppReleaseTag + "-bin-ubuntu-vulkan-x64.tar.gz", sha256: wrong}

	provisioned, err := provisionGPUBinaryInto(context.Background(), binDir, GPUBackendIDVulkan, []gpuBinaryAsset{asset}, srv.Client(), nil)
	if err == nil {
		t.Fatal("BLOCKER: SHA256-mismatched GPU archive was accepted (expected fail-closed error)")
	}
	if provisioned {
		t.Fatal("BLOCKER: provisioned=true on a SHA256-mismatched archive")
	}
	if !strings.Contains(err.Error(), "SHA256 mismatch") {
		t.Fatalf("expected SHA256 mismatch error, got: %v", err)
	}
	// The killer assertion: NO binary may have been extracted/promoted.
	if _, statErr := os.Stat(filepath.Join(binDir, gpuServerBinaryName())); statErr == nil {
		t.Fatal("BLOCKER: llama-server present in bin-gpu after a rejected fetch — unverified binary extracted")
	}
	if _, statErr := os.Stat(binDir); statErr == nil {
		t.Fatal("BLOCKER: bin-gpu dir populated after a rejected fetch")
	}
}

// ATTACK 1b — a truncated body that still parses far enough to matter must fail closed on the
// hash. Proves the gate is the CONTENT hash, not merely "did we get a tarball".
func TestAdversary_GPUBinary_TruncatedBody_RejectedFailClosed(t *testing.T) {
	archive, realSum := makeGPUTarGz(t, map[string]string{gpuServerBinaryName(): "real"})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Serve a truncated archive: first half only.
		_, _ = w.Write(archive[:len(archive)/2])
	}))
	defer srv.Close()
	old := llamaCppReleaseBaseURL
	llamaCppReleaseBaseURL = srv.URL
	defer func() { llamaCppReleaseBaseURL = old }()

	binDir := filepath.Join(t.TempDir(), "embedder", "bin-gpu")
	// Pin the sha of the FULL archive; the truncated body cannot match it.
	asset := gpuBinaryAsset{name: "llama-" + LlamaCppReleaseTag + "-bin-ubuntu-vulkan-x64.tar.gz", sha256: realSum}

	provisioned, err := provisionGPUBinaryInto(context.Background(), binDir, GPUBackendIDVulkan, []gpuBinaryAsset{asset}, srv.Client(), nil)
	if provisioned || err == nil {
		t.Fatalf("BLOCKER: truncated GPU archive accepted (provisioned=%v err=%v)", provisioned, err)
	}
	if _, statErr := os.Stat(filepath.Join(binDir, gpuServerBinaryName())); statErr == nil {
		t.Fatal("BLOCKER: llama-server extracted from a truncated (hash-mismatched) archive")
	}
}

// ATTACK 2 — Model-name / path-traversal injection into the GGUF destination path.
// BundledGGUFPath joins the instance embedder dir with spec.File verbatim. If spec.File can
// carry "../" segments or an absolute path, the download destination escapes the instance dir
// and could clobber arbitrary files (e.g. the operator's config, another instance's data, or a
// system path). Assert the resolved destination stays CONTAINED within the instance embedder dir
// for a battery of adversarial file names.
func TestAdversary_BundledGGUFPath_NoContainmentEscape(t *testing.T) {
	instance := t.TempDir()
	cfg := &core.Config{}
	cfg.Database.Path = filepath.Join(instance, "state.db") // makes InstanceDir == instance
	embedderRoot := filepath.Clean(filepath.Join(core.InstanceDir(cfg), "embedder"))

	hostile := []string{
		"../../../etc/passwd",
		"../../roboticus.toml",
		"..",
		"../../../../../../tmp/evil.gguf",
		"/etc/cron.d/evil",
		"/absolute/evil.gguf",
		"a/../../../../escape.gguf",
		"normal/../../escape.gguf",
		strings.Repeat("A", 5000) + ".gguf", // extreme length
		"model\x00.gguf",                    // NUL injection
		"..\\..\\windows\\system32\\evil",   // backslash traversal (cross-platform paranoia)
	}
	for _, name := range hostile {
		spec := GGUFSpec{File: name}
		got := filepath.Clean(BundledGGUFPath(cfg, spec))
		// Containment: got must be embedderRoot itself or a descendant of it.
		rel, err := filepath.Rel(embedderRoot, got)
		escaped := err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel)
		if escaped {
			t.Errorf("BLOCKER: BundledGGUFPath escaped instance embedder dir for File=%q -> %q (rel=%q)", name, got, rel)
		}
	}
}

// ATTACK 4 — Local-route stop sequences must fire ONLY when the model EMITS a control token,
// never truncate a legitimate answer that merely MENTIONS/describes one. This is the regression
// guard for the v1.3.10 <think> class: a descriptive mention in the request/answer text must not
// become a generation stop boundary. The stop list is a GENERATION-side control (llama.cpp stops
// when the model outputs one of these literals); it must contain only real control tokens, and it
// must NOT contain descriptive/answer-substring tokens like "think", "assistant", or a bare word.
func TestAdversary_LocalStopSequences_OnlyControlTokens(t *testing.T) {
	// Every entry must be a bracketed control token — not a plain word that could appear inside
	// a legitimate answer. A stop literal that is a normal English word would truncate any answer
	// that happens to contain it (the <think>-class defect).
	for _, s := range localChatStopSequences {
		if s == "" {
			t.Error("BLOCKER: empty stop sequence would halt generation immediately")
			continue
		}
		bracketed := (strings.HasPrefix(s, "<") && strings.HasSuffix(s, ">"))
		if !bracketed {
			t.Errorf("BLOCKER: stop sequence %q is not a bracketed control token — risks truncating legitimate answers", s)
		}
		// Explicit denylist of the v1.3.10-class offenders: bare descriptive words.
		lower := strings.ToLower(s)
		for _, bad := range []string{"think", "assistant:", "user:", "answer", "reasoning"} {
			if lower == bad {
				t.Errorf("BLOCKER: stop sequence %q is a descriptive word — mid-answer mention would truncate", s)
			}
		}
	}
}

// ATTACK 4b — a legitimate LOCAL answer that DESCRIBES a control token (e.g. explains the ChatML
// format) must be marshalled with the stop list present but the answer text unaffected: the stop
// list is passed to the provider, it does not pre-truncate the request content. Drive the real
// marshal path for a local provider and confirm (a) the stop list is attached and (b) the user's
// descriptive content is transmitted intact (not clipped at the mentioned token).
func TestAdversary_LocalMarshal_DescriptiveMentionNotTruncated(t *testing.T) {
	c := &Client{provider: &Provider{IsLocal: true}}
	// The user asks ABOUT the control tokens — the answer will legitimately contain the literal
	// "<|im_end|>" as descriptive text. This must not corrupt the request.
	descriptive := "Explain what the <|im_end|> token means in the ChatML format."
	req := &Request{Model: "local-chat"}
	msgs := []map[string]any{{"role": "user", "content": descriptive}}
	raw, err := c.marshalOpenAICompatibleWithMessages(req, msgs)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	body := string(raw)
	// Guard: the descriptive mention survived into the request verbatim (no request-side truncation).
	if !strings.Contains(body, "im_end") {
		t.Fatal("BLOCKER: descriptive control-token mention was stripped/truncated from the request content")
	}
	// Guard: the stop list IS attached for a local provider (generation-side control present).
	if !strings.Contains(body, "\"stop\"") {
		t.Fatal("expected local stop list attached to the request")
	}
	// Sanity: the request content is not clipped at the token — full sentence present.
	if !strings.Contains(body, "ChatML format") {
		t.Fatal("BLOCKER: request content truncated at the mentioned control token")
	}
}
