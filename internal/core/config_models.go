package core

import (
	"fmt"
	"strings"
)

// ModelsConfig holds LLM provider and model settings.
type ModelsConfig struct {
	// Primary is primary model. Required. A `provider/model` spec whose provider is unknown is flagged as a dead ref (`config_dead_refs.go`).
	Primary string `json:"primary" toml:"primary" mapstructure:"primary"`
	// Fallback is ordered fallback models. (dead-ref scanned)
	Fallback        []string                     `json:"fallbacks,omitempty" toml:"fallbacks" mapstructure:"fallbacks"`
	Policy          map[string]ModelPolicyConfig `json:"policy,omitempty" toml:"policy" mapstructure:"policy"`
	Routing         RoutingConfig                `json:"routing" toml:"routing" mapstructure:"routing"`
	RoleEligibility map[string]ModelRoleConfig   `json:"role_eligibility,omitempty" toml:"role_eligibility" mapstructure:"role_eligibility"`
	ModelOverrides  map[string]ModelOverride     `json:"model_overrides,omitempty" toml:"model_overrides" mapstructure:"model_overrides"`
	TieredInference TieredInferenceConfig        `json:"tiered_inference" toml:"tiered_inference" mapstructure:"tiered_inference"`
	// Timeouts overrides the per-request timeout in seconds, keyed by model name.
	Timeouts map[string]int `json:"timeouts,omitempty" toml:"timeouts" mapstructure:"timeouts"`
	// ToolBlocklist is globally blocked tools.
	ToolBlocklist []string `json:"tool_blocklist,omitempty" toml:"tool_blocklist" mapstructure:"tool_blocklist"`
	// ToolAllowlist is global tool allowlist.
	ToolAllowlist []string            `json:"tool_allowlist,omitempty" toml:"tool_allowlist" mapstructure:"tool_allowlist"`
	LocalChatHost LocalChatHostConfig `json:"local_chat_host,omitempty" toml:"local_chat_host" mapstructure:"local_chat_host"`
	// Controller configures the optional auxiliary/controller llama.cpp sidecar slot (KOP-59).
	// Disabled by default; never added to the chat provider fallback chain.
	Controller ControllerHostConfig `json:"controller,omitempty" toml:"controller" mapstructure:"controller"`
	// GGUFCacheDir optionally points multiple instances at one shared GGUF weight
	// cache directory instead of duplicating multi-GB weights per instance (KOP-173).
	// Empty (default) keeps the instance-local <instanceDir>/embedder directory.
	GGUFCacheDir string `json:"gguf_cache_dir,omitempty" toml:"gguf_cache_dir" mapstructure:"gguf_cache_dir"`
	// GGUFCacheReadOnly marks this instance as a non-primary consumer of GGUFCacheDir:
	// it may read and SHA-verify cached weights, but never writes, downloads into, or
	// garbage-collects the shared cache (KOP-173).
	GGUFCacheReadOnly bool `json:"gguf_cache_read_only,omitempty" toml:"gguf_cache_read_only" mapstructure:"gguf_cache_read_only"`
	// BenchmarkWorkspaceRetentionRuns bounds how many `models exercise` scratch
	// workspaces are kept for triage before the oldest are pruned. A benchmark turn
	// writes into a temporary workspace (never the operator's live one), so a model
	// that invents a destination cannot litter production and a run's score cannot
	// couple to whether that write happened to land. Retention is COUNT-based, not
	// day-based: the requirement is a hard bound regardless of how often the
	// benchmark runs, which an age window does not give. 0 = auto
	// (DefaultBenchmarkWorkspaceRetentionRuns); any positive value keeps that many
	// most-recent runs.
	BenchmarkWorkspaceRetentionRuns int `json:"benchmark_workspace_retention_runs,omitempty" toml:"benchmark_workspace_retention_runs" mapstructure:"benchmark_workspace_retention_runs"`
	// LightTurnNoReasoning disables the thinking phase (NoReasoning) on light
	// conversational turns (TurnWeight="light", TaskIntent="conversation") for local
	// hybrid-reasoning models, preventing 500+ token reasoning overhead on brief replies.
	LightTurnNoReasoning bool `json:"light_turn_no_reasoning" toml:"light_turn_no_reasoning" mapstructure:"light_turn_no_reasoning"`
	// BackgroundIdleDeferSeconds defers background LLM callers on local providers for
	// this many seconds after an interactive turn completes, preventing KV-cache
	// evictions between consecutive user messages. 0 disables deferral.
	BackgroundIdleDeferSeconds int `json:"background_idle_defer_seconds" toml:"background_idle_defer_seconds" mapstructure:"background_idle_defer_seconds"`
}

