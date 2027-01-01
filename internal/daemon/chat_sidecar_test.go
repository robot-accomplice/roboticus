package daemon

import (
	"bytes"
	"context"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/rs/zerolog"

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

// deriveReasoningBudget is the anti-runaway thinking cap: AUTO must resolve to a finite
// positive budget (never 0 = disable, never -1 = unlimited) so a thinking model cannot
// spend the whole ctx window on reasoning_content and finish empty; an explicit knob wins;
// a negative knob opts out to unlimited.
func TestDeriveReasoningBudget(t *testing.T) {
	cases := []struct {
		name    string
		knob    int
		ctxSize int
		want    int
	}{
		{"AUTO derives ctxSize/8", 0, 16384, 2048},
		{"AUTO floors on a tiny ctx", 0, 2048, reasoningBudgetFloor},
		{"explicit positive knob wins", 3000, 16384, 3000},
		{"negative knob means unlimited", -1, 16384, reasoningBudgetUnlimited},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := deriveReasoningBudget(tc.knob, tc.ctxSize); got != tc.want {
				t.Fatalf("deriveReasoningBudget(%d,%d) = %d, want %d", tc.knob, tc.ctxSize, got, tc.want)
			}
		})
	}
}

// A resolved (non-zero) reasoning budget must reach the invocation as --reasoning-budget,
// with the graceful-conclusion --reasoning-budget-message when the budget is a finite cap;
// an unlimited (-1) budget emits the value without the message; a zero (unresolved) tuning
// must OMIT the flag so it never accidentally passes 0 (= disable thinking).
func TestChatLlamaServerArgs_ReasoningBudget(t *testing.T) {
	base := chatSidecarTuning{Threads: 4, CtxSize: chatCtxSize, BatchSize: chatBatchSize, UbatchSize: chatUbatchSize}

	capped := base
	capped.ReasoningBudget = 2048
	joined := strings.Join(chatLlamaServerArgs("/m.gguf", 12000, capped), " ")
	if !strings.Contains(joined, "--reasoning-budget 2048") {
		t.Errorf("finite budget must emit `--reasoning-budget 2048`; got %q", joined)
	}
	if !strings.Contains(joined, "--reasoning-budget-message") {
		t.Errorf("finite budget must emit the graceful-conclusion message; got %q", joined)
	}

	unlimited := base
	unlimited.ReasoningBudget = reasoningBudgetUnlimited
	joinedU := strings.Join(chatLlamaServerArgs("/m.gguf", 12000, unlimited), " ")
	if !strings.Contains(joinedU, "--reasoning-budget -1") {
		t.Errorf("unlimited budget must emit `--reasoning-budget -1`; got %q", joinedU)
	}
	if strings.Contains(joinedU, "--reasoning-budget-message") {
		t.Errorf("unlimited budget must NOT emit the conclusion message (never hit); got %q", joinedU)
	}

	// Zero-value (unresolved) tuning: omit entirely so a raw tuning never disables thinking.
	joinedZ := strings.Join(chatLlamaServerArgs("/m.gguf", 12000, base), " ")
	if strings.Contains(joinedZ, "--reasoning-budget") {
		t.Errorf("zero (unresolved) budget must omit --reasoning-budget; got %q", joinedZ)
	}
}

// deriveRepeatPenalty: AUTO defaults to 1.0 (disabled); an explicit knob wins (#267).
func TestDeriveRepeatPenalty(t *testing.T) {
	if got := deriveRepeatPenalty(0); got != 1.0 {
		t.Fatalf("AUTO repeat penalty = %v, want 1.0", got)
	}
	if got := deriveRepeatPenalty(1.1); got != 1.1 {
		t.Fatalf("explicit knob = %v, want 1.1", got)
	}
}

// A resolved repeat penalty reaches the invocation as --repeat-penalty; AUTO (0)
// resolves to 1.0 (--repeat-penalty 1), an explicit 1.1 emits --repeat-penalty 1.1,
// and a zero (unresolved) tuning omits it.
func TestChatLlamaServerArgs_RepeatPenalty(t *testing.T) {
	base := chatSidecarTuning{Threads: 4, CtxSize: chatCtxSize, BatchSize: chatBatchSize, UbatchSize: chatUbatchSize}
	autoPenalty := base
	autoPenalty.RepeatPenalty = deriveRepeatPenalty(0)
	if joined := strings.Join(chatLlamaServerArgs("/m.gguf", 12000, autoPenalty), " "); !strings.Contains(joined, "--repeat-penalty 1") || strings.Contains(joined, "--repeat-penalty 1.1") {
		t.Errorf("AUTO repeat penalty must emit `--repeat-penalty 1`; got %q", joined)
	}
	withPenalty := base
	withPenalty.RepeatPenalty = deriveRepeatPenalty(1.1)
	if joined := strings.Join(chatLlamaServerArgs("/m.gguf", 12000, withPenalty), " "); !strings.Contains(joined, "--repeat-penalty 1.1") {
		t.Errorf("explicit repeat penalty 1.1 must emit `--repeat-penalty 1.1`; got %q", joined)
	}
	if joined := strings.Join(chatLlamaServerArgs("/m.gguf", 12000, base), " "); strings.Contains(joined, "--repeat-penalty") {
		t.Errorf("zero (unresolved) repeat penalty must omit --repeat-penalty; got %q", joined)
	}
}

func TestLogResolvedChatTuning_IncludesRepeatPenaltyAndReasoningBudget(t *testing.T) {
	var buf bytes.Buffer
	logger := zerolog.New(&buf)
	tuning := chatSidecarTuning{
		Threads:         8,
		CtxSize:         32768,
		GpuLayers:       999,
		FlashAttn:       true,
		ReasoningBudget: 4096,
		RepeatPenalty:   deriveRepeatPenalty(0),
	}
	logResolvedChatTuning(&logger, tuning, 30*time.Second, 12000)
	line := buf.String()
	for _, want := range []string{"resolved llama-server tuning", `"repeat_penalty":1`, `"reasoning_budget":4096`} {
		if !strings.Contains(line, want) {
			t.Errorf("tuning log line missing %q: %s", want, line)
		}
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
