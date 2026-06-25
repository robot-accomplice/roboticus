package daemon

import (
	"context"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/llm"
)

// cfgWithChatHost returns a config whose InstanceDir resolves to dir, with the
// chat host configured per the flag/spec arguments. A nil spec leaves the GGUF
// unset (the documented no-model path).
func cfgWithChatHost(dir string, enable bool, spec *core.GGUFSpecConfig) *core.Config {
	c := &core.Config{}
	c.Database.Path = filepath.Join(dir, "state.db")
	c.Models.LocalChatHost.Enable = enable
	if spec != nil {
		c.Models.LocalChatHost.GGUF = *spec
	}
	return c
}

func fullChatSpec() *core.GGUFSpecConfig {
	return &core.GGUFSpecConfig{
		Repo:     "example/some-chat-gguf",
		Revision: "0123456789abcdef0123456789abcdef01234567",
		File:     "some-chat.Q4_K_M.gguf",
		SHA256:   "deadbeef",
		Size:     123,
	}
}

// The no-op guarantees below are the disabled-by-default contract: a fresh
// install (flag off, no GGUF), a flag-on-but-no-model install, and an enabled
// install whose llama-server binary hasn't shipped must NOT spawn anything.

func TestStartChatSidecar_NoopWhenDisabledByDefault(t *testing.T) {
	d := &Daemon{cfg: cfgWithChatHost(t.TempDir(), false, nil)}
	d.startChatSidecar(context.Background())
	if got := d.ChatSidecarState(); got != "" {
		t.Fatalf("no chat sidecar should run by default; state=%q", got)
	}
	waitWithTimeout(t, &d.wg)
}

func TestStartChatSidecar_NoopWhenEnabledButNoModel(t *testing.T) {
	// Flag on, no GGUF supplied (and the bundled default ships empty) -> the
	// documented "no chat model configured -> host disabled" path.
	d := &Daemon{cfg: cfgWithChatHost(t.TempDir(), true, nil)}
	d.startChatSidecar(context.Background())
	if got := d.ChatSidecarState(); got != "" {
		t.Fatalf("no chat sidecar should run without a configured model; state=%q", got)
	}
	waitWithTimeout(t, &d.wg)
}

func TestStartChatSidecar_NoopWhenBinaryMissing(t *testing.T) {
	// Enabled + a full GGUF, but the llama-server binary is unprovisioned: still a
	// no-op, identical to the embedder's degrade-not-regress contract.
	d := &Daemon{cfg: cfgWithChatHost(t.TempDir(), true, fullChatSpec())}
	d.startChatSidecar(context.Background())
	if got := d.ChatSidecarState(); got != "" {
		t.Fatalf("no chat sidecar should run when binary is unprovisioned; state=%q", got)
	}
	waitWithTimeout(t, &d.wg)
}

func TestChatLlamaServerArgs(t *testing.T) {
	args := chatLlamaServerArgs("/models/chat.gguf", 11436, 7)
	joined := strings.Join(args, " ")
	// Generation-appropriate flags + bounds (distinct from the embedder's tiny
	// caps): a real context window, prompt-ingest batch, the single SERIAL slot
	// (llm.SidecarChatSlots) with one full per-turn --ctx-size window, and the
	// resolved host-scaled thread count (not a fixed constant).
	for _, want := range []string{
		"--model /models/chat.gguf",
		"--ctx-size " + strconv.Itoa(chatCtxSize*llm.SidecarChatSlots),
		"--batch-size " + strconv.Itoa(chatBatchSize),
		"--ubatch-size " + strconv.Itoa(chatUbatchSize),
		"--parallel " + strconv.Itoa(llm.SidecarChatSlots),
		"--threads 7",
		"--port 11436",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("chat args missing %q; got %q", want, joined)
		}
	}
	// Generation must NOT carry the embedding-only flag — that would make the
	// server refuse chat completions.
	if strings.Contains(joined, "--embedding") {
		t.Errorf("chat args must not include --embedding; got %q", joined)
	}
	// And it must not inherit the embedder's tiny context cap.
	if strings.Contains(joined, "--ctx-size 2048") {
		t.Errorf("chat args must use a generation-sized context, not the embedder's; got %q", joined)
	}
}