// DefaultBackgroundIdleDeferSeconds is the default local-provider idle cooldown
// before background LLM callers may run after an interactive turn finishes.
const DefaultBackgroundIdleDeferSeconds = 120

// DefaultBenchmarkWorkspaceRetentionRuns is how many `models exercise` scratch
// workspaces are retained when the knob is unset (0 = auto). Five is enough to
// triage the last several runs without accumulating without bound; each holds only
// the handful of small files a benchmark turn may have written.
const DefaultBenchmarkWorkspaceRetentionRuns = 5

// LocalChatHostConfig configures the bundled llama.cpp chat sidecar — a
// self-contained local chat-generation route that needs no Ollama. It is the
// chat-generation counterpart to memory.embedding_engine="bundled-llama.cpp".
//
// DISABLED BY DEFAULT: Enable is false and GGUF is empty in fresh installs, so
// existing installs are unaffected. The host activates only when Enable is true
// AND a chat GGUF is configured (here, or via the BundledChatGGUF package
// default the operator/release populates). With the flag on but no GGUF
// supplied, the host stays disabled — the documented "no chat model configured
// -> host disabled" path.
// LocalChatHostCtxFloor and LocalChatHostCtxStep are the shared llama.cpp KV-cache
// sizing bounds for the bundled chat host's context window. The daemon's AUTO
// derivation clamps a RAM-sized window to the floor and snaps it to the step; the
// autonomic mechanic's memory-pressure repair reduces ctx_size one step at a time,
// floored here, so a swap-thrashing host converges gradually instead of off a cliff.
// Centralized so the derivation (internal/daemon/sidecar_tuning.go) and the repair
// (internal/mechanic) cannot drift on the boundary. Below the floor a real agent
// prompt 400s with "exceeds context size".
const (
	LocalChatHostCtxFloor   = 4096
	LocalChatHostCtxStep    = 2048
	LocalChatHostCtxCeiling = 16384
)

// DeriveLocalChatHostCtxSize resolves the bundled chat host's effective context window.
// An explicit operator knob (>0) always wins. AUTO (knob 0) sizes the window linearly
// with total RAM up to the reference RAM, clamped to [Floor, Ceiling] and snapped to
// Step, so a RAM-tight host shrinks its KV-cache footprint instead of OOM-killing the
// sidecar; a zero/unknown RAM probe degrades to the floor. Shared by the daemon's sidecar
// launch (internal/daemon/sidecar_tuning.go) and the autonomic mechanic's memory-pressure
// repair, so both reason about the SAME window a given host is actually running.
func DeriveLocalChatHostCtxSize(knob int, totalRAMBytes uint64) int {
	if knob > 0 {
		return knob
	}
	const refRAMGiB = 16
	ramGiB := float64(totalRAMBytes) / float64(1<<30)
	scaled := int(ramGiB / refRAMGiB * LocalChatHostCtxCeiling)
	scaled = scaled / LocalChatHostCtxStep * LocalChatHostCtxStep // snap down to a clean boundary
	if scaled < LocalChatHostCtxFloor {
		return LocalChatHostCtxFloor
	}
	if scaled > LocalChatHostCtxCeiling {
		return LocalChatHostCtxCeiling
	}
	return scaled
}

