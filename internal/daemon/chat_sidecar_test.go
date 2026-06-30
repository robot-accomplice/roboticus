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
	// Default tuning (every knob at AUTO) must reproduce the prior hardcoded invocation:
	// config-driving the args is behavior-preserving when the operator sets nothing.
	def := chatSidecarTuning{Threads: 7, CtxSize: chatCtxSize, BatchSize: chatBatchSize, UbatchSize: chatUbatchSize, GpuLayers: 0}
	args := chatLlamaServerArgs("/models/chat.gguf", 11436, def)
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
	// GpuLayers 0 = AUTO: --n-gpu-layers must be OMITTED so llama.cpp applies its own
	// default (full offload where a GPU backend exists). Emitting -ngl 0 would force CPU.
	if strings.Contains(joined, "--n-gpu-layers") {
		t.Errorf("default (AUTO) tuning must omit --n-gpu-layers; got %q", joined)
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
	// FlashAttn false (the fail-safe default for an unsupported/unknown backend) must emit
	// an EXPLICIT --flash-attn off. llama-server now DEFAULTS --flash-attn to "auto", so
	// OMITTING the flag would let it enable flash-attn on a backend we deliberately disabled
	// it for; a bare --flash-attn errors outright. The value is mandatory either way.
	if !strings.Contains(joined, "--flash-attn off") {
		t.Errorf("fail-safe (FlashAttn=false) tuning must emit explicit `--flash-attn off`; got %q", joined)
	}
}

// TestChatLlamaServerArgs_FlashAttn pins that a resolved-on flash-attn (Metal or an
// operator override) actually reaches the invocation as --flash-attn.
// llama-server REQUIRES a value for --flash-attn (--flash-attn <on|off|auto>); a bare
// --flash-attn errors "expected value for argument" and the chat host never starts (the
// real-binary failure the local-chat-host soak caught). FlashAttn=false must emit an
// EXPLICIT "off" because the binary now defaults to "auto", which would re-enable it.
func TestChatLlamaServerArgs_FlashAttn(t *testing.T) {
	on := chatSidecarTuning{Threads: 4, CtxSize: chatCtxSize, BatchSize: chatBatchSize, UbatchSize: chatUbatchSize, FlashAttn: true}
	if joined := strings.Join(chatLlamaServerArgs("/m.gguf", 12000, on), " "); !strings.Contains(joined, "--flash-attn on") {
		t.Errorf("FlashAttn=true must emit `--flash-attn on` (valued); got %q", joined)
	}
	off := chatSidecarTuning{Threads: 4, CtxSize: chatCtxSize, BatchSize: chatBatchSize, UbatchSize: chatUbatchSize, FlashAttn: false}
	if joined := strings.Join(chatLlamaServerArgs("/m.gguf", 12000, off), " "); !strings.Contains(joined, "--flash-attn off") {
		t.Errorf("FlashAttn=false must emit explicit `--flash-attn off` (binary defaults to auto); got %q", joined)
	}
}

// TestChatLlamaServerArgs_ConfigOverrides pins the no-hardcoding contract: explicit
// operator knobs flow into the invocation verbatim, and a positive GpuLayers CAPS offload.
func TestChatLlamaServerArgs_ConfigOverrides(t *testing.T) {
	tune := chatSidecarTuning{Threads: 3, CtxSize: 8192, BatchSize: 256, UbatchSize: 128, GpuLayers: 20}
	joined := strings.Join(chatLlamaServerArgs("/m.gguf", 12000, tune), " ")
	for _, want := range []string{
		"--ctx-size " + strconv.Itoa(8192*llm.SidecarChatSlots),
		"--batch-size 256",
		"--ubatch-size 128",
		"--threads 3",
		"--n-gpu-layers 20",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("override missing %q; got %q", want, joined)
		}
	}
}