type LocalChatHostConfig struct {
	// Enable turns the chat host on. Off by default; on its own it does nothing
	// until a chat GGUF is also configured.
	// NOT omitempty: config writes go through ApplyConfigPatch (a deep JSON merge), so an
	// omitted key keeps the prior value. With omitempty, setting Enable=false dropped it
	// from the patch and the merge left enable=true — disable silently no-opped (the
	// sidecar restarted and kept serving). Marshaling false explicitly makes disable real.
	Enable bool `json:"enable" toml:"enable" mapstructure:"enable"`
	// GGUF is the OPERATOR SEAM for pinning a chat model without rebuilding. Any
	// fully-specified spec (repo + revision + file + sha256) takes precedence over
	// the BundledChatGGUF package default. Pinning the immutable revision + the
	// content SHA256 makes the model reproducible and tamper-evident, exactly like
	// the bundled embedder GGUF.
	GGUF GGUFSpecConfig `json:"gguf,omitempty" toml:"gguf" mapstructure:"gguf"`
	// Threads overrides the llama.cpp --threads (CPU generation threads) for the
	// chat sidecar. 0 or unset = AUTO (scaled to the host's physical cores, the
	// default); an explicit N pins it. The daemon clamps N to [1, logical cores]
	// and warns if N exceeds physical cores (SMT siblings buy ~nothing for CPU
	// inference). A fixed default throttled a large model on a many-core host.
	Threads int `json:"threads,omitempty" toml:"threads" mapstructure:"threads"`
	// CtxSize overrides the llama.cpp --ctx-size (context window) for the chat
	// sidecar. 0 or unset = AUTO (the built-in default sized to a real agent prompt).
	// A lower N shrinks the per-turn KV-cache footprint (a memory-pressure lever on a
	// RAM-tight host); too low rejects real turns with HTTP 400 "exceeds context size".
	CtxSize int `json:"ctx_size,omitempty" toml:"ctx_size" mapstructure:"ctx_size"`
	// BatchSize overrides the llama.cpp --batch-size (logical prompt-ingest batch).
	// 0 or unset = AUTO (the built-in default).
	BatchSize int `json:"batch_size,omitempty" toml:"batch_size" mapstructure:"batch_size"`
	// UbatchSize overrides the llama.cpp --ubatch-size (physical micro-batch).
	// 0 or unset = AUTO (the built-in default).
	UbatchSize int `json:"ubatch_size,omitempty" toml:"ubatch_size" mapstructure:"ubatch_size"`
	// GpuLayers overrides the llama.cpp --n-gpu-layers (layers offloaded to the GPU).
	// 0 or unset = AUTO: no flag is passed, so llama.cpp uses its own default (full
	// offload where a GPU backend — Metal/CUDA/ROCm/Vulkan — is present). Set N to CAP
	// offload (e.g. when full offload over-commits a shared GPU).
	GpuLayers int `json:"gpu_layers,omitempty" toml:"gpu_layers" mapstructure:"gpu_layers"`
	// FlashAttn overrides the llama.cpp --flash-attn (flash-attention kernel) for the
	// chat sidecar. nil or unset = AUTO: on only where the bundled binary supports it
	// reliably (macOS Metal), fail-safe OFF everywhere else because --flash-attn on an
	// unsupported backend can fail the sidecar's launch. Set true to force it on (e.g.
	// a Vulkan device known to support it) or false to force it off.
	FlashAttn *bool `json:"flash_attn,omitempty" toml:"flash_attn" mapstructure:"flash_attn"`
	// ReasoningBudget overrides the llama.cpp --reasoning-budget (the max thinking tokens
	// a "thinking" model may emit before it is forced to conclude). 0 or unset = AUTO: a
	// conservative anti-runaway default derived from the ctx window, so a hybrid thinking
	// model (Qwen3, GLM) cannot spend the WHOLE context window on reasoning_content and
	// hit finish_reason=length with an EMPTY answer (the observed ~62s empty pass). -1 =
	// UNLIMITED (restore the pre-cap behavior). N>0 pins the thinking-token cap. Paired
	// with llama-server's --reasoning-budget-message so hitting the cap forces a graceful
	// final answer instead of a hard cut. No effect on non-thinking models (they emit no
	// reasoning to bound). Tuned per-model from soak evidence.
	ReasoningBudget int `json:"reasoning_budget,omitempty" toml:"reasoning_budget" mapstructure:"reasoning_budget"`
	// RepeatPenalty overrides the llama.cpp --repeat-penalty (token repetition penalty).
	// 0 or unset = AUTO: a mild anti-repetition default (defaultRepeatPenalty) so a weak
	// local model cannot degenerate into repeating the same phrases — the token-level half
	// of the group "quiet confidence storm" loop-cure (the other half is recall-hygiene:
	// not storing/recalling greetings). 1.0 disables it; >1.0 strengthens it. Applies to
	// the bundled chat sidecar's default sampling (honored by its completions endpoint when
	// a request does not override it). Tuned per-model from soak evidence.
	RepeatPenalty float64 `json:"repeat_penalty,omitempty" toml:"repeat_penalty" mapstructure:"repeat_penalty"`
	// EnableConstrainedCaller controls the LittleLamb constrained-call router: when a
	// turn's native tool-calling emits no tool call (native + text-fallback both
	// empty), the framework grammar-forces a single on-surface tool call via this
	// sidecar's /completion endpoint, deterministically, instead of leaving
	// tool-calling to each model's whim. It is the DEFAULT-ON deterministic
	// tool-caller (nil = on) rather than an opt-in backstop; set it false to opt out.
	// It only activates when Enable=true (it routes through THIS bundled sidecar's
	// grammar endpoint) and is fail-open — it never replaces a valid tool call and
	// never blocks a turn on its own error. Tri-state *bool (nil=default-on) matches
	// the FlashAttn convention above.
	EnableConstrainedCaller *bool `json:"enable_constrained_caller,omitempty" toml:"enable_constrained_caller" mapstructure:"enable_constrained_caller"`
	// ExtraArgs appends additional raw CLI arguments to the bundled llama-server invocation
	// after Roboticus's derived flags (for example ["-ot", ".ffn_.*_exps.=CPU"] or
	// ["--n-cpu-moe", "12"] for MoE expert CPU offload on a VRAM-limited discrete GPU, or
	// ["--cache-type-k", "q8_0"]). Because llama-server parses flags left-to-right, later
	// flags can also override any auto-derived default without rebuilding Roboticus.
	ExtraArgs []string `json:"extra_args,omitempty" toml:"extra_args" mapstructure:"extra_args"`
}

// ControllerHostConfig configures the optional auxiliary/controller llama.cpp
// sidecar slot for small specialized controller models (KOP-59). It is disabled
// by default and exposed as a dedicated client rather than a chat routing provider
// so small models never pollute the chat fallback chain.
type ControllerHostConfig struct {
	// Enable turns the auxiliary controller sidecar on when a GGUF is configured. Default: false.
	Enable bool `json:"enable" toml:"enable" mapstructure:"enable"`
	// GGUF pins the controller model weights (repo, revision/url, file, sha256, size).
	GGUF GGUFSpecConfig `json:"gguf,omitempty" toml:"gguf" mapstructure:"gguf"`
	// Threads sets the CPU thread count for the controller sidecar (0 = auto).
	Threads int `json:"threads,omitempty" toml:"threads" mapstructure:"threads"`
	// CtxSize sets the controller sidecar context window in tokens (0 = default 2048).
	CtxSize int `json:"ctx_size,omitempty" toml:"ctx_size" mapstructure:"ctx_size"`
}

// ConstrainedCallerActive reports whether the LittleLamb constrained tool-caller
// should run for this host: default-ON whenever the bundled chat sidecar is enabled
// (nil pointer = on), suppressed only by an explicit false. It can never be active
// without the sidecar (Enable=false), since it routes through that sidecar.
func (h LocalChatHostConfig) ConstrainedCallerActive() bool {
	return h.Enable && (h.EnableConstrainedCaller == nil || *h.EnableConstrainedCaller)
}

// GGUFSpecConfig is the config-surface form of a SHA-pinned GGUF model file. It
// mirrors llm.GGUFSpec; it lives in core to avoid a core->llm import. The daemon
// maps it onto llm.GGUFSpec when building the host.
type GGUFSpecConfig struct {
	Repo     string `json:"repo,omitempty" toml:"repo" mapstructure:"repo"`             // HuggingFace repo id
	Revision string `json:"revision,omitempty" toml:"revision" mapstructure:"revision"` // immutable commit SHA (NOT a branch)
	File     string `json:"file,omitempty" toml:"file" mapstructure:"file"`             // file name within the repo
	SHA256   string `json:"sha256,omitempty" toml:"sha256" mapstructure:"sha256"`       // lowercase hex SHA256 of the file content
	Size     int64  `json:"size,omitempty" toml:"size" mapstructure:"size"`             // expected byte size (pre-hash sanity check)
	// URL, when set, is the explicit download URL for the pinned bytes, overriding
	// the HuggingFace-derived resolve URL. Persisted so a model installed from an
	// alternative source (e.g. Hugging Bay) re-provisions from that same source on
	// the next daemon start instead of falling back to a HuggingFace URL it has no
	// commit revision for. Mirrors llm.GGUFSpec.URL.
	URL string `json:"url,omitempty" toml:"url" mapstructure:"url"`
}

// ModelRoleConfig controls whether a configured model is eligible for the
// operator-facing orchestrator, bounded subagents, or both.
type ModelRoleConfig struct {
	// Orchestrator marks this model eligible to run the operator-facing orchestrator turn.
	Orchestrator bool `json:"orchestrator" toml:"orchestrator" mapstructure:"orchestrator"`
	// Subagent marks this model eligible to run bounded subagent work.
	Subagent bool `json:"subagent" toml:"subagent" mapstructure:"subagent"`
	// Controller marks this model eligible for the auxiliary controller sidecar slot (KOP-59).
	Controller bool `json:"controller,omitempty" toml:"controller" mapstructure:"controller"`
	// Reason records why the eligibility was set, so a role restriction can be audited.
	Reason string `json:"reason,omitempty" toml:"reason" mapstructure:"reason"`
}

// ModelPolicyConfig controls lifecycle state for a routed model together with
// the reason and evidence behind that state.
type ModelPolicyConfig struct {
	// State is the policy decision for this model (e.g. whether it may be routed to).
	State string `json:"state" toml:"state" mapstructure:"state"`
	// PrimaryReasonCode is the single machine-readable code that most explains the state.
	PrimaryReasonCode string `json:"primary_reason_code,omitempty" toml:"primary_reason_code" mapstructure:"primary_reason_code"`
	// ReasonCodes are all machine-readable codes contributing to the state.
	ReasonCodes []string `json:"reason_codes,omitempty" toml:"reason_codes" mapstructure:"reason_codes"`
	// HumanReason is the operator-facing explanation of the state.
	HumanReason string `json:"human_reason,omitempty" toml:"human_reason" mapstructure:"human_reason"`
	// EvidenceRefs point at the recorded evidence behind the decision, so a policy state can be
	// audited rather than taken on trust.
	EvidenceRefs []string `json:"evidence_refs,omitempty" toml:"evidence_refs" mapstructure:"evidence_refs"`
	// Source records who set the policy (e.g. operator vs an automated evaluation).
	Source string `json:"source,omitempty" toml:"source" mapstructure:"source"`
	// Tier is the routing tier declared for this model, overriding the name-substring guess.
	//
	// The router otherwise infers tier from the model's NAME, which cannot know a model it has never
	// seen: Qwen2.5-7B reads as "small" and a 30B-A3B MoE reads as "large" on its total parameters
	// even though ~3B are active and it outruns the 7B. A substring table is a guess about a string;
	// this is the operator stating the answer (KOP-17 (#248)).
	//
	// Unset means "keep guessing from the name", so declaring nothing changes nothing.
	Tier string `json:"tier,omitempty" toml:"tier" mapstructure:"tier"`
}

// ResolveModelTimeout returns the timeout for a specific model.
// Priority: per-model Timeouts map → local provider default (600s) → global default (120s).
func (mc ModelsConfig) ResolveModelTimeout(model string) int {
	if mc.Timeouts != nil {
		if t, ok := mc.Timeouts[model]; ok && t > 0 {
			return t
		}
	}
	// Default: 120s for cloud, 600s for local (caller determines based on provider).
	return 0 // 0 means "use caller default"
}

// ResolveModelProvider returns the pinned provider for model from [models.model_overrides],
// or "" when no override is configured.
func (mc ModelsConfig) ResolveModelProvider(model string) string {
	if mc.ModelOverrides == nil {
		return ""
	}
	return strings.TrimSpace(mc.ModelOverrides[model].Provider)
}

// RoutingConfig holds model routing parameters.
type RoutingConfig struct {
	// Mode selects the routing strategy. Empty resolves to the default strategy; a non-empty
	// value must name a known mode (validateRouting).
	Mode string `json:"mode" toml:"mode" mapstructure:"mode"`
	// AccuracyFloor is the minimum measured accuracy a model must hold to stay eligible. Must
	// be in [0,1].
	AccuracyFloor float64 `json:"accuracy_floor" toml:"accuracy_floor" mapstructure:"accuracy_floor"`
	// AccuracyMinObs is how many recorded observations a model needs before its accuracy is
	// trusted against the floor. Must be > 0 when set.
	AccuracyMinObs int `json:"accuracy_min_obs" toml:"accuracy_min_obs" mapstructure:"accuracy_min_obs"`
	// LatencyBudgetFraction is the share of the turn budget routing may spend on inference
	// latency. Must be >= 0.
	LatencyBudgetFraction float64 `json:"latency_budget_fraction" toml:"latency_budget_fraction" mapstructure:"latency_budget_fraction"`
	// CostWeight overrides how heavily cost counts in the routing score. Nil uses the built-in
	// weight (with cost_aware).
	CostWeight *float64 `json:"cost_weight,omitempty" toml:"cost_weight" mapstructure:"cost_weight"`
	// CostAware makes routing factor per-token cost into model selection.
	CostAware bool `json:"cost_aware" toml:"cost_aware" mapstructure:"cost_aware"`
	// CanaryFraction is the share of traffic mirrored to canary_model. Must be in [0,1], and
	// requires canary_model when > 0.
	CanaryFraction float64 `json:"canary_fraction" toml:"canary_fraction" mapstructure:"canary_fraction"`
	// CanaryModel is the model receiving canary traffic. Requires canary_fraction > 0 and must
	// not appear in blocked_models.
	CanaryModel string `json:"canary_model" toml:"canary_model" mapstructure:"canary_model"`
	// BlockedModels names models the router may never select. Entries must be non-empty.
	BlockedModels []string `json:"blocked_models" toml:"blocked_models" mapstructure:"blocked_models"`
	// PerProviderTimeoutSecs bounds a single provider attempt before the router falls through.
	// Must be >= 5.
	PerProviderTimeoutSecs int `json:"per_provider_timeout_seconds" toml:"per_provider_timeout_seconds" mapstructure:"per_provider_timeout_seconds"`
	// LocalFirst prefers a local route over a cloud one when both are eligible.
	LocalFirst bool `json:"local_first" toml:"local_first" mapstructure:"local_first"`
}

// ProviderConfig describes a single LLM provider endpoint.
type ProviderConfig struct {
	// URL is provider base URL.
	URL string `json:"url" toml:"url" mapstructure:"url"`
	// Tier is provider tier label.
	Tier string `json:"tier" toml:"tier" mapstructure:"tier"`
	// Format is wire-format id (e.g. openai-compat).
	Format string `json:"format,omitempty" toml:"format" mapstructure:"format"`
	// DefaultModel is the default chat model spec for this provider, sourced from
	// bundled_providers.toml / providers.toml rather than hardcoded in Go (KOP-216).
	DefaultModel string `json:"default_model,omitempty" toml:"default_model" mapstructure:"default_model"`
	// APIKeyEnv removed: keys must come from the keystore, not environment variables.

	// ChatPath is the provider-relative chat-completions endpoint path.
	ChatPath string `json:"chat_path,omitempty" toml:"chat_path" mapstructure:"chat_path"`
	// BalancePath is the provider-relative endpoint that reports remaining
	// account credit (e.g. DeepSeek "/user/balance"). Optional: a provider
	// without it does not support the `provider balance` command. Config-driven
	// so no provider-name conditionals live in code.
	BalancePath string `json:"balance_path,omitempty" toml:"balance_path" mapstructure:"balance_path"`
	// EmbeddingPath is embedding endpoint path.
	EmbeddingPath string `json:"embedding_path,omitempty" toml:"embedding_path" mapstructure:"embedding_path"`
	// EmbeddingModel is embedding model id.
	EmbeddingModel string `json:"embedding_model,omitempty" toml:"embedding_model" mapstructure:"embedding_model"`
	// EmbeddingDimensions is embedding vector dimensions.
	EmbeddingDimensions int `json:"embedding_dimensions,omitempty" toml:"embedding_dimensions" mapstructure:"embedding_dimensions"`
	// IsLocal marks a local provider (timeout/routing implications).
	IsLocal bool `json:"is_local,omitempty" toml:"is_local" mapstructure:"is_local"`
	// X402Enabled opts this provider into x402 micropayment-on-402. OFF by default:
	// a standard keyed provider (e.g. DeepSeek) returns HTTP 402 to mean "account
	// out of credits", NOT "pay me via x402/EIP-3009". Only set this for a provider
	// that genuinely charges per call via x402, or a routine "out of credits" 402 is
	// misread as a crypto payment request and an on-chain wallet payment is attempted.
	X402Enabled bool `json:"x402_enabled,omitempty" toml:"x402_enabled" mapstructure:"x402_enabled"`
	// UnmeteredReason records WHY a non-local provider carries no per-token rate, for the case
	// where per-token cost is not how the provider bills at all (a flat subscription capped by
	// plan tier, for instance). It is the difference between a zero rate that is TRUE and a zero
	// rate that is MISSING: without it, an unpriced paid provider is indistinguishable from a
	// free local one, every call records cost 0.00, and the daily ceiling it should count against
	// never fires. A provider whose spend genuinely cannot be measured must leave this EMPTY, so
	// it is treated as unmeasurable and fails closed, rather than being waved through at zero.
	//
	// Per-token RATES THEMSELVES ARE NOT IN THIS STRUCT. They live in the pricing catalog (see
	// core.LoadPricing and pricing.toml), because a rate on the provider block could not survive:
	// a serialized roboticus.toml writes cost_per_input_token = 0.0 for every provider, which
	// shadowed the shipped rates so completely that live instances priced ALL inference at zero
	// and the daily spend ceiling could never fire. Keeping those keys here as a
	// settable-but-unread surface would be worse than removing them: an operator would set a
	// price and be silently wrong.
	UnmeteredReason string `json:"unmetered_reason,omitempty" toml:"unmetered_reason" mapstructure:"unmetered_reason"`
	// AuthHeader is auth header name override.
	AuthHeader string `json:"auth_header,omitempty" toml:"auth_header" mapstructure:"auth_header"`
	// ExtraHeaders are additional HTTP headers sent on every request to this provider.
	ExtraHeaders map[string]string `json:"extra_headers,omitempty" toml:"extra_headers" mapstructure:"extra_headers"`
	// TPMLimit is tokens-per-minute limit.
	TPMLimit uint64 `json:"tpm_limit,omitempty" toml:"tpm_limit" mapstructure:"tpm_limit"`
	// RPMLimit is requests-per-minute limit.
	RPMLimit uint64 `json:"rpm_limit,omitempty" toml:"rpm_limit" mapstructure:"rpm_limit"`
	// AuthMode is auth mode (e.g. oauth). (may pair with oauth fields)
	AuthMode string `json:"auth_mode,omitempty" toml:"auth_mode" mapstructure:"auth_mode"`
	// OAuthClientID is OAuth client id. (with `auth_mode`)
	OAuthClientID string `json:"oauth_client_id,omitempty" toml:"oauth_client_id" mapstructure:"oauth_client_id"`
	// OAuthRedirectURI is OAuth redirect URI. (with `auth_mode`)
	OAuthRedirectURI string `json:"oauth_redirect_uri,omitempty" toml:"oauth_redirect_uri" mapstructure:"oauth_redirect_uri"`
	// APIKeyRef is keystore reference for the API key (keys never in TOML/env).
	APIKeyRef string `json:"api_key_ref,omitempty" toml:"api_key_ref" mapstructure:"api_key_ref"`
	// TimeoutSecs is per-provider timeout. 0 = auto (the client's own default).
	TimeoutSecs int              `json:"timeout_seconds,omitempty" toml:"timeout_seconds" mapstructure:"timeout_seconds"`
	Behavior    ProviderBehavior `json:"behavior,omitempty" toml:"behavior" mapstructure:"behavior"`
}

// ProviderBehavior describes provider-specific deviations from a shared wire
// format. It is configuration-owned so provider drift does not require
// hardcoded model/provider conditionals.
type ProviderBehavior struct {
	// RequireReasoningContentForToolCalls marks a provider whose tool calls are only valid when reasoning content is preserved. Nil means unknown.
	RequireReasoningContentForToolCalls *bool `json:"require_reasoning_content_for_tool_calls,omitempty" toml:"require_reasoning_content_for_tool_calls" mapstructure:"require_reasoning_content_for_tool_calls"`
	// RejectImageContent marks a provider that errors on image parts, so multimodal content is stripped before the call. Nil means the behaviour is unknown and nothing is stripped.
	RejectImageContent *bool `json:"reject_image_content,omitempty" toml:"reject_image_content" mapstructure:"reject_image_content"`
	// RejectRequiredToolChoice marks a provider that errors on tool_choice=required, so the framework must not force a tool call. Nil means unknown.
	RejectRequiredToolChoice *bool `json:"reject_required_tool_choice,omitempty" toml:"reject_required_tool_choice" mapstructure:"reject_required_tool_choice"`
	// FixedTemperatureModels maps an exact model id served by this provider to the
	// only temperature that model accepts; any other value is rejected at the wire.
	//
	// Keyed per MODEL, not per provider, because the constraint is not provider-wide:
	// measured 2026-07-31 on https://api.moonshot.ai/v1, moonshot-v1-8k/-32k/-auto
	// accept temperature 0 (HTTP 200) while kimi-k2.5/k2.6/k2.7-code/k3 reject it
	// ("invalid temperature: only 1 is allowed for this model", HTTP 400). A
	// provider-wide flag would strip determinism from the moonshot-v1 line.
	//
	// Exact ids only, never globs: a pattern like "kimi-*" would silently assert
	// compatibility with unvetted future models we have no control over, and a false
	// compatibility claim is worse than an honest gap. An undeclared model keeps its
	// requested temperature and fails loudly at the provider rather than being guessed at.
	FixedTemperatureModels map[string]float64 `json:"fixed_temperature_models,omitempty" toml:"fixed_temperature_models" mapstructure:"fixed_temperature_models"`
}

// RequiresReasoningContentForToolCalls reports whether provider replay must
// include the provider reasoning side-channel on assistant tool-call messages.
func (b ProviderBehavior) RequiresReasoningContentForToolCalls() bool {
	return b.RequireReasoningContentForToolCalls != nil && *b.RequireReasoningContentForToolCalls
}

// RejectsImageContent reports whether the provider rejects image content parts
// even when it otherwise uses an OpenAI-compatible chat wire format.
func (b ProviderBehavior) RejectsImageContent() bool {
	return b.RejectImageContent != nil && *b.RejectImageContent
}

// RejectsRequiredToolChoice reports whether the provider rejects native
// required tool-choice controls despite otherwise accepting tools.
func (b ProviderBehavior) RejectsRequiredToolChoice() bool {
	return b.RejectRequiredToolChoice != nil && *b.RejectRequiredToolChoice
}

// ModelOverride holds per-model provider pinning. Sampling parameters (temperature,
// top_p, max_tokens) are resolved in code at the request-shaping chokepoint and
// per-model timeouts live exclusively in [models.timeouts] (KOP-409).
type ModelOverride struct {
	// Provider pins which provider serves this model, overriding normal provider resolution.
	Provider string `json:"provider,omitempty" toml:"provider" mapstructure:"provider"`
}

var removedModelOverrideSuffixes = []string{
	".max_tokens",
	".temperature",
	".top_p",
	".timeout_seconds",
}

// rejectRemovedModelOverrideKeys fails config load loudly when a config sets any of
// the dead [models.model_overrides] tuning keys removed in KOP-409.
func rejectRemovedModelOverrideKeys(data []byte) error {
	unknown, err := UnsupportedConfigKeys(data)
	if err != nil || len(unknown) == 0 {
		return nil
	}
	var bad []string
	for _, key := range unknown {
		if !strings.HasPrefix(key, "models.model_overrides.") {
			continue
		}
		for _, suffix := range removedModelOverrideSuffixes {
			if strings.HasSuffix(key, suffix) {
				bad = append(bad, key)
				break
			}
		}
	}
	if len(bad) == 0 {
		return nil
	}
	return fmt.Errorf("removed [models.model_overrides] key(s): %s (sampling is resolved in code; use [models.timeouts] for per-model timeouts)", strings.Join(bad, ", "))
}
