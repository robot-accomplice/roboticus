# Roboticus Configuration Reference

GENERATED from the Go config structs in `internal/core` by `cmd/gen-config-doc` (`just gen-config-doc`). Do not edit by hand (edit the field doc-comments and regenerate). Enumeration is structural: every `core.Config` field appears here, including the element types of map, slice, and pointer-of-struct fields. (Once this doc is cut over to generated output, a byte-diff drift test fails the build on any un-regenerated change.)

The TOML path is each field's `toml:` tag; nested structs flatten with dotted keys, dynamic map entries show as `<name>` and slice entries as `[]`. Sections appear in top-level `Config` struct order. Defaults are from `DefaultConfig()`; permitted values come from the config enum registry; the Source column anchors each field to its declaration.

---

## `[agent]`: AgentConfig (`config_types.go:134`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `name` | string | `"roboticus"` | n/a | Agent display name. Required (validateAgent). | `config_types.go:136` |
| `id` | string | `"roboticus-default"` | n/a | Agent identity id. Required (validateAgent). | `config_types.go:138` |
| `workspace` | string | `"<dataDir>/workspace"` | n/a | Agent workspace root (tilde-expanded on load). | `config_types.go:140` |
| `autonomy_max_react_turns` | int | `0` | n/a | Max ReAct turns per autonomous run. 0 = auto (DefaultMaxReactTurns). This is the operator's real lever on run length: a ceiling below ~30 ends a complex web workflow mid-flow. | `config_types.go:144` |
| `max_read_only_exploration` | int | `0` | n/a | Caps consecutive read-only exploration calls on direct execution turns before the loop stops gathering and tells the model to act or answer. 0 = auto (DefaultMaxReadOnlyExploration); negative disables the streak guard. | `config_types.go:149` |
| `read_only_hard_cap` | int | `0` | n/a | Caps total read-only tool calls per turn across every intent before suppression forces the model to conclude. 0 = auto (DefaultReadOnlyHardCapMultiplier * effective max_read_only_exploration); negative disables the hard cap. | `config_types.go:154` |
| `tool_result_context_tokens` | int | `0` | n/a | Bounds what ONE tool result may inject into the model's context. Overflow is parked on the task scratchpad and referenced, never silently dropped: an agent that does not know content was withheld cannot ask for it and re-runs the tool instead. 0 = auto (1/8 of the model's window, else DefaultToolResultContextTokens); negative disables bounding entirely. | `config_types.go:161` |
| `list_directory_max_entries` | int | `0` | n/a | Caps entries returned by list_directory before adding a pagination hint. 0 = auto (DefaultListDirectoryMaxEntries); negative disables the cap. | `config_types.go:164` |
| `read_file_max_bytes` | int | `0` | n/a | Caps bytes returned by an unpaginated read_file call before adding a pagination hint. 0 = auto (DefaultReadFileMaxBytes); negative disables the cap. | `config_types.go:167` |
| `parallel_tool_workers` | int | `0` | n/a | Bounds how many parallel-safe tool calls from ONE model response run at once. 0 = auto (DefaultParallelToolWorkers); negative turns the feature off, so every call runs serially as before. | `config_types.go:171` |
| `autonomy_max_turn_duration_seconds` | int | `90` | n/a | Per-turn wall-clock ceiling in seconds. Must be > 0. | `config_types.go:173` |
| `log_level` | string | `"info"` | n/a | Zerolog level (trace/debug/info/warn/error/fatal via ParseLogLevel; unknown -> info). | `config_types.go:175` |
| `log_format` | string | `"console"` | n/a | Log output format: console (default, human-readable) \| json (structured, for log aggregation). | `config_types.go:177` |
| `delegation_enabled` | bool | `true` | n/a | Enables subagent delegation. | `config_types.go:179` |
| `composition_policy` | string | `"propose"` | propose \| sequential \| parallel \| adaptive | Multi-agent orchestration strategy (empty -> default). | `config_types.go:181` |
| `skill_creation_rigor` | string | `"validate"` | generate \| validate \| full | Rigor of the skill-creation pipeline (Rust parity; empty -> default). | `config_types.go:183` |
| `output_validation_policy` | string | `"sample"` | strict \| sample \| off | Output-validation policy (Rust parity; empty -> default). | `config_types.go:185` |
| `slow_path_inform_enabled` | bool | `false` | n/a | Switches the proactive in-flight "still working" notice on and off. The notice exists for feedback_failure_ux_inform_not_giveup: a turn that runs long must not be silent. The cost is that it is FRAMEWORK text, not model text, and it is a SECOND outbound message for one prompt. On loyd 2026-11-20 both costs landed on one turn: the user read "Working through this now" and then, 8s later, the model's actual greeting. Default FALSE: the notice costs the user nothing but a silent wait, and latency may only be introduced when the value is undeniable. Turning it ON is the experiment. | `config_types.go:195` |
| `mechanic_model` | string | `unset` | n/a | Model for the mechanic's background LLM callers: the workspace judge and the scratchpad distiller (empty -> default route). It was named grounding_judge_model until the per-turn grounding judge was deleted; the mechanic was the only surviving reader, so the key now names the subsystem that actually routes on it. | `config_types.go:201` |
| `home_location` | string | `unset` | n/a | Agent's default physical location (e.g. "Zurich, Switzerland"). Empty means unset. Scheduled tasks authored from natural language may carry an unbound placeholder ("current location") that a web provider resolves to its own default (a datacenter city); at execution the scheduler binds such placeholders to this value so location-relative tasks target the real place. See internal/schedule/location_binding.go. | `config_types.go:208` |

## `[server]`: ServerConfig (`config_types.go:212`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `port` | int | `18789` | n/a | HTTP listen port. | `config_types.go:214` |
| `bind` | string | `"localhost"` | n/a | Bind address. | `config_types.go:216` |
| `log_dir` | string | `"<dataDir>/logs"` | n/a | Log directory (tilde-expanded). | `config_types.go:218` |
| `api_key` | string | `unset` | n/a | HTTP API bearer key. When set, every /api request must present it in x-api-key or Authorization: Bearer; loopback alone is not enough. The dashboard page is served to loopback only and carries a single-use /ws ticket, so the operator keeps the dashboard without the key. CLI clients send it from --api-key or ROBOTICUS_API_KEY. A local process can still load the dashboard and take its ticket: the key protects against non-loopback callers. Unset, the API admits loopback callers only. | `config_types.go:225` |
| `log_max_days` | int | `7` | n/a | Log-file retention. | `config_types.go:227` |
| `trusted_proxy_cidrs` | []string | `[]` | n/a | Proxies trusted for client-IP extraction. | `config_types.go:229` |

## `[database]`: DatabaseConfig (`config_types.go:233`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `path` | string | `"<dataDir>/roboticus.db"` | n/a | SQLite DB path (tilde-expanded); also derives `InstanceDir`. | `config_types.go:235` |

## `[models]`: ModelsConfig (`config_models.go:9`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `primary` | string | `"claude-sonnet-4-20250514"` | n/a | Primary model. Required. A `provider/model` spec whose provider is unknown is flagged as a dead ref (`config_dead_refs.go`). | `config_models.go:11` |
| `fallbacks` | []string | `[]` | n/a | Ordered fallback models. (dead-ref scanned) | `config_models.go:13` |
| `policy.<name>.state` | string | `unset` | enabled \| niche \| disabled \| benchmark_only | Policy decision for this model (e.g. whether it may be routed to). | `config_models.go:251` |
| `policy.<name>.primary_reason_code` | string | `unset` | under_scrutiny \| latency_heavy \| latency_nonviable \| provider_instability \| hardware_mismatch | Single machine-readable code that most explains the state. | `config_models.go:253` |
| `policy.<name>.reason_codes` | []string | `[]` | under_scrutiny \| latency_heavy \| latency_nonviable \| provider_instability \| hardware_mismatch | All machine-readable codes contributing to the state. | `config_models.go:255` |
| `policy.<name>.human_reason` | string | `unset` | n/a | Operator-facing explanation of the state. | `config_models.go:257` |
| `policy.<name>.evidence_refs` | []string | `[]` | n/a | Point at the recorded evidence behind the decision, so a policy state can be audited rather than taken on trust. | `config_models.go:260` |
| `policy.<name>.source` | string | `unset` | configured_policy \| persisted_policy \| default | Records who set the policy (e.g. operator vs an automated evaluation). | `config_models.go:262` |
| `policy.<name>.tier` | string | `unset` | n/a | Routing tier declared for this model, overriding the name-substring guess. The router otherwise infers tier from the model's NAME, which cannot know a model it has never seen: Qwen2.5-7B reads as "small" and a 30B-A3B MoE reads as "large" on its total parameters even though ~3B are active and it outruns the 7B. A substring table is a guess about a string; this is the operator stating the answer (KOP-17 (#248)). Unset means "keep guessing from the name", so declaring nothing changes nothing. | `config_models.go:271` |
| `routing.mode` | string | `"auto"` | primary \| fallback \| auto \| routed \| metascore | Selects the routing strategy. Empty resolves to the default strategy; a non-empty value must name a known mode (validateRouting). | `config_models.go:299` |
| `routing.accuracy_floor` | float64 | `0.5` | n/a | Minimum measured accuracy a model must hold to stay eligible. Must be in [0,1]. | `config_models.go:302` |
| `routing.accuracy_min_obs` | int | `5` | n/a | How many recorded observations a model needs before its accuracy is trusted against the floor. Must be > 0 when set. | `config_models.go:305` |
| `routing.latency_budget_fraction` | float64 | `1` | n/a | Share of the turn budget routing may spend on inference latency. Must be >= 0. | `config_models.go:308` |
| `routing.cost_weight` | *float64 | `unset` | n/a | Overrides how heavily cost counts in the routing score. Nil uses the built-in weight (with cost_aware). | `config_models.go:311` |
| `routing.cost_aware` | bool | `false` | n/a | Makes routing factor per-token cost into model selection. | `config_models.go:313` |
| `routing.canary_fraction` | float64 | `0` | n/a | Share of traffic mirrored to canary_model. Must be in [0,1], and requires canary_model when > 0. | `config_models.go:316` |
| `routing.canary_model` | string | `unset` | n/a | Model receiving canary traffic. Requires canary_fraction > 0 and must not appear in blocked_models. | `config_models.go:319` |
| `routing.blocked_models` | []string | `[]` | n/a | Names models the router may never select. Entries must be non-empty. | `config_models.go:321` |
| `routing.per_provider_timeout_seconds` | int | `30` | n/a | Bounds a single provider attempt before the router falls through. Must be >= 5. | `config_models.go:324` |
| `routing.local_first` | bool | `true` | n/a | Prefers a local route over a cloud one when both are eligible. | `config_models.go:326` |
| `role_eligibility.<name>.orchestrator` | bool | `false` | n/a | Marks this model eligible to run the operator-facing orchestrator turn. | `config_models.go:238` |
| `role_eligibility.<name>.subagent` | bool | `false` | n/a | Marks this model eligible to run bounded subagent work. | `config_models.go:240` |
| `role_eligibility.<name>.controller` | bool | `false` | n/a | Marks this model eligible for the auxiliary controller sidecar slot (KOP-59). | `config_models.go:242` |
| `role_eligibility.<name>.reason` | string | `unset` | n/a | Records why the eligibility was set, so a role restriction can be audited. | `config_models.go:244` |
| `model_overrides.<name>.provider` | string | `unset` | n/a | Pins which provider serves this model, overriding normal provider resolution. | `config_models.go:449` |
| `tiered_inference.enabled` | bool | `false` | n/a | Turns on tiered inference, which starts on a cheaper tier and escalates when needed. | `config_subsystems.go:299` |
| `tiered_inference.confidence_floor` | float64 | `0.6` | n/a | Confidence below which the turn escalates to a stronger tier (with enabled). | `config_subsystems.go:301` |
| `timeouts` | map[string]int | `[]` | n/a | Overrides the per-request timeout in seconds, keyed by model name. | `config_models.go:20` |
| `tool_blocklist` | []string | `[]` | n/a | Globally blocked tools. | `config_models.go:22` |
| `tool_allowlist` | []string | `[]` | n/a | Global tool allowlist. | `config_models.go:24` |
| `local_chat_host.enable` | bool | `false` | n/a | Turns the chat host on. Off by default; on its own it does nothing until a chat GGUF is also configured. NOT omitempty: config writes go through ApplyConfigPatch (a deep JSON merge), so an omitted key keeps the prior value. With omitempty, setting Enable=false dropped it from the patch and the merge left enable=true — disable silently no-opped (the sidecar restarted and kept serving). Marshaling false explicitly makes disable real. | `config_models.go:122` |
| `local_chat_host.gguf.repo` | string | `unset` | n/a | HuggingFace repo id | `config_models.go:221` |
| `local_chat_host.gguf.revision` | string | `unset` | n/a | immutable commit SHA (NOT a branch) | `config_models.go:222` |
| `local_chat_host.gguf.file` | string | `unset` | n/a | file name within the repo | `config_models.go:223` |
| `local_chat_host.gguf.sha256` | string | `unset` | n/a | lowercase hex SHA256 of the file content | `config_models.go:224` |
| `local_chat_host.gguf.size` | int64 | `0` | n/a | expected byte size (pre-hash sanity check) | `config_models.go:225` |
| `local_chat_host.gguf.url` | string | `unset` | n/a | URL, when set, is the explicit download URL for the pinned bytes, overriding the HuggingFace-derived resolve URL. Persisted so a model installed from an alternative source (e.g. Hugging Bay) re-provisions from that same source on the next daemon start instead of falling back to a HuggingFace URL it has no commit revision for. Mirrors llm.GGUFSpec.URL. | `config_models.go:231` |
| `local_chat_host.threads` | int | `0` | n/a | Overrides the llama.cpp --threads (CPU generation threads) for the chat sidecar. 0 or unset = AUTO (scaled to the host's physical cores, the default); an explicit N pins it. The daemon clamps N to [1, logical cores] and warns if N exceeds physical cores (SMT siblings buy ~nothing for CPU inference). A fixed default throttled a large model on a many-core host. | `config_models.go:134` |
| `local_chat_host.ctx_size` | int | `0` | n/a | Overrides the llama.cpp --ctx-size (context window) for the chat sidecar. 0 or unset = AUTO (the built-in default sized to a real agent prompt). A lower N shrinks the per-turn KV-cache footprint (a memory-pressure lever on a RAM-tight host); too low rejects real turns with HTTP 400 "exceeds context size". | `config_models.go:139` |
| `local_chat_host.batch_size` | int | `0` | n/a | Overrides the llama.cpp --batch-size (logical prompt-ingest batch). 0 or unset = AUTO (the built-in default). | `config_models.go:142` |
| `local_chat_host.ubatch_size` | int | `0` | n/a | Overrides the llama.cpp --ubatch-size (physical micro-batch). 0 or unset = AUTO (the built-in default). | `config_models.go:145` |
| `local_chat_host.gpu_layers` | int | `0` | n/a | Overrides the llama.cpp --n-gpu-layers (layers offloaded to the GPU). 0 or unset = AUTO: no flag is passed, so llama.cpp uses its own default (full offload where a GPU backend — Metal/CUDA/ROCm/Vulkan — is present). Set N to CAP offload (e.g. when full offload over-commits a shared GPU). | `config_models.go:150` |
| `local_chat_host.flash_attn` | *bool | `unset` | n/a | Overrides the llama.cpp --flash-attn (flash-attention kernel) for the chat sidecar. nil or unset = AUTO: on only where the bundled binary supports it reliably (macOS Metal), fail-safe OFF everywhere else because --flash-attn on an unsupported backend can fail the sidecar's launch. Set true to force it on (e.g. a Vulkan device known to support it) or false to force it off. | `config_models.go:156` |
| `local_chat_host.reasoning_budget` | int | `0` | n/a | Overrides the llama.cpp --reasoning-budget (the max thinking tokens a "thinking" model may emit before it is forced to conclude). 0 or unset = AUTO: a conservative anti-runaway default derived from the ctx window, so a hybrid thinking model (Qwen3, GLM) cannot spend the WHOLE context window on reasoning_content and hit finish_reason=length with an EMPTY answer (the observed ~62s empty pass). -1 = UNLIMITED (restore the pre-cap behavior). N>0 pins the thinking-token cap. Paired with llama-server's --reasoning-budget-message so hitting the cap forces a graceful final answer instead of a hard cut. No effect on non-thinking models (they emit no reasoning to bound). Tuned per-model from soak evidence. | `config_models.go:166` |
| `local_chat_host.repeat_penalty` | float64 | `0` | n/a | Overrides the llama.cpp --repeat-penalty (token repetition penalty). 0 or unset = AUTO: a mild anti-repetition default (defaultRepeatPenalty) so a weak local model cannot degenerate into repeating the same phrases — the token-level half of the group "quiet confidence storm" loop-cure (the other half is recall-hygiene: not storing/recalling greetings). 1.0 disables it; >1.0 strengthens it. Applies to the bundled chat sidecar's default sampling (honored by its completions endpoint when a request does not override it). Tuned per-model from soak evidence. | `config_models.go:174` |
| `local_chat_host.enable_constrained_caller` | *bool | `unset` | n/a | Controls the LittleLamb constrained-call router: when a turn's native tool-calling emits no tool call (native + text-fallback both empty), the framework grammar-forces a single on-surface tool call via this sidecar's /completion endpoint, deterministically, instead of leaving tool-calling to each model's whim. It is the DEFAULT-ON deterministic tool-caller (nil = on) rather than an opt-in backstop; set it false to opt out. It only activates when Enable=true (it routes through THIS bundled sidecar's grammar endpoint) and is fail-open — it never replaces a valid tool call and never blocks a turn on its own error. Tri-state *bool (nil=default-on) matches the FlashAttn convention above. | `config_models.go:185` |
| `local_chat_host.extra_args` | []string | `[]` | n/a | Appends additional raw CLI arguments to the bundled llama-server invocation after Roboticus's derived flags (for example ["-ot", ".ffn_.*_exps.=CPU"] or ["--n-cpu-moe", "12"] for MoE expert CPU offload on a VRAM-limited discrete GPU, or ["--cache-type-k", "q8_0"]). Because llama-server parses flags left-to-right, later flags can also override any auto-derived default without rebuilding Roboticus. | `config_models.go:191` |
| `controller.enable` | bool | `false` | n/a | Turns the auxiliary controller sidecar on when a GGUF is configured. Default: false. | `config_models.go:200` |
| `controller.gguf.repo` | string | `unset` | n/a | HuggingFace repo id | `config_models.go:221` |
| `controller.gguf.revision` | string | `unset` | n/a | immutable commit SHA (NOT a branch) | `config_models.go:222` |
| `controller.gguf.file` | string | `unset` | n/a | file name within the repo | `config_models.go:223` |
| `controller.gguf.sha256` | string | `unset` | n/a | lowercase hex SHA256 of the file content | `config_models.go:224` |
| `controller.gguf.size` | int64 | `0` | n/a | expected byte size (pre-hash sanity check) | `config_models.go:225` |
| `controller.gguf.url` | string | `unset` | n/a | URL, when set, is the explicit download URL for the pinned bytes, overriding the HuggingFace-derived resolve URL. Persisted so a model installed from an alternative source (e.g. Hugging Bay) re-provisions from that same source on the next daemon start instead of falling back to a HuggingFace URL it has no commit revision for. Mirrors llm.GGUFSpec.URL. | `config_models.go:231` |
| `controller.threads` | int | `0` | n/a | Sets the CPU thread count for the controller sidecar (0 = auto). | `config_models.go:204` |
| `controller.ctx_size` | int | `0` | n/a | Sets the controller sidecar context window in tokens (0 = default 2048). | `config_models.go:206` |
| `gguf_cache_dir` | string | `unset` | n/a | Optionally points multiple instances at one shared GGUF weight cache directory instead of duplicating multi-GB weights per instance (KOP-173). Empty (default) keeps the instance-local <instanceDir>/embedder directory. | `config_models.go:32` |
| `gguf_cache_read_only` | bool | `false` | n/a | Marks this instance as a non-primary consumer of GGUFCacheDir: it may read and SHA-verify cached weights, but never writes, downloads into, or garbage-collects the shared cache (KOP-173). | `config_models.go:36` |
| `benchmark_workspace_retention_runs` | int | `0` | n/a | Bounds how many `models exercise` scratch workspaces are kept for triage before the oldest are pruned. A benchmark turn writes into a temporary workspace (never the operator's live one), so a model that invents a destination cannot litter production and a run's score cannot couple to whether that write happened to land. Retention is COUNT-based, not day-based: the requirement is a hard bound regardless of how often the benchmark runs, which an age window does not give. 0 = auto (DefaultBenchmarkWorkspaceRetentionRuns); any positive value keeps that many most-recent runs. | `config_models.go:46` |
| `light_turn_no_reasoning` | bool | `true` | n/a | Disables the thinking phase (NoReasoning) on light conversational turns (TurnWeight="light", TaskIntent="conversation") for local hybrid-reasoning models, preventing 500+ token reasoning overhead on brief replies. | `config_models.go:50` |
| `background_idle_defer_seconds` | int | `120` | n/a | Defers background LLM callers on local providers for this many seconds after an interactive turn completes, preventing KV-cache evictions between consecutive user messages. 0 disables deferral. | `config_models.go:54` |

## `[providers.<name>]`: ProviderConfig (`config_models.go:330`)

Defaults below are zero values: each entry is populated per-entry (operator config or the bundled pack), not from a single default instance.

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `url` | string | `unset` | n/a | Provider base URL. | `config_models.go:332` |
| `tier` | string | `unset` | n/a | Provider tier label. | `config_models.go:334` |
| `format` | string | `unset` | n/a | Wire-format id (e.g. openai-compat). | `config_models.go:336` |
| `default_model` | string | `unset` | n/a | Default chat model spec for this provider, sourced from bundled_providers.toml / providers.toml rather than hardcoded in Go (KOP-216). | `config_models.go:339` |
| `chat_path` | string | `unset` | n/a | Provider-relative chat-completions endpoint path. | `config_models.go:343` |
| `balance_path` | string | `unset` | n/a | Provider-relative endpoint that reports remaining account credit (e.g. DeepSeek "/user/balance"). Optional: a provider without it does not support the `provider balance` command. Config-driven so no provider-name conditionals live in code. | `config_models.go:348` |
| `embedding_path` | string | `unset` | n/a | Embedding endpoint path. | `config_models.go:350` |
| `embedding_model` | string | `unset` | n/a | Embedding model id. | `config_models.go:352` |
| `embedding_dimensions` | int | `0` | n/a | Embedding vector dimensions. | `config_models.go:354` |
| `is_local` | bool | `false` | n/a | Marks a local provider (timeout/routing implications). | `config_models.go:356` |
| `x402_enabled` | bool | `false` | n/a | Opts this provider into x402 micropayment-on-402. OFF by default: a standard keyed provider (e.g. DeepSeek) returns HTTP 402 to mean "account out of credits", NOT "pay me via x402/EIP-3009". Only set this for a provider that genuinely charges per call via x402, or a routine "out of credits" 402 is misread as a crypto payment request and an on-chain wallet payment is attempted. | `config_models.go:362` |
| `unmetered_reason` | string | `unset` | n/a | Records WHY a non-local provider carries no per-token rate, for the case where per-token cost is not how the provider bills at all (a flat subscription capped by plan tier, for instance). It is the difference between a zero rate that is TRUE and a zero rate that is MISSING: without it, an unpriced paid provider is indistinguishable from a free local one, every call records cost 0.00, and the daily ceiling it should count against never fires. A provider whose spend genuinely cannot be measured must leave this EMPTY, so it is treated as unmeasurable and fails closed, rather than being waved through at zero. Per-token RATES THEMSELVES ARE NOT IN THIS STRUCT. They live in the pricing catalog (see core.LoadPricing and pricing.toml), because a rate on the provider block could not survive: a serialized roboticus.toml writes cost_per_input_token = 0.0 for every provider, which shadowed the shipped rates so completely that live instances priced ALL inference at zero and the daily spend ceiling could never fire. Keeping those keys here as a settable-but-unread surface would be worse than removing them: an operator would set a price and be silently wrong. | `config_models.go:378` |
| `auth_header` | string | `unset` | n/a | Auth header name override. | `config_models.go:380` |
| `extra_headers` | map[string]string | `[]` | n/a | Additional HTTP headers sent on every request to this provider. | `config_models.go:382` |
| `tpm_limit` | uint64 | `0` | n/a | Tokens-per-minute limit. | `config_models.go:384` |
| `rpm_limit` | uint64 | `0` | n/a | Requests-per-minute limit. | `config_models.go:386` |
| `auth_mode` | string | `unset` | n/a | Auth mode (e.g. oauth). (may pair with oauth fields) | `config_models.go:388` |
| `oauth_client_id` | string | `unset` | n/a | OAuth client id. (with `auth_mode`) | `config_models.go:390` |
| `oauth_redirect_uri` | string | `unset` | n/a | OAuth redirect URI. (with `auth_mode`) | `config_models.go:392` |
| `api_key_ref` | string | `unset` | n/a | Keystore reference for the API key (keys never in TOML/env). | `config_models.go:394` |
| `timeout_seconds` | int | `0` | n/a | Per-provider timeout. 0 = auto (the client's own default). | `config_models.go:396` |
| `behavior.require_reasoning_content_for_tool_calls` | *bool | `unset` | n/a | Marks a provider whose tool calls are only valid when reasoning content is preserved. Nil means unknown. | `config_models.go:405` |
| `behavior.reject_image_content` | *bool | `unset` | n/a | Marks a provider that errors on image parts, so multimodal content is stripped before the call. Nil means the behaviour is unknown and nothing is stripped. | `config_models.go:407` |
| `behavior.reject_required_tool_choice` | *bool | `unset` | n/a | Marks a provider that errors on tool_choice=required, so the framework must not force a tool call. Nil means unknown. | `config_models.go:409` |
| `behavior.fixed_temperature_models` | map[string]float64 | `[]` | n/a | Maps an exact model id served by this provider to the only temperature that model accepts; any other value is rejected at the wire. Keyed per MODEL, not per provider, because the constraint is not provider-wide: measured 2026-07-31 on https://api.moonshot.ai/v1, moonshot-v1-8k/-32k/-auto accept temperature 0 (HTTP 200) while kimi-k2.5/k2.6/k2.7-code/k3 reject it ("invalid temperature: only 1 is allowed for this model", HTTP 400). A provider-wide flag would strip determinism from the moonshot-v1 line. Exact ids only, never globs: a pattern like "kimi-*" would silently assert compatibility with unvetted future models we have no control over, and a false compatibility claim is worse than an honest gap. An undeclared model keeps its requested temperature and fails loudly at the provider rather than being guessed at. | `config_models.go:423` |

## `providers_file` (`config.go:41`)

- Type: `string`; Default: `"<dataDir>/providers.toml"`. Points at the refreshable provider metadata pack. Operator config wins over this pack; the pack wins over embedded defaults.

## `[memory]`: MemoryConfig (`config_defaults_memory.go:56`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `working_budget` | float64 | `30` | n/a | Working-memory budget %. (sum invariant) | `config_defaults_memory.go:58` |
| `working_budget_pct` | float64 | `0` | n/a | Alias; when non-zero, overwrites `working_budget` at load (`config_loader.go:96`). (overrides `working_budget`) | `config_defaults_memory.go:60` |
| `episodic_budget` | float64 | `25` | n/a | Episodic budget %. (sum invariant) | `config_defaults_memory.go:62` |
| `semantic_budget` | float64 | `20` | n/a | Semantic budget %. (sum invariant) | `config_defaults_memory.go:64` |
| `procedural_budget` | float64 | `15` | n/a | Procedural budget %. (sum invariant) | `config_defaults_memory.go:66` |
| `relationship_budget` | float64 | `10` | n/a | Relationship budget %. (sum invariant) | `config_defaults_memory.go:68` |
| `embedding_provider` | string | `unset` | n/a | Legacy embedder provider selection. (see `embedding_engine` resolution) | `config_defaults_memory.go:70` |
| `embedding_model` | string | `unset` | n/a | Embedding model. | `config_defaults_memory.go:72` |
| `embedding_engine` | string | `unset` | n/a | Selects the embedder backend. "bundled-llama.cpp" (the canonical runtime name; the bare token "bundled" is retired and accepted only as a legacy alias on read) runs the roboticus-managed llama-server sidecar over the pinned nomic GGUF. Any other value selects a config-resolved provider. Empty is the standing default and resolves to the bundled sidecar; a turnkey provider is never auto-selected without an explicit memory.embedding_provider. | `config_defaults_memory.go:79` |
| `expected_embedder_runtime` | string | `unset` | n/a | Legacy Ollama runtime-version pin. It is DECOMMISSIONED as a default in v1.2.0: the bundled embedder sidecar owns its runtime and is pinned by GGUF content hash (see internal/llm embedder_gguf.go), which supersedes the version-string drift guard the pin provided for the old Ollama path. The field is retained (empty by default, disabling the check) so an operator running their OWN Ollama embedder can still opt into version pinning; the bundled default no longer needs it. | `config_defaults_memory.go:87` |
| `embedder_extra_args` | []string | `[]` | n/a | Appends additional raw CLI arguments to the bundled embedder llama-server invocation after Roboticus's derived flags (for example ["--n-gpu-layers", "0"] or ["--threads", "4"]). Empty by default. | `config_defaults_memory.go:91` |
| `hybrid_weight_override` | float64 | `0` | n/a | 0 = adaptive (default); >0 = manual override | `config_defaults_memory.go:92` |
| `decay_half_life_days` | float64 | `7` | n/a | Memory decay half-life. | `config_defaults_memory.go:94` |
| `reranker_min_score` | float64 | `0.1` | n/a | discard evidence below this (default 0.1) | `config_defaults_memory.go:95` |
| `reranker_authority_boost` | float64 | `1.5` | n/a | canonical source multiplier (default 1.5) | `config_defaults_memory.go:96` |
| `reranker_recency_penalty` | float64 | `0.8` | n/a | old entry multiplier (default 0.8) | `config_defaults_memory.go:97` |
| `reranker_collapse_spread` | float64 | `0.05` | n/a | spread below which collapse detected (default 0.05) | `config_defaults_memory.go:98` |
| `llm_reranker_enabled` | bool | `false` | n/a | Enables LLM reranker. (gates below) | `config_defaults_memory.go:100` |
| `llm_reranker_min_candidates` | int | `5` | n/a | Min candidates to invoke LLM reranker. (with `enabled`) | `config_defaults_memory.go:102` |
| `llm_reranker_max_candidates` | int | `8` | n/a | Max candidates to LLM reranker. (with `enabled`) | `config_defaults_memory.go:104` |
| `llm_reranker_keep_top` | int | `5` | n/a | Keep-top after reranking. (with `enabled`) | `config_defaults_memory.go:106` |
| `llm_reranker_model` | string | `unset` | n/a | LLM reranker model. (with `enabled`) | `config_defaults_memory.go:108` |
| `embedding_backfill_batch` | int | `0` | n/a | Caps how many active-but-unembedded memories the consolidation embedding-backfill re-embeds per cycle. 0 = the built-in default. Raising it heals a large dark corpus (RCA CC-3) faster at the cost of more embed calls per cycle; lowering it eases load on a slow local embedder. | `config_defaults_memory.go:113` |
| `recall_batch_max` | int | `0` | n/a | Bounds how many topics one batched recall_memory call may answer. Assembling context one fact per call is what makes a multi-step task expensive before any work starts; an unbounded batch trades that for a context-bloat problem, which is worse because it degrades every later turn. 0 = auto (DefaultMemoryRecallBatchMax). | `config_defaults_memory.go:118` |
| `recall_max_output_bytes` | int | `0` | n/a | Caps bytes returned by a single recall_memory call before truncating with a narrowing hint. 0 = auto (DefaultMemoryRecallMaxOutputBytes); negative disables cap. | `config_defaults_memory.go:121` |
| `turn_budget_tokens` | int | `0` | n/a | Memory, in tokens, that one turn may retrieve. 0 = auto (DefaultMemoryTurnBudgetTokens). The tier budgets above divide it. | `config_defaults_memory.go:124` |
| `active_context_budget_tokens` | int | `0` | n/a | Token budget for the active working-memory fallback when full retrieval yields no context. 0 = auto (DefaultMemoryActiveContextBudgetTokens). | `config_defaults_memory.go:127` |
| `tool_summary_max_chars` | int | `0` | n/a | Bounds characters retained when summarizing tool outputs and compacting memory entries. 0 = auto (DefaultMemoryToolSummaryMaxChars). | `config_defaults_memory.go:130` |
| `complex_budget_factor` | float64 | `0` | n/a | Scales the turn budget for a complex question. 0 = auto (DefaultMemoryComplexBudgetFactor). | `config_defaults_memory.go:132` |
| `long_conversation_budget_factor` | float64 | `0` | n/a | Scales the turn budget in a session longer than long_conversation_turns. 0 = auto (DefaultMemoryLongConversationBudgetFactor). | `config_defaults_memory.go:135` |
| `long_conversation_turns` | int | `0` | n/a | Session length after which long_conversation_budget_factor applies. 0 = auto (DefaultMemoryLongConversationTurns). | `config_defaults_memory.go:138` |
| `candidate_limit` | int | `0` | n/a | How many rows one search leg or tier query returns before fusion and ranking. 0 = auto (DefaultMemoryCandidateLimit). | `config_defaults_memory.go:141` |
| `rrf_k` | float64 | `0` | n/a | K of reciprocal rank fusion. 0 = auto (DefaultMemoryRRFK). | `config_defaults_memory.go:143` |
| `outside_rank_weight` | float64 | `0` | n/a | Scales the rank of a row from outside text (a mail, a web page) against a row of the principal's in the same memory tier, from 0 to 1. Lower keeps more of the principal's own memory in a small band. 0 = auto (DefaultMemoryOutsideRankWeight). | `config_defaults_memory.go:147` |
| `evidence_tokens` | int | `0` | n/a | Expected tokens of one evidence item; it caps the items kept. 0 = auto (DefaultMemoryEvidenceTokens). | `config_defaults_memory.go:150` |
| `evidence_min_items` | int | `0` | n/a | Fewest evidence items kept. 0 = auto (DefaultMemoryEvidenceMinItems). | `config_defaults_memory.go:152` |
| `working_scan_rows` | int | `0` | n/a | How many recent working-memory rows of a session are read. 0 = auto (DefaultMemoryWorkingScanRows). | `config_defaults_memory.go:155` |
| `graph_scan_rows` | int | `0` | n/a | How many knowledge-graph facts are read before ranking. 0 = auto (DefaultMemoryGraphScanRows). | `config_defaults_memory.go:158` |
| `ambient_hours` | int | `0` | n/a | How far back the recent episodic rows every turn gets as ambient context reach. 0 = auto (DefaultMemoryAmbientHours). | `config_defaults_memory.go:161` |
| `ambient_rows` | int | `0` | n/a | How many recent episodic rows every turn gets as ambient context. 0 = auto (DefaultMemoryAmbientRows). | `config_defaults_memory.go:164` |
| `procedural_stat_rows` | int | `0` | n/a | How many tool success counters the procedural tier reads. 0 = auto (DefaultMemoryProceduralStatRows). | `config_defaults_memory.go:167` |
| `procedural_item_rows` | int | `0` | n/a | How many learned skills and procedural outcomes the procedural tier reads. 0 = auto (DefaultMemoryProceduralItemRows). | `config_defaults_memory.go:170` |
| `skill_min_successes` | int | `0` | n/a | How often a learned skill must have worked to be recalled. 0 = auto (DefaultMemorySkillMinSuccesses). | `config_defaults_memory.go:173` |
| `chars_per_token` | int | `0` | n/a | Converts the memory token budgets to characters. 0 = auto (DefaultMemoryCharsPerToken). | `config_defaults_memory.go:175` |
| `filtered_search_rows` | int | `0` | n/a | How many rows the search returns per leg when a tier then keeps only its own table (procedural, relationship). 0 = auto (DefaultMemoryFilteredSearchRows). | `config_defaults_memory.go:178` |
| `entity_context_facts` | int | `0` | n/a | How many of the latest facts that name a person, an organization or a place recall shows with it. 0 = auto (DefaultMemoryEntityContextFacts). | `config_defaults_memory.go:181` |
| `contact_write_seconds` | int | `0` | n/a | Bounds one background write of recall contact (last_contacted_at), which runs after the turn's read. 0 = auto (DefaultMemoryContactWriteSeconds). | `config_defaults_memory.go:184` |
| `principal_names` | []string | `[]` | n/a | Names of the principal. A fact that names one of them is about the principal: the name is never stored as a contact (dreaming plan F5). | `config_defaults_memory.go:187` |
| `retention.decay_factor` | float64 | `0.995` | n/a | Per-consolidation-pass multiplier applied to semantic confidence. Must be in (0,1]; 1 means no decay. | `memory_retention.go:18` |
| `retention.decay_floor` | float64 | `0.1` | n/a | Minimum semantic confidence that decay can reach. Must be in [0,1]. | `memory_retention.go:20` |
| `retention.cold_days` | int | `90` | n/a | How many days an active memory may go without being recalled or reinforced before it is demoted to stale. 0 = never demote. | `memory_retention.go:22` |
| `retention.stale_days` | int | `45` | n/a | How many days a demoted memory is kept before it is deleted, counted from the demotion. 0 = never delete. | `memory_retention.go:24` |
| `retention.override[].tier` | string | `unset` | n/a | "semantic" (matches semantic_memory.category) or "episodic" (matches episodic_memory.classification). | `memory_retention.go:33` |
| `retention.override[].category` | string | `unset` | n/a | Category (semantic) or classification (episodic) this override applies to. Required. | `memory_retention.go:35` |
| `retention.override[].cold_days` | *int | `unset` | n/a | Overrides memory.retention.cold_days for this category. Unset inherits; 0 = never demote. | `memory_retention.go:37` |
| `retention.override[].stale_days` | *int | `unset` | n/a | Overrides memory.retention.stale_days for this category. Unset inherits; 0 = never delete. | `memory_retention.go:39` |
| `retention.override[].decay_factor` | *float64 | `unset` | n/a | Overrides memory.retention.decay_factor. Semantic tier only. Unset inherits. | `memory_retention.go:41` |
| `retention.override[].decay_floor` | *float64 | `unset` | n/a | Overrides memory.retention.decay_floor. Semantic tier only. Unset inherits. | `memory_retention.go:43` |
| `fact_extraction.disabled` | bool | `false` | n/a | Turns fact extraction off. Curation then records why the step did nothing. | `config_defaults_memory.go:288` |
| `fact_extraction.units_per_run` | int | `0` | n/a | How many principal messages one curation run extracts. The rest wait for the next idle run, so a large backlog (the first run on an existing store) never holds the model server for long. 0 = DefaultFactExtractionUnitsPerRun. | `config_defaults_memory.go:292` |
| `fact_extraction.max_tokens` | int | `0` | n/a | Caps the reply of one extraction request. 0 = DefaultFactExtractionMaxTokens. | `config_defaults_memory.go:294` |
| `fact_extraction.context_runes` | int | `0` | n/a | How much of the assistant message before and after the principal message the request carries. 0 = DefaultFactExtractionContextRunes. | `config_defaults_memory.go:297` |
| `fact_extraction.max_attempts` | int | `0` | n/a | How often a message whose extraction failed or did not parse is tried again. A request cancelled because a turn started is not an attempt. 0 = DefaultFactExtractionMaxAttempts. | `config_defaults_memory.go:300` |
| `fact_extraction.turn_poll_millis` | int | `0` | n/a | How often a running extraction request checks whether a turn started; when one did, the request is cancelled so the turn has the model server. 0 = DefaultFactExtractionTurnPollMillis. | `config_defaults_memory.go:303` |
| `fact_extraction.images_disabled` | bool | `false` | n/a | Turns off the description of photos the principal sent. A photo message is then extracted from its text only, which for a photo without a caption is a placeholder. | `config_defaults_memory.go:306` |
| `fact_extraction.image_max_tokens` | int | `0` | n/a | Caps the reply of one photo description request. 0 = DefaultFactExtractionImageMaxTokens. | `config_defaults_memory.go:308` |
| `fact_extraction.entity_facts_per_request` | int | `0` | n/a | How many extracted facts one entity typing request sends: the step that finds the people, organizations and places a fact names. 0 = DefaultFactExtractionEntityFactsPerRequest. | `config_defaults_memory.go:311` |
| `fact_extraction.entity_known_names` | int | `0` | n/a | How many of the names memory holds (most named first) an entity typing request lists, so the model can say that a new name is a nickname or another form of one of them. 0 = DefaultFactExtractionEntityKnownNames. | `config_defaults_memory.go:315` |
| `episode_summary.disabled` | bool | `false` | n/a | Turns episode summaries off. Curation then records why the step did nothing. | `config_defaults_memory.go:374` |
| `episode_summary.units_per_run` | int | `0` | n/a | How many turns one curation run summarizes. The rest wait for the next idle run. 0 = DefaultEpisodeSummaryUnitsPerRun. | `config_defaults_memory.go:377` |
| `episode_summary.max_tokens` | int | `0` | n/a | Caps the reply of one summary request. 0 = DefaultEpisodeSummaryMaxTokens. | `config_defaults_memory.go:379` |
| `episode_summary.context_messages` | int | `0` | n/a | How many earlier messages of the same sitting the request carries, so a follow-up gets its meaning. 0 = DefaultEpisodeSummaryContextMessages. | `config_defaults_memory.go:382` |
| `episode_summary.context_runes` | int | `0` | n/a | How much of each message (the turn and its context) the request carries. 0 = DefaultEpisodeSummaryContextRunes. | `config_defaults_memory.go:385` |
| `episode_summary.max_attempts` | int | `0` | n/a | How often a turn whose summary failed or did not parse is tried again. A request cancelled because a turn started is not an attempt. 0 = DefaultEpisodeSummaryMaxAttempts. | `config_defaults_memory.go:388` |
| `fact_durability.disabled` | bool | `false` | n/a | Turns the step off. Facts then stay undecided and decay as before. | `config_defaults_memory.go:433` |
| `fact_durability.units_per_run` | int | `0` | n/a | How many facts one curation run decides. 0 = DefaultFactDurabilityUnitsPerRun. | `config_defaults_memory.go:435` |
| `fact_durability.batch_size` | int | `0` | n/a | How many facts one decision request carries. 0 = DefaultFactDurabilityBatchSize. | `config_defaults_memory.go:437` |
| `fact_durability.max_tokens` | int | `0` | n/a | Caps the reply of one request. 0 = DefaultFactDurabilityMaxTokens. | `config_defaults_memory.go:439` |
| `fact_durability.max_attempts` | int | `0` | n/a | How often a fact whose decision failed or did not parse is tried again. A request cancelled because a turn started is not an attempt. 0 = DefaultFactDurabilityMaxAttempts. | `config_defaults_memory.go:442` |
| `fact_durability.max_candidates` | int | `0` | n/a | How many older durable facts one supersession request shows with a new durable fact. 0 = DefaultFactDurabilityMaxCandidates. | `config_defaults_memory.go:445` |
| `correction_capture.disabled` | bool | `false` | n/a | Turns the step off. No lesson is written. | `memory_retention.go:150` |
| `correction_capture.units_per_run` | int | `0` | n/a | How many messages one curation run checks. 0 = DefaultCorrectionCaptureUnitsPerRun. | `memory_retention.go:152` |
| `correction_capture.max_tokens` | int | `0` | n/a | Caps the reply of one request. 0 = DefaultCorrectionCaptureMaxTokens. | `memory_retention.go:154` |
| `correction_capture.max_attempts` | int | `0` | n/a | How often a message whose check failed or did not parse is tried again. A request cancelled because a turn started is not an attempt. 0 = DefaultCorrectionCaptureMaxAttempts. | `memory_retention.go:157` |
| `correction_capture.reply_window_minutes` | int | `0` | n/a | How long after an assistant reply a message can still correct it. 0 = DefaultCorrectionCaptureReplyWindowMinutes. | `memory_retention.go:160` |
| `correction_capture.context_messages` | int | `0` | n/a | How many earlier messages of that window go with the check. 0 = DefaultCorrectionCaptureContextMessages. | `memory_retention.go:163` |
| `correction_capture.context_runes` | int | `0` | n/a | Cuts each message of the check. 0 = DefaultCorrectionCaptureContextRunes. | `memory_retention.go:165` |
| `correction_capture.echo_min_chars` | int | `0` | n/a | Shortest message that counts as a paste back when the assistant reply before it contains it. 0 = DefaultCorrectionCaptureEchoMinChars. | `memory_retention.go:168` |
| `correction_capture.max_candidates` | int | `0` | n/a | How many earlier lessons one repeat request shows with a new lesson. 0 = DefaultCorrectionCaptureMaxCandidates. | `memory_retention.go:171` |
| `correction_capture.recall_disabled` | bool | `false` | n/a | Stops lessons from reaching the turn. Curation still writes them. | `memory_retention.go:173` |
| `correction_capture.recall_tokens` | int | `0` | n/a | Caps the lesson block of an operator turn. The block holds the newest lesson of each group, the most repeated first, and drops the rest. 0 = DefaultCorrectionCaptureRecallTokens. | `memory_retention.go:176` |
| `correction_capture.recall_groups` | int | `0` | n/a | How many lesson groups one turn reads before the token cap applies. 0 = DefaultCorrectionCaptureRecallGroups. | `memory_retention.go:179` |
| `source_extraction.disabled` | bool | `false` | n/a | Turns the step off. Curation then records why it did nothing. | `memory_retention.go:270` |
| `source_extraction.units_per_run` | int | `0` | n/a | How many chunks one curation run sends. 0 = DefaultSourceExtractionUnitsPerRun. | `memory_retention.go:272` |
| `source_extraction.max_tokens` | int | `0` | n/a | Caps the reply of one request. 0 = DefaultSourceExtractionMaxTokens. | `memory_retention.go:274` |
| `source_extraction.chunk_runes` | int | `0` | n/a | Length of one chunk of a tool result. 0 = DefaultSourceExtractionChunkRunes. | `memory_retention.go:276` |
| `source_extraction.max_chunks` | int | `0` | n/a | How many chunks of one tool result are sent; the record of a longer result says how many chunks it had. 0 = DefaultSourceExtractionMaxChunks. | `memory_retention.go:279` |
| `source_extraction.request_runes` | int | `0` | n/a | Cuts the principal's message that goes with each chunk. 0 = DefaultFactExtractionContextRunes. | `memory_retention.go:282` |
| `source_extraction.max_attempts` | int | `0` | n/a | How often a chunk whose request failed or did not parse is tried again. A request cancelled because a turn started is not an attempt. 0 = DefaultFactExtractionMaxAttempts. | `memory_retention.go:285` |
| `source_extraction.source_name_runes` | int | `0` | n/a | Cuts the source name the model gives for a fact (a sender and a date, or a site). 0 = DefaultSourceExtractionSourceNameRunes. | `memory_retention.go:288` |
| `source_extraction.match_word_runes` | int | `0` | n/a | Shortest word of a fact that counts when curation checks whether the fact came from the text or from the principal's request. 0 = DefaultSourceExtractionMatchWordRunes. | `memory_retention.go:291` |
| `source_extraction.echo_min_words` | int | `0` | n/a | Shortest run of the principal's request words, in the request's order, that counts as the text repeating the request (a search page shows its own query). Curation reads such a run as the request, not as the text. 0 = DefaultSourceExtractionEchoMinWords. | `memory_retention.go:295` |
| `review.expiry_hours` | int | `0` | n/a | How long a candidate waits for a decision before it expires. 0 = DefaultMemoryReviewExpiryHours. | `memory_retention.go:360` |
| `inspiration.episodes` | int | `0` | n/a | How many of the newest episodes the pass reads. | `memory_retention.go:375` |
| `inspiration.facts` | int | `0` | n/a | How many of the newest facts the pass reads. | `memory_retention.go:377` |
| `inspiration.open_loops` | int | `0` | n/a | How many of the newest open loops the pass reads. | `memory_retention.go:379` |
| `inspiration.ideas_per_run` | int | `0` | n/a | Most ideas one pass keeps. The prompt states the same number. | `memory_retention.go:381` |
| `inspiration.max_tokens` | int | `0` | n/a | Caps the reply of the pass. | `memory_retention.go:383` |
| `inspiration.snippet_runes` | int | `0` | n/a | Cuts each episode, fact or loop in the request. | `memory_retention.go:385` |
| `inspiration.candidates` | int | `0` | n/a | How many pending ideas agency reads on one tick. | `memory_retention.go:387` |
| `inspiration.past_proposals` | int | `0` | n/a | How many of the newest accepted or rejected ideas the pass reads, so a rejected idea is not proposed again. | `memory_retention.go:389` |
| `inspiration.open_loop_max_age_days` | int | `0` | n/a | Drops working_memory open loops older than this many days from reflection inputs. | `memory_retention.go:391` |
| `inspiration.evidence_max_age_days` | int | `0` | n/a | Drops episodic and semantic memory older than this many days from reflection inputs. 0 = auto (DefaultInspirationEvidenceMaxAgeDays); negative disables age filtering. | `memory_retention.go:394` |
| `inspiration.dedup_lookback_hours` | int | `0` | n/a | Bounds how many hours back newly proposed ideas are compared against existing inspiration_ideas (any status) for duplicate evidence refs or topic overlap. 0 = auto (DefaultInspirationDedupLookbackHours); negative disables lookback dedup. | `memory_retention.go:398` |
| `inspiration.dedup_similarity_threshold` | float64 | `0` | n/a | Jaccard token-overlap threshold [0, 1] on normalized title + next_step above which a candidate idea is dropped as a rephrased duplicate of a recent idea. 0 = auto (DefaultInspirationDedupSimilarityThreshold); negative disables token-overlap dedup. | `memory_retention.go:402` |
| `inspiration.max_pending_ideas` | int | `0` | n/a | Pauses new idle inspiration reflection passes once pending inspiration_ideas reach or exceed this count (0 = auto DefaultInspirationMaxPendingIdeas; negative = unlimited). | `memory_retention.go:405` |
| `curation.min_interval_minutes` | int | `0` | n/a | Sets the minimum minutes between curation runs (0 = DefaultCurationMinIntervalMinutes). | `config_memory_curation.go:13` |
| `curation.dedup_jaccard_threshold` | float64 | `0` | n/a | Sets the Jaccard similarity floor for deduplicating memories (0 = DefaultCurationDedupJaccardThreshold). | `config_memory_curation.go:15` |
| `curation.dedup_batch_cap` | int | `0` | n/a | Bounds how many memories one deduplication pass compares (0 = DefaultCurationDedupBatchCap). | `config_memory_curation.go:17` |
| `curation.promotion_group_threshold` | float64 | `0` | n/a | Sets the similarity floor for grouping episodic entries for promotion (0 = DefaultCurationPromotionGroupThreshold). | `config_memory_curation.go:19` |
| `curation.min_promotion_group` | int | `0` | n/a | Sets the minimum group size required before promoting episodic memories (0 = DefaultCurationMinPromotionGroup). | `config_memory_curation.go:21` |
| `curation.max_distill_per_run` | int | `0` | n/a | Caps how many distilled memories one curation pass writes (0 = DefaultCurationMaxDistillPerRun). | `config_memory_curation.go:23` |
| `curation.max_distill_event_chars` | int | `0` | n/a | Caps each event entry passed to memory distillation in runes (0 = DefaultCurationMaxDistillEventChars). | `config_memory_curation.go:25` |
| `curation.min_distill_support` | int | `0` | n/a | Sets the minimum supporting episodes required to distill a semantic memory (0 = DefaultCurationMinDistillSupport). | `config_memory_curation.go:27` |
| `curation.min_fix_pattern_support` | int | `0` | n/a | Sets the minimum occurrences required to distill a fix pattern (0 = DefaultCurationMinFixPatternSupport). | `config_memory_curation.go:29` |
| `curation.min_relation_distill_support` | int | `0` | n/a | Sets the minimum co-mentions required to distill a relationship fact (0 = DefaultCurationMinRelationDistillSupport). | `config_memory_curation.go:31` |
| `curation.distilled_relation_confidence_cap` | float64 | `0` | n/a | Caps confidence on distilled relationship entries (0 = DefaultCurationDistilledRelationConfidenceCap). | `config_memory_curation.go:33` |
| `curation.min_tool_efficacy_support` | int | `0` | n/a | Sets the minimum runs required to distill a tool-efficacy insight (0 = DefaultCurationMinToolEfficacySupport). | `config_memory_curation.go:35` |
| `curation.tool_efficacy_cluster_threshold` | float64 | `0` | n/a | Sets the similarity floor for clustering tool-efficacy outcomes (0 = DefaultCurationToolEfficacyClusterThreshold). | `config_memory_curation.go:37` |
| `curation.contradiction_scan_limit` | int | `0` | n/a | Caps how many recent memories are scanned for contradictions per run (0 = DefaultCurationContradictionScanLimit). | `config_memory_curation.go:39` |
| `curation.contradiction_peer_limit` | int | `0` | n/a | Caps peer memories compared against each candidate during contradiction checks (0 = DefaultCurationContradictionPeerLimit). | `config_memory_curation.go:41` |
| `curation.contradiction_subject_threshold` | float64 | `0` | n/a | Sets the subject-overlap floor for contradiction pairing (0 = DefaultCurationContradictionSubjectThreshold). | `config_memory_curation.go:43` |
| `curation.contradiction_cosine_threshold` | float64 | `0` | n/a | Sets the embedding cosine floor for contradiction checks (0 = DefaultCurationContradictionCosineThreshold). | `config_memory_curation.go:45` |
| `curation.subject_word_count` | int | `0` | n/a | Sets how many leading content words form a memory's subject signature (0 = DefaultCurationSubjectWordCount). | `config_memory_curation.go:47` |
| `curation.importance_decay_age_days` | int | `0` | n/a | Sets the age in days after which unused memory importance decays (0 = DefaultCurationImportanceDecayAgeDays). | `config_memory_curation.go:49` |
| `curation.prune_semantic_confidence` | float64 | `0` | n/a | Sets the confidence ceiling below which stale semantic memories are pruned (0 = DefaultCurationPruneSemanticConfidence). | `config_memory_curation.go:51` |
| `curation.prune_episodic_age_days` | int | `0` | n/a | Sets the age in days after which low-value episodic memories are pruned (0 = DefaultCurationPruneEpisodicAgeDays). | `config_memory_curation.go:53` |
| `curation.obsidian_stale_days` | int | `0` | n/a | Sets the age in days after which unrefreshed Obsidian vault links are treated as stale (0 = DefaultCurationObsidianStaleDays). | `config_memory_curation.go:55` |
| `curation.tier_sync_demoted_confidence` | float64 | `0` | n/a | Sets the confidence floor assigned when a memory is demoted during tier sync (0 = DefaultCurationTierSyncDemotedConfidence). | `config_memory_curation.go:57` |
| `curation.tier_sync_boost_step` | float64 | `0` | n/a | Sets the confidence increment applied when a memory is reinforced during tier sync (0 = DefaultCurationTierSyncBoostStep). | `config_memory_curation.go:59` |
| `curation.tier_sync_boost_min_confidence` | float64 | `0` | n/a | Sets the minimum confidence eligible for tier-sync boosting (0 = DefaultCurationTierSyncBoostMinConfidence). | `config_memory_curation.go:61` |
| `curation.tier_sync_boost_age_days` | int | `0` | n/a | Sets the minimum age in days before a memory is eligible for tier-sync boosting (0 = DefaultCurationTierSyncBoostAgeDays). | `config_memory_curation.go:63` |

## `[turn_envelopes]`: TurnEnvelopesConfig (`config_types.go:459`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `heavy.context_budget` | int | `0` | n/a | Context budget of the envelope in tokens. 0 = the default of its kind. | `config_types.go:452` |
| `heavy.max_tools` | int | `0` | n/a | Tool cap of the envelope (0 in the defaults = no cap). 0 = the default of its kind. | `config_types.go:454` |
| `standard.context_budget` | int | `0` | n/a | Context budget of the envelope in tokens. 0 = the default of its kind. | `config_types.go:452` |
| `standard.max_tools` | int | `0` | n/a | Tool cap of the envelope (0 in the defaults = no cap). 0 = the default of its kind. | `config_types.go:454` |
| `standard_early.context_budget` | int | `0` | n/a | Context budget of the envelope in tokens. 0 = the default of its kind. | `config_types.go:452` |
| `standard_early.max_tools` | int | `0` | n/a | Tool cap of the envelope (0 in the defaults = no cap). 0 = the default of its kind. | `config_types.go:454` |
| `early_session_turns` | int | `0` | n/a | How many turns count as early. 0 = auto (DefaultEarlySessionTurns). | `config_types.go:467` |
| `widened.context_budget` | int | `0` | n/a | Context budget of the envelope in tokens. 0 = the default of its kind. | `config_types.go:452` |
| `widened.max_tools` | int | `0` | n/a | Tool cap of the envelope (0 in the defaults = no cap). 0 = the default of its kind. | `config_types.go:454` |
| `conversational.context_budget` | int | `0` | n/a | Context budget of the envelope in tokens. 0 = the default of its kind. | `config_types.go:452` |
| `conversational.max_tools` | int | `0` | n/a | Tool cap of the envelope (0 in the defaults = no cap). 0 = the default of its kind. | `config_types.go:454` |
| `context_setting.context_budget` | int | `0` | n/a | Context budget of the envelope in tokens. 0 = the default of its kind. | `config_types.go:452` |
| `context_setting.max_tools` | int | `0` | n/a | Tool cap of the envelope (0 in the defaults = no cap). 0 = the default of its kind. | `config_types.go:454` |
| `inspection.context_budget` | int | `0` | n/a | Context budget of the envelope in tokens. 0 = the default of its kind. | `config_types.go:452` |
| `inspection.max_tools` | int | `0` | n/a | Tool cap of the envelope (0 in the defaults = no cap). 0 = the default of its kind. | `config_types.go:454` |
| `delegation.context_budget` | int | `0` | n/a | Context budget of the envelope in tokens. 0 = the default of its kind. | `config_types.go:452` |
| `delegation.max_tools` | int | `0` | n/a | Tool cap of the envelope (0 in the defaults = no cap). 0 = the default of its kind. | `config_types.go:454` |
| `analysis_authoring.context_budget` | int | `0` | n/a | Context budget of the envelope in tokens. 0 = the default of its kind. | `config_types.go:452` |
| `analysis_authoring.max_tools` | int | `0` | n/a | Tool cap of the envelope (0 in the defaults = no cap). 0 = the default of its kind. | `config_types.go:454` |
| `web_read.context_budget` | int | `0` | n/a | Context budget of the envelope in tokens. 0 = the default of its kind. | `config_types.go:452` |
| `web_read.max_tools` | int | `0` | n/a | Tool cap of the envelope (0 in the defaults = no cap). 0 = the default of its kind. | `config_types.go:454` |
| `memory_action.context_budget` | int | `0` | n/a | Context budget of the envelope in tokens. 0 = the default of its kind. | `config_types.go:452` |
| `memory_action.max_tools` | int | `0` | n/a | Tool cap of the envelope (0 in the defaults = no cap). 0 = the default of its kind. | `config_types.go:454` |
| `source_code.context_budget` | int | `0` | n/a | Context budget of the envelope in tokens. 0 = the default of its kind. | `config_types.go:452` |
| `source_code.max_tools` | int | `0` | n/a | Tool cap of the envelope (0 in the defaults = no cap). 0 = the default of its kind. | `config_types.go:454` |
| `scheduling.context_budget` | int | `0` | n/a | Context budget of the envelope in tokens. 0 = the default of its kind. | `config_types.go:452` |
| `scheduling.max_tools` | int | `0` | n/a | Tool cap of the envelope (0 in the defaults = no cap). 0 = the default of its kind. | `config_types.go:454` |
| `artifact_write.context_budget` | int | `0` | n/a | Context budget of the envelope in tokens. 0 = the default of its kind. | `config_types.go:452` |
| `artifact_write.max_tools` | int | `0` | n/a | Tool cap of the envelope (0 in the defaults = no cap). 0 = the default of its kind. | `config_types.go:454` |
| `direct_execution.context_budget` | int | `0` | n/a | Context budget of the envelope in tokens. 0 = the default of its kind. | `config_types.go:452` |
| `direct_execution.max_tools` | int | `0` | n/a | Tool cap of the envelope (0 in the defaults = no cap). 0 = the default of its kind. | `config_types.go:454` |

## `[cache]`: CacheConfig (`config_types.go:255`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `prompt_compression` | bool | `false` | n/a | Enables prompt compression. (with target ratio) | `config_types.go:257` |
| `compression_target_ratio` | float64 | `0.5` | n/a | Target compression ratio. (with above) | `config_types.go:259` |
| `prompt_caching` | *bool | `unset` | n/a | Enables provider prompt caching (e.g. Anthropic cache_control breakpoints). Default on. | `config_types.go:261` |
| `prompt_cache_ttl` | string | `"auto"` | n/a | Selects the Anthropic prompt cache TTL: "5m", "1h", or "auto" (default: "auto"). | `config_types.go:263` |

## `[treasury]`: TreasuryConfig (`config_types.go:272`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `daily_cap` | float64 | `2000` | n/a | Daily spend cap. It is an ALIAS: on load it is resolved against `daily_transfer_limit`, the key the x402 gate actually enforces, and the MORE RESTRICTIVE of the two wins. Both names then report the enforced value, so a reader of either sees the cap that is really in force. | `config_types.go:277` |
| `per_payment_cap` | float64 | `100` | n/a | Per-payment cap. | `config_types.go:279` |
| `transfer_limit` | float64 | `500` | n/a | Per-hour transfer cap. It is an ALIAS: on load it is resolved against `hourly_transfer_limit`, the key the x402 gate actually enforces, and the MORE RESTRICTIVE of the two wins. | `config_types.go:283` |
| `minimum_reserve` | float64 | `5` | n/a | Minimum wallet reserve. | `config_types.go:285` |
| `hourly_transfer_limit` | float64 | `500` | n/a | Hourly transfer limit. | `config_types.go:287` |
| `daily_transfer_limit` | float64 | `2000` | n/a | Daily transfer limit. | `config_types.go:289` |
| `daily_inference_budget` | float64 | `50` | n/a | Daily LLM inference spend cap in USD. 0 = unset, no ceiling. ENFORCED at llm.Service.checkInferenceBudget, on every completion, for every service in the process. On reaching it the run STOPS: the budget is a budget. There used to be an operator ask on attended runs, which blocked the inference call on an approval decision for up to approvals.timeout_seconds -- the whole turn budget, so the ask could cost more wall clock than the work it was rescuing. That wait is deleted. A spend total that cannot be read stops the turn too, rather than being read as zero spent. | `config_types.go:298` |

## `[channels]`: ChannelsConfig (`config_channels.go:168`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `telegram.enabled` | bool | `false` | n/a | Turns the Telegram adapter on. | `config_channels.go:198` |
| `telegram.token_ref` | string | `unset` | n/a | Names the keystore entry holding the bot token. Tokens are never read from the environment or stored in config. | `config_channels.go:201` |
| `telegram.allowed_chat_ids` | []int64 | `[]` | n/a | Restricts which Telegram chat ids may reach the agent. Empty allows none. | `config_channels.go:203` |
| `telegram.poll_timeout_seconds` | int | `0` | n/a | Long-poll timeout. | `config_channels.go:205` |
| `telegram.webhook_secret` | string | `unset` | n/a | Shared secret Telegram must present on webhook calls. | `config_channels.go:207` |
| `whatsapp.enabled` | bool | `false` | n/a | Turns the WhatsApp adapter on. | `config_channels.go:213` |
| `whatsapp.token_ref` | string | `unset` | n/a | Names the keystore entry holding the Cloud API access token. Tokens are never read from the environment or stored in config. | `config_channels.go:216` |
| `whatsapp.phone_number_id` | string | `unset` | n/a | WhatsApp Cloud API phone-number id messages are sent from. | `config_channels.go:218` |
| `whatsapp.verify_token` | string | `unset` | n/a | Token Meta echoes during webhook verification. | `config_channels.go:220` |
| `whatsapp.allowed_numbers` | []string | `[]` | n/a | Restricts which sender numbers may reach the agent. Empty allows none. | `config_channels.go:222` |
| `whatsapp.app_secret` | string | `unset` | n/a | Meta app secret used to verify the webhook signature. Without it, webhooks are rejected unless allow_unsigned_webhooks is explicitly set. | `config_channels.go:225` |
| `whatsapp.allow_unsigned_webhooks` | bool | `false` | n/a | Explicit INSECURE dev opt-out: accept webhooks when no app_secret is set. Default false — validation fails closed. | `config_channels.go:228` |
| `discord.enabled` | bool | `false` | n/a | Turns the Discord adapter on. | `config_channels.go:234` |
| `discord.token_ref` | string | `unset` | n/a | Names the keystore entry holding the bot token. Tokens are never read from the environment or stored in config. | `config_channels.go:237` |
| `discord.allowed_guild_ids` | []string | `[]` | n/a | Restricts which guilds may reach the agent. Empty allows none. | `config_channels.go:239` |
| `slack.enabled` | bool | `false` | n/a | Turns the Slack adapter on. | `config_channels_slack.go:23` |
| `slack.mode` | string | `unset` | n/a | "user" (the EA's own Slack user account, not the operator's) or "bot" (the app's bot user). It has no default: an enabled Slack channel without a mode fails validation, and the daemon never falls back from one mode's token to the other's. The mode also sets the tools: slack_search_messages is registered in user mode only, because Slack refuses search with a bot token. Both modes register the write tools; slack_post_message and slack_add_reaction run only after a person approves each call. | `config_channels_slack.go:30` |
| `slack.allowed_channel_ids` | []string | `[]` | n/a | Restricts which Slack conversation ids (C…, G…, D…) may reach the agent. A message passes when its conversation is listed here OR its sender is in allowed_user_ids. Both lists empty allows none. | `config_channels_slack.go:34` |
| `slack.allowed_user_ids` | []string | `[]` | n/a | Restricts which Slack user ids (U…, W…) may reach the agent from any conversation the EA is in, including direct messages. | `config_channels_slack.go:37` |
| `signal.enabled` | bool | `false` | n/a | Turns the Signal adapter on. | `config_channels.go:245` |
| `signal.phone_number` | string | `unset` | n/a | Registered Signal number the agent sends from. | `config_channels.go:247` |
| `signal.daemon_url` | string | `unset` | n/a | Signal-cli daemon endpoint the adapter talks to. | `config_channels.go:249` |
| `signal.allowed_numbers` | []string | `[]` | n/a | Restricts which sender numbers may reach the agent. Empty allows none. | `config_channels.go:251` |
| `calendar.enabled` | bool | `false` | n/a | Turns the calendar adapter on. | `config_channels_slack.go:60` |
| `calendar.caldav_url` | string | `unset` | n/a | Calendar collection URL the client reads and writes. It is one endpoint for both directions, unlike the separate IMAP and SMTP hosts of email. | `config_channels_slack.go:63` |
| `calendar.username` | string | `unset` | n/a | Delegate account name used for CalDAV auth. The password is never stored here: it comes from the keystore. | `config_channels_slack.go:66` |
| `calendar.credential_ref` | string | `unset` | n/a | Names the keystore entry holding the account password. Passwords are never read from the environment or stored in config. | `config_channels_slack.go:69` |
| `calendar.oauth2_token_env` | string | `unset` | n/a | Names the environment variable holding an OAuth2 access token (with use_oauth2). | `config_channels_slack.go:71` |
| `calendar.use_oauth2` | bool | `false` | n/a | Authenticates with an OAuth2 token instead of a password. | `config_channels_slack.go:73` |
| `calendar.oauth2_token_url` | string | `unset` | n/a | Provider token endpoint used to refresh the access token (with use_oauth2). The refresh token comes from the keystore (calendar_oauth2_refresh_token). Empty disables refresh: the token from oauth2_token_env is used until it expires. | `config_channels_slack.go:77` |
| `calendar.oauth2_client_id` | string | `unset` | n/a | OAuth client id the refresh is made for (with oauth2_token_url). A client secret, when the provider needs one, comes from the keystore (calendar_oauth2_client_secret). | `config_channels_slack.go:81` |
| `calendar.time_zone` | string | `unset` | n/a | IANA time zone the principal's hours are read in (e.g. Asia/Dubai). Empty leaves the runtime to fall back to the host zone. | `config_channels_slack.go:84` |
| `calendar.working_hours` | string | `unset` | n/a | Free-time search window, for example "Mon-Fri 09:00-17:00". Empty means no working hours, so the search finds no free time. | `config_channels_slack.go:87` |
| `calendar.proposed_slot_count` | int | `0` | n/a | Most free slots one search returns (EA-R14). 0 means the search returns no slots: the cap is a required setting with no shipped value. | `config_channels_slack.go:90` |
| `calendar.poll_interval_seconds` | int | `0` | n/a | How often the calendar is polled. 0 = auto. | `config_channels_slack.go:92` |
| `email.enabled` | bool | `false` | n/a | Turns the email adapter on. | `config_channels.go:257` |
| `email.imap_host` | string | `unset` | n/a | IMAP server hostname used to receive mail. | `config_channels.go:259` |
| `email.imap_port` | int | `0` | n/a | IMAP server port. | `config_channels.go:261` |
| `email.imap_security` | string | `unset` | n/a | Selects the receive-path transport security: auto, tls, or plain. Auto uses implicit TLS for conventional remote ports and plain sockets for local bridge-style endpoints (e.g. Proton Bridge on 127.0.0.1). | `config_channels.go:265` |
| `email.pop3_host` | string | `unset` | n/a | POP3 server hostname, an alternative to IMAP for receiving mail. | `config_channels.go:267` |
| `email.pop3_port` | int | `0` | n/a | POP3 server port (with pop3_host). | `config_channels.go:269` |
| `email.pop3_security` | string | `unset` | n/a | Selects the POP3 transport security: auto, tls, or plain (with pop3_host). | `config_channels.go:271` |
| `email.smtp_host` | string | `unset` | n/a | SMTP server hostname used to send mail. | `config_channels.go:273` |
| `email.smtp_port` | int | `0` | n/a | SMTP server port. 0 = auto (mail.DefaultSMTPPort, 587). | `config_channels.go:275` |
| `email.smtp_security` | string | `unset` | n/a | Selects the send-path transport security (auto, tls, plain, starttls). Local bridges (e.g. Proton Bridge on 127.0.0.1) use starttls. | `config_channels.go:278` |
| `email.username` | string | `unset` | n/a | Mailbox account name used for IMAP/POP3/SMTP auth. The password is never stored here: it comes from the keystore. | `config_channels.go:281` |
| `email.from_address` | string | `unset` | n/a | Envelope/from address outgoing mail is sent as. | `config_channels.go:283` |
| `email.allowed_senders` | []string | `[]` | n/a | Restricts which sender addresses may reach the agent. Empty allows none. | `config_channels.go:285` |
| `email.authserv_id` | string | `unset` | n/a | Authserv-id of the receiving mail provider: the name that provider writes at the start of the Authentication-Results header it adds to every message (for example "mx.example.com"). Only the topmost Authentication-Results header carrying this id is read; every other one is ignored. There is no default. When it is empty NO inbound sender is authenticated, so inbound mail is always capped at Peer authority. A sender is authenticated only when the provider reports DMARC pass with alignment AND a local DKIM signature also passes, so dkim.enabled must be on as well. | `config_channels.go:293` |
| `email.poll_interval_seconds` | int | `0` | n/a | How often the mailbox is polled when IMAP IDLE is off. 0 = auto (mail.DefaultPollIntervalSec, 30). | `config_channels.go:296` |
| `email.oauth2_token_env` | string | `unset` | n/a | Names the environment variable holding an OAuth2 access token (with use_oauth2). | `config_channels.go:298` |
| `email.use_oauth2` | bool | `false` | n/a | Authenticates with an OAuth2 token instead of a password. | `config_channels.go:300` |
| `email.oauth2_token_url` | string | `unset` | n/a | Provider token endpoint used to refresh the access token (with use_oauth2), e.g. https://oauth2.googleapis.com/token or https://login.microsoftonline.com/<tenant>/oauth2/v2.0/token. The refresh token comes from the keystore (email_oauth2_refresh_token). Empty disables refresh. | `config_channels.go:305` |
| `email.oauth2_client_id` | string | `unset` | n/a | OAuth client id the refresh is made for (with oauth2_token_url). A client secret, when the provider needs one, comes from the keystore (email_oauth2_client_secret). | `config_channels.go:309` |
| `email.accounts.<name>.imap_host` | string | `unset` | n/a | IMAP server hostname of this account. | `config_channels.go:324` |
| `email.accounts.<name>.imap_port` | int | `0` | n/a | IMAP server port. | `config_channels.go:326` |
| `email.accounts.<name>.imap_security` | string | `unset` | n/a | Auto, tls, plain or starttls. | `config_channels.go:328` |
| `email.accounts.<name>.pop3_host` | string | `unset` | n/a | POP3 server hostname. | `config_channels.go:330` |
| `email.accounts.<name>.pop3_port` | int | `0` | n/a | POP3 server port. | `config_channels.go:332` |
| `email.accounts.<name>.pop3_security` | string | `unset` | n/a | Auto, tls, plain or starttls. | `config_channels.go:334` |
| `email.accounts.<name>.smtp_host` | string | `unset` | n/a | SMTP server hostname of this account. | `config_channels.go:336` |
| `email.accounts.<name>.smtp_port` | int | `0` | n/a | SMTP server port. 0 = auto (587). | `config_channels.go:338` |
| `email.accounts.<name>.smtp_security` | string | `unset` | n/a | Auto, tls, plain or starttls. | `config_channels.go:340` |
| `email.accounts.<name>.username` | string | `unset` | n/a | Mailbox account name used for auth. | `config_channels.go:342` |
| `email.accounts.<name>.from_address` | string | `unset` | n/a | Address mail from this account is sent as. | `config_channels.go:344` |
| `email.accounts.<name>.use_oauth2` | bool | `false` | n/a | Authenticates with an OAuth2 token instead of a password. | `config_channels.go:346` |
| `email.accounts.<name>.oauth2_token_env` | string | `unset` | n/a | Names the environment variable holding an OAuth2 access token. | `config_channels.go:348` |
| `email.accounts.<name>.oauth2_token_url` | string | `unset` | n/a | Provider token endpoint used to refresh the access token. | `config_channels.go:350` |
| `email.accounts.<name>.oauth2_client_id` | string | `unset` | n/a | OAuth client id the refresh is made for. | `config_channels.go:352` |
| `voice.enabled` | bool | `false` | n/a | Turns the legacy voice channel adapter on. Prefer the top-level [voice] section. | `config_channels.go:446` |
| `voice.stt_backend` | string | `unset` | n/a | Selects the speech-to-text backend (legacy; superseded by [voice]). | `config_channels.go:448` |
| `voice.tts_backend` | string | `unset` | n/a | Selects the text-to-speech backend (legacy; superseded by [voice]). | `config_channels.go:450` |
| `voice.stt_model` | string | `unset` | n/a | Speech-to-text model name (legacy; superseded by [voice]). | `config_channels.go:452` |
| `voice.tts_model` | string | `unset` | n/a | Text-to-speech model name (legacy; superseded by [voice]). | `config_channels.go:454` |
| `voice.tts_voice` | string | `unset` | n/a | Text-to-speech voice name (legacy; superseded by [voice]). | `config_channels.go:456` |
| `voice.tts_path` | string | `unset` | n/a | Local text-to-speech binary path (legacy; superseded by [voice]). | `config_channels.go:458` |
| `voice.whisper_path` | string | `unset` | n/a | Whisper.cpp binary path (legacy; superseded by [voice]). | `config_channels.go:460` |
| `voice.whisper_model_path` | string | `unset` | n/a | Whisper model file path (legacy; superseded by [voice]). | `config_channels.go:462` |
| `startup_announcements` | []string | `[]` | n/a | Lists the channels on which to announce to the operator that the agent is online when the daemon starts. Empty disables startup announcements. | `config_channels.go:189` |

## `[security]`: SecurityConfig (`config_types.go:358`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `allowed_paths` | []string | `[]` | n/a | Filesystem allowlist (tilde-expanded; auto-augmented with vault + script paths in `NormalizePaths`). | `config_types.go:360` |
| `script_allowed_paths` | []string | `[]` | n/a | Paths scripts may access. | `config_types.go:362` |
| `threat_caution_ceiling` | string | `unset` | External \| Peer \| SelfGenerated | Authority cap when a message is judged "caution". Load-time heal converges invalid/legacy values to `External`. | `config_types.go:364` |
| `allowlist_authority` | string | `"Peer"` | External \| Peer \| SelfGenerated \| Operator | Authority granted to allowlisted peers. (healed + validated) | `config_types.go:366` |
| `trusted_authority` | string | `"Operator"` | External \| Peer \| SelfGenerated \| Operator | Authority granted via trusted-sender grant. (healed + validated) | `config_types.go:368` |
| `api_authority` | string | `"Peer"` | External \| Peer \| SelfGenerated \| Operator | Authority granted to API/dashboard actors. (healed + validated) | `config_types.go:370` |
| `untrusted_taint` | bool | `true` | n/a | Limits a turn after text that an outside author wrote enters it: mail, calendar, web pages, Slack reads and MCP results (KOP-311). A tainted turn cannot run a RiskDangerous tool, and an outward tool whose argument came from that text needs approval. Default true. false turns the gate off for this agent, and boot logs a warning. | `config_types.go:375` |
| `trusted_sender_ids` | []string | `[]` | n/a | Lists sender/chat IDs that receive Operator authority via the SecurityClaim resolver's TrustedAuthority grant. Matches Rust's channels.trusted_sender_ids configuration. | `config_types.go:379` |
| `operator_sender_ids` | []string | `[]` | n/a | Lists the sender/chat IDs that ARE the operator (the agent's owner), captured at onboarding. A match grants the top human authority via the SecurityClaim resolver's operator-identity grant — distinct from the manual trusted_sender_ids escape hatch and from the allowlist (non-operator allowlisted peers stay Peer). This makes the operator's own channel operator-level without manual wiring. | `config_types.go:386` |
| `filesystem.tool_allowed_paths` | []string | `[]` | n/a | Extra roots tools may read/write outside the workspace. | `config_subsystems.go:620` |
| `filesystem.script_allowed_paths` | []string | `[]` | n/a | Extra roots scripts may access; entries must be absolute (validateSecurityPaths). | `config_subsystems.go:622` |
| `filesystem.workspace_only` | bool | `true` | n/a | Confines filesystem access to the agent workspace. | `config_subsystems.go:624` |
| `filesystem.deny_on_empty_allowlist` | bool | `true` | n/a | Makes an empty tool allowlist deny every path. Setting it false is fail-OPEN and is warned about at startup. | `config_subsystems.go:626` |

## `[skills]`: SkillsConfig (`config_subsystems.go:90`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `directory` | string | `unset` | n/a | Skills directory (tilde-expanded). | `config_subsystems.go:92` |
| `watch_mode` | bool | `true` | n/a | Watches the skills dir for changes. | `config_subsystems.go:94` |
| `script_timeout_seconds` | int | `30` | n/a | Per-script timeout. | `config_subsystems.go:96` |
| `script_max_output_bytes` | int | `1048576` | n/a | Max script stdout captured. | `config_subsystems.go:98` |
| `allowed_interpreters` | []string | `["sh", "bash", "python3", "node", "ruby", "perl", "pwsh", "gosh"]` | n/a | Allowed script interpreters (WIRED). | `config_subsystems.go:100` |
| `sandbox_env` | bool | `true` | n/a | Has no effect since KOP-313: every script gets the child env allowlist plus sandbox.env_passthrough. It stays so existing configs load. | `config_subsystems.go:103` |
| `hot_reload` | bool | `true` | n/a | Hot-reload skills. | `config_subsystems.go:105` |
| `script_max_memory_bytes` | int64 | `268435456` | n/a | Per-script memory cap; overrides sandbox mem ceiling for scripts. (`ScriptSandboxConfig`) | `config_subsystems.go:107` |
| `workspace_dir` | string | `unset` | n/a | Script workspace dir override. | `config_subsystems.go:109` |

## `[session]`: SessionConfig (`config_types.go:239`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `scope_mode` | string | `"peer"` | agent \| peer \| group | Session scoping. | `config_types.go:241` |
| `ttl_seconds` | int | `86400` | n/a | Session TTL. | `config_types.go:243` |
| `tool_work_ledger_entries` | int | `0` | n/a | How many prior tool actions a rebuilt session replays to the model as work already done. Only user/assistant/system messages are persisted, so without this a session rebuilt after a suspend, restart, or approval has no record of what the agent actually did and redoes it. 0 = auto (DefaultToolWorkLedgerEntries); negative disables the ledger entirely. | `config_types.go:249` |

## `[wallet]`: WalletConfig (`config_types.go:314`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `path` | string | `"<dataDir>/wallet.enc"` | n/a | Encrypted wallet file (tilde-expanded). | `config_types.go:316` |
| `chain_id` | uint64 | `8453` | n/a | EVM chain id. | `config_types.go:318` |
| `rpc_url` | string | `"https://mainnet.base.org"` | n/a | Chain RPC endpoint. (scheme+host validated (`validateWallet`)) | `config_types.go:320` |
| `balance_poll_seconds` | int | `60` | n/a | 0 = disabled, default 60 | `config_types.go:321` |
| `usdc_address` | string | `unset` | n/a | USDC ERC-20 contract for this chain, used by the x402 autonomous-payment minimum-reserve gate to read the spendable balance. When empty, the reserve gate is disabled (per-payment + hourly/daily still enforce) and the daemon warns at activation. | `config_types.go:326` |
| `payment_confirmations` | int | `3` | n/a | How many blocks must hold a service payment before the request may enter payment_verified (the payment block counts as 1). Default 3. Verification also needs RPCURL and USDCAddress; without them every payment is refused. | `config_types.go:330` |

## `[plugins]`: PluginsConfig (`config_types.go:334`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `dir` | string | `"<dataDir>/plugins"` | n/a | Plugin directory (tilde-expanded). | `config_types.go:336` |
| `allow` | []string | `[]` | n/a | Plugin allowlist. | `config_types.go:338` |
| `deny` | []string | `[]` | n/a | Plugin denylist. | `config_types.go:340` |
| `strict_permissions` | bool | `true` | n/a | Enforces strict plugin permissions. | `config_types.go:342` |
| `catalog_url` | string | `"https://kopos.ai/registry/plugins.json"` | n/a | Plugin catalog URL. | `config_types.go:344` |

## `[apps]`: AppsConfig (`config_types.go:350`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `source` | string | `"https://github.com/Outrider-Labs/kopos-apps/archive/refs/heads/main.tar.gz"` | n/a | Installable-app package source. | `config_types.go:352` |

## `[approvals]`: ApprovalsConfig (`config_approvals.go:11`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `enabled` | bool | `false` | n/a | Human-in-the-loop tool gating. | `config_approvals.go:13` |
| `gated_tools` | []string | `[]` | n/a | Tools requiring approval. (with `enabled`) | `config_approvals.go:15` |
| `blocked_tools` | []string | `[]` | n/a | Tools always blocked. | `config_approvals.go:17` |
| `timeout_seconds` | int | `300` | n/a | Approval wait timeout. (with `enabled`) | `config_approvals.go:19` |
| `rules[].name` | string | `unset` | n/a | Labels the rule in the approval row and in the diagnostics. Empty gets "rules[i]". | `config_approvals.go:40` |
| `rules[].tool` | string | `unset` | n/a | Tool name the rule applies to. Required. | `config_approvals.go:42` |
| `rules[].field` | string | `unset` | n/a | Top-level key of the call's JSON arguments, matched the way encoding/json matches it: exactly first, then ignoring case. A string value matches the pattern directly. For a list of strings, "ask" and "deny" match when ANY element matches, and "allow" requires EVERY element to match (an empty list matches nothing). Arguments the framework cannot read gate an "ask" or "deny" rule and never satisfy an "allow" rule. | `config_approvals.go:48` |
| `rules[].pattern` | string | `unset` | n/a | Go regular expression tested against the field value. It is not anchored, so "@example\\.com$" matches a suffix and "." matches everything. | `config_approvals.go:51` |
| `rules[].action` | string | `unset` | n/a | "ask" (require approval), "allow" (run without approval even when the tool is in gated_tools) or "deny" (refuse the call). Required. | `config_approvals.go:54` |
| `approvers` | []string | `[]` | n/a | Operator ids that may approve or deny a request. Empty (the default) lets every operator decide. A decision from an operator outside the list is refused and recorded, and the request stays pending. | `config_approvals.go:28` |
| `spend_threshold` | float64 | `0` | n/a | In dollars. A call to a tool that declares a spend asks for approval when the spend is above it. A spend the tool cannot read also asks. 0 (the default) turns it off. | `config_approvals.go:31` |
| `require_confirmation` | string | `unset` | n/a | Asks for approval by the tool's declared risk: "never" (the default), "caution" (caution and dangerous tools), "dangerous" (dangerous tools) or "always". | `config_approvals.go:34` |

## `[abuse]`: AbuseConfig (`config_types.go:105`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `enabled` | bool | `false` | n/a | Abuse tracking. | `config_types.go:107` |

## `[rate_limit]`: RateLimitConfig (`config_types.go:124`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `enabled` | bool | `false` | n/a | Per-IP HTTP rate limiting. (gates below) | `config_types.go:126` |
| `requests_per_window` | int | `0` | n/a | Requests per window. (with `enabled`) | `config_types.go:128` |
| `window_seconds` | int | `0` | n/a | Window length. (with `enabled`) | `config_types.go:130` |

## `[agency]`: AgencyConfig (`agency_config.go:87`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `enabled` | bool | `false` | n/a | Enables proactive-work discovery + autonomous exec. | `agency_config.go:89` |
| `paused` | bool | `false` | n/a | Halts all unasked agency actions without erasing configured level or bounds. | `agency_config.go:91` |
| `agency_level` | string | `"disabled"` | disabled \| conservative \| balanced \| proactive \| aggressive | Proactivity level. | `agency_config.go:93` |
| `autonomy_level` | string | `"always_ask"` | always_ask \| ask_for_writes \| ask_for_sensitive_actions \| ask_only_on_policy_escalation \| never_ask_not_recommended | Autonomy/approval posture. | `agency_config.go:95` |
| `cadence_minutes` | int | `360` | n/a | Agency loop cadence. | `agency_config.go:97` |
| `max_concurrent_tasks` | int | `1` | n/a | Max concurrent agency tasks. | `agency_config.go:99` |
| `max_execution_turns` | int | `0` | n/a | Caps ReAct loop iterations per autonomous agency execution turn (0 = auto DefaultAgencyMaxExecutionTurns; negative = inherit agent.autonomy_max_react_turns). | `agency_config.go:102` |
| `cloud_token_daily_limit` | int | `0` | n/a | Per-window paid-cloud token cap for agency turns. When both cloud_token_daily_limit and cloud_cost_daily_limit are 0 (default), agency runs on local models only and refuses cloud fallback. | `agency_config.go:106` |
| `cloud_cost_daily_limit` | float64 | `0` | n/a | Per-window paid-cloud spend cap in USD for agency turns. 0 imposes no separate USD ceiling (when both token and cost limits are 0, cloud fallback is refused). | `agency_config.go:109` |
| `cloud_budget_window_hours` | int | `24` | n/a | Rolling window in hours for agency cloud token and cost caps. 0 defaults to 24 hours. | `agency_config.go:112` |
| `allowed_scopes` | []string | `["scheduler", "tasks", "memory"]` | n/a | Enabled provider scopes. `relationship`/`vault` valid but off by default. (each validated) | `agency_config.go:114` |
| `allowed_action_classes` | []string | `["observe", "summarize", "diagnose"]` | n/a | Emittable action classes; `queue_scheduler_job` has no executor (degraded to propose_only). (each validated) | `agency_config.go:116` |
| `quiet_hours_start` | string | `unset` | n/a | Quiet-hours start. (with end) | `agency_config.go:118` |
| `decision_cooldown_minutes` | int | `30` | n/a | Suppresses re-deciding the same candidate within this window, bounding audit bloat. | `agency_config.go:132` |
| `max_candidate_attempts` | int | `5` | n/a | Park a candidate after N failed investigations. | `agency_config.go:134` |
| `max_diagnose_attempts` | int | `1` | n/a | Caps executed attempts for read-only agency candidates (observe, summarize, diagnose) before parking, preventing unchanging working_memory rows from re-running 5 times. | `agency_config.go:137` |
| `attempt_window_hours` | int | `24` | n/a | Attempt-counting window. | `agency_config.go:139` |
| `park_retry_after_hours` | int | `168` | n/a | Parking horizon before reconsidering. | `agency_config.go:141` |
| `quiet_hours_end` | string | `unset` | n/a | Quiet-hours end. (with start) | `agency_config.go:143` |
| `outreach.enabled` | bool | `false` | n/a | Lets the agent send its own proposals to the operator unasked. Off by default. | `agency_config.go:224` |
| `outreach.max_per_day` | int | `3` | n/a | Most unasked messages in one local calendar day. | `agency_config.go:226` |
| `outreach.min_interval_minutes` | int | `120` | n/a | Shortest time between two unasked messages. | `agency_config.go:228` |
| `outreach.platforms` | []string | `[]` | n/a | Limits the channels used (for example telegram). Empty = every operator route. | `agency_config.go:230` |
| `earned_autonomy.enabled` | bool | `false` | n/a | Lets the agent ask for a grant. Off by default. | `agency_config.go:295` |
| `earned_autonomy.min_decisions` | int | `10` | n/a | How many confirm or decline answers in one class the agent needs before it asks. | `agency_config.go:297` |
| `earned_autonomy.min_acceptance_rate` | float64 | `0.9` | n/a | Share of those answers that must be confirmations (0-1). | `agency_config.go:299` |
| `earned_autonomy.window_days` | int | `30` | n/a | How far back the answers count, and how long a refused request blocks a new one. | `agency_config.go:301` |
| `notification_policy` | string | `"summary_only"` | summary_only \| every_action \| silent_audit | Notification policy. | `agency_config.go:149` |
| `prefer_local_model` | bool | `true` | n/a | Routes agency-delegated (autonomous) turns to a local model (free) instead of a paid cloud provider, with cloud as fallback when no local model is available. Scoped to autonomous turns only — it never affects interactive user turns. Default true: the agency loop runs low-complexity observe/summarize/diagnose checks every cadence tick, so paying a cloud provider for them is the recurring autonomous-cost burn. | `agency_config.go:156` |
| `read_only_no_reasoning` | bool | `true` | n/a | Sets NoReasoning on read-only agency turns (observe, summarize, diagnose) when routed to a local hybrid-reasoning model, avoiding 600-900 token thinking overhead per step. | `agency_config.go:159` |
| `read_only_max_turns` | int | `4` | n/a | Caps ReAct loop iterations for read-only agency turns (observe, summarize, diagnose). 0 defaults to DefaultAgencyReadOnlyMaxTurns; negative disables the read-only-specific cap. | `agency_config.go:162` |

## `[mcp]`: MCPConfig (`config_types.go:55`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `servers[].name` | string | `unset` | n/a | Unique identifier for this MCP server; it keys the server's keystore entries. | `config_types.go:62` |
| `servers[].transport` | string | `unset` | n/a | How the server is reached: "stdio" (launch a local process), "streamable-http" (MCP 2025-11-25 HTTP transport), or "sse" (legacy HTTP SSE fallback). | `config_types.go:65` |
| `servers[].command` | string | `unset` | n/a | Executable launched for a stdio server (with transport="stdio"). | `config_types.go:67` |
| `servers[].args` | []string | `[]` | n/a | Arguments passed to Command (with transport="stdio"). | `config_types.go:69` |
| `servers[].url` | string | `unset` | n/a | Endpoint for an sse server (with transport="sse"). | `config_types.go:71` |
| `servers[].env` | map[string]string | `[]` | n/a | Extra environment variables set for a stdio server process. | `config_types.go:73` |
| `servers[].enabled` | bool | `false` | n/a | Turns this MCP server on; a disabled entry stays in config but is not connected. | `config_types.go:75` |
| `servers[].auth_token_env` | string | `unset` | n/a | Names the environment variable holding a bearer token for the server. | `config_types.go:77` |
| `servers[].tool_allowlist` | []string | `[]` | n/a | Restricts which of the server's tools are exposed to the agent. Empty exposes all of them. | `config_types.go:80` |
| `servers[].connect_timeout_seconds` | int | `0` | n/a | Bounds how long an sse server may take to accept the connection, finish TLS and send the response headers, for the event stream and for each post. 0 = DefaultMCPConnectTimeoutSeconds. The event stream itself stays open without a limit. | `config_types.go:85` |
| `servers[].parallel_tool_calls` | bool | `false` | n/a | Lets the agent run this server's tools concurrently within one model response. Off by default; set it only for a server that tolerates concurrent calls. | `config_types.go:88` |
| `servers[].trusted` | bool | `false` | n/a | Opts this server into honoring MCP tool annotations (readOnlyHint / destructiveHint) when assigning default tool risk. Off by default: untrusted servers stay at RiskCaution. | `config_types.go:91` |
| `servers[].oauth` | bool | `false` | n/a | Marks a server authorized via the turnkey OAuth flow (`mcp auth <name>`): the access/refresh token lives in the keystore (key "mcp_oauth_<name>"), and the runtime applies + auto-refreshes it on connect. OAuthClientID/OAuthTokenURL are the dynamically-registered client id and the token endpoint used to refresh; they are non-secret, so they persist in config while the token stays in the keystore. | `config_types.go:97` |
| `servers[].oauth_client_id` | string | `unset` | n/a | Dynamically-registered client id used to refresh the OAuth token. Non-secret, so it persists in config while the token stays in the keystore (with oauth). | `config_types.go:99` |
| `servers[].oauth_token_url` | string | `unset` | n/a | Token endpoint used to refresh the OAuth token (with oauth). | `config_types.go:101` |

## `[matrix]`: MatrixChannelConfig (`config_subsystems.go:593`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `enabled` | bool | `false` | n/a | Turns the Matrix channel adapter on. | `config_subsystems.go:595` |
| `homeserver_url` | string | `unset` | n/a | Matrix homeserver the agent connects to. | `config_subsystems.go:597` |
| `access_token_env` | string | `unset` | n/a | Names the environment variable holding the access token, for deployments that inject it rather than storing it in config. | `config_subsystems.go:600` |
| `access_token` | string | `unset` | n/a | Matrix access token when supplied directly in config. Prefer access_token_env or the keystore over an in-config secret. | `config_subsystems.go:603` |
| `device_id` | string | `unset` | n/a | Identifies this client session to the homeserver; it scopes the E2EE device keys. | `config_subsystems.go:605` |
| `allowed_rooms` | []string | `[]` | n/a | Restricts which room ids may reach the agent. Empty allows none. | `config_subsystems.go:607` |
| `auto_join` | bool | `false` | n/a | Accepts room invitations automatically (subject to allowed_rooms). | `config_subsystems.go:609` |
| `sync_timeout_seconds` | int | `0` | n/a | Long-poll timeout for the Matrix sync loop. | `config_subsystems.go:611` |
| `e2ee_enabled` | bool | `false` | n/a | Turns on end-to-end encryption; requires a persistent device store. | `config_subsystems.go:613` |

## `[sandbox]`: SandboxCfg (`config_sandbox.go:15`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `enabled` | bool | `false` | n/a | OS-level process confinement. (gates applier) | `config_sandbox.go:17` |
| `max_memory_bytes` | int64 | `0` | n/a | Memory ceiling for confined children. (with `enabled`) | `config_sandbox.go:19` |
| `allowed_paths` | []string | `[]` | n/a | Extra writable roots under confinement. (with `enabled`) | `config_sandbox.go:21` |
| `confine_bash` | bool | `true` | n/a | Confines every agent bash command to its workspace, allowed paths and allowed_paths above, with a private TMPDIR; bash refuses when confinement is unavailable. Independent of `enabled`: bash text is model-written, so it is confined unless the operator opts out. (default true) | `config_sandbox.go:26` |
| `confine_scripts` | bool | `true` | n/a | Confines every plugin script: it may write only its plugin directory, a private TMPDIR, skills.workspace_dir and allowed_paths; a script refuses to run when confinement is unavailable. Independent of `enabled`: a plugin script is third-party code. (default true) | `config_sandbox.go:31` |
| `env_passthrough` | []string | `[]` | n/a | Names environment variables a bash, script or MCP child keeps beyond the allowlist (PATH, HOME, USER, LANG, TERM, SHELL, TMPDIR), for example GITHUB_TOKEN. A ROBOTICUS_ name never passes. Each passed name is logged; the value is not. (default empty) | `config_sandbox.go:35` |

## `[retention]`: RetentionConfig (`config_subsystems.go:376`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `financial_days` | int | `2555` | n/a | Bounds transactions, x402_payments, inference_costs, and service_requests (the sole record of payments RECEIVED for a service the agent sold). Default DefaultFinancialRetentionDays; shortening below FinancialRetentionAdvisoryFloorDays warns (accounting/tax records typically must survive years). | `config_subsystems.go:381` |
| `audit_days` | int | `730` | n/a | Bounds the authority/accountability trails: rbac_audit_events, policy_decisions, agency_decisions, approval_requests, consent_requests, and the app autonomy history, outcome and shadow tables (app_action_*). Default DefaultAuditRetentionDays. This is the Rule 14 record of what the agent did on its own authority, so shortening it below the advisory floor warns. | `config_subsystems.go:387` |
| `security_days` | int | `365` | n/a | Bounds abuse_events (security forensics). Default DefaultSecurityRetentionDays; a short window warns because it shrinks the window in which an incident can still be investigated. | `config_subsystems.go:391` |
| `scratchpad_archive_days` | int | `90` | n/a | Bounds how long expired task scratchpads are kept as forensic documents (scratchpad_archive). Default DefaultScratchpadArchiveRetentionDays. Shortening it shrinks the window in which a failed multi-stage run can still be root-caused from its own recorded state. | `config_subsystems.go:396` |

## `[sessions]`: SessionsConfig (`config_subsystems.go:405`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `retention_days` | int | `90` | n/a | How long a DORMANT conversation is kept before the reaper deletes it and its turns/messages/telemetry. It applies only after a session has already gone expired (7 dormant days), so an active conversation is never on this clock. 0 = DefaultSessionRetentionDays; any value is floored at SessionRetentionMinDays so a misconfigured value cannot wipe conversation history. | `config_subsystems.go:411` |
| `history_rehydration_messages` | int | `0` | n/a | Bounds how many recent persisted session messages are reloaded when rebuilding conversation context. 0 = auto (DefaultSessionHistoryRehydrationMessages). | `config_subsystems.go:414` |
| `sibling_awareness_window_minutes` | int | `0` | n/a | Bounds how many minutes back a session looks for concurrent or recently completed sibling sessions of the same operator to surface in the dynamic grounding tail (0 = auto, DefaultSessionSiblingAwarenessWindowMinutes; negative disables). | `config_subsystems.go:418` |

## `[classifier]`: ClassifierConfig (`config_subsystems.go:567`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `enabled` | bool | `false` | n/a | Turns on the intent classifier that routes a turn before the model runs. | `config_subsystems.go:569` |

## `[planner]`: PlannerConfig (`config_subsystems.go:573`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `enabled` | bool | `false` | n/a | Turns on the multi-step planner. | `config_subsystems.go:575` |

## `[themes]`: ThemesConfig (`config_subsystems.go:579`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `catalog_url` | string | `"https://kopos.ai/registry/themes.json"` | n/a | Where the UI theme catalog is fetched from. | `config_subsystems.go:581` |

## `[dkim]`: DKIMConfig (`config_dkim.go:20`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `enabled` | bool | `false` | n/a | Turns on local DKIM verification of each inbound email's DKIM-Signature headers, the second of the two sender checks. The first and primary check is the provider's Authentication-Results header, read only when channels.email.authserv_id is set. When this is off, local verification reports no result, so no sender is authenticated and inbound email stays capped at Peer authority. The check looks up public keys in DNS. | `config_dkim.go:26` |
| `require_valid` | bool | `false` | n/a | Stored but INERT: nothing reads it. Mail that fails sender authentication is not rejected; it is delivered with its authority capped at Peer. | `config_dkim.go:29` |

## `[cors]`: CORSConfig (`config_subsystems.go:585`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `allowed_origins` | []string | `[]` | n/a | Lists the origins permitted to call the HTTP API from a browser. Empty allows none. | `config_subsystems.go:587` |
| `max_age_seconds` | int | `3600` | n/a | How long a browser may cache the CORS preflight response. | `config_subsystems.go:589` |

## `[heartbeat]`: HeartbeatConfig (`config_subsystems.go:163`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `interval_seconds` | int | `60` | n/a | Base heartbeat interval. | `config_subsystems.go:165` |
| `treasury_interval_seconds` | int | `300` | n/a | Treasury loop cadence. | `config_subsystems.go:167` |
| `memory_interval_seconds` | int | `60` | n/a | Memory loop cadence. | `config_subsystems.go:169` |
| `maintenance_interval_seconds` | int | `60` | n/a | Maintenance loop cadence. | `config_subsystems.go:171` |
| `mechanic_report_interval_minutes` | int | `60` | n/a | Cadence for heavy propose-only mechanic report sweeps inside the maintenance loop (0 = run on every maintenance tick; default 60 minutes). | `config_subsystems.go:174` |

## `[scheduler]`: SchedulerConfig (`config_types.go:111`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `max_execution_turns` | int | `8` | n/a | Caps ReAct iterations per scheduled cron run. 0 = auto (DefaultSchedulerMaxExecutionTurns); negative uses agent.autonomy_max_react_turns. | `config_types.go:114` |
| `no_reasoning` | bool | `true` | n/a | Disables the thinking phase on scheduled cron turns to avoid multi-thousand-token reasoning overhead on routine checks. | `config_types.go:117` |

## `[circuit_breaker]`: CircuitBreakerConfig (`config_types.go:398`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `threshold` | int | `3` | n/a | How many consecutive provider failures trip the breaker open. | `config_types.go:400` |
| `window_seconds` | int | `60` | n/a | Rolling window over which failures are counted toward the threshold. | `config_types.go:402` |

## `[a2a]`: A2AConfig (`config_types.go:425`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `enabled` | bool | `true` | n/a | Agent-to-agent protocol. | `config_types.go:427` |
| `max_message_size` | int | `65536` | n/a | Max A2A message bytes. | `config_types.go:429` |
| `rate_limit_per_peer` | int | `10` | n/a | Per-peer rate limit. | `config_types.go:431` |
| `session_timeout_seconds` | int | `3600` | n/a | A2A session timeout. | `config_types.go:433` |
| `nonce_ttl_seconds` | int | `7200` | n/a | Nonce TTL. | `config_types.go:435` |
| `request_timeout_seconds` | int | `30` | n/a | Default HTTP timeout for outbound A2A peer requests. | `config_types.go:437` |
| `max_artifact_bytes` | int | `10485760` | n/a | Bounds the maximum artifact payload accepted over A2A (default 10 MiB). | `config_types.go:439` |
| `delegate_poll_interval_ms` | int | `1500` | n/a | Polling interval when waiting on an async peer delegation. | `config_types.go:441` |
| `delegate_max_wait_seconds` | int | `300` | n/a | Caps how long delegate_to_peer waits when wait=true. | `config_types.go:443` |
| `peers[].name` | string | `unset` | n/a | Unique handle for this peer (e.g. "arrakis", "mac"). | `config_types.go:408` |
| `peers[].url` | string | `unset` | n/a | Peer's base HTTP(S) URL (e.g. "http://100.101.202.3:18790"). | `config_types.go:410` |
| `peers[].token` | string | `unset` | n/a | Shared bearer secret for authenticating with this peer (supports "env:VAR"). | `config_types.go:412` |
| `peers[].capabilities` | []string | `[]` | n/a | Restricts which teaming capabilities this peer may invoke ("status", "delegate", "memory_query", "memory_share", "artifact_transfer"). Empty defaults to all five capabilities. | `config_types.go:416` |
| `peers[].authority_ceiling` | string | `unset` | n/a | Caps the authority level granted to incoming requests from this peer ("peer" default, or "operator" for trusted operator-owned hosts). | `config_types.go:419` |
| `peers[].timeout_seconds` | int | `0` | n/a | Overrides a2a.request_timeout_seconds for calls to this peer (0 = default). | `config_types.go:421` |

## `[context]`: ContextConfig (`config_subsystems.go:332`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `max_tokens` | int | `128000` | n/a | Context-window token ceiling. | `config_subsystems.go:334` |
| `checkpoint_enabled` | bool | `false` | n/a | Enables context checkpoints. (gates interval) | `config_subsystems.go:336` |
| `checkpoint_interval_turns` | int | `10` | n/a | Turns between checkpoints. (with `enabled`) | `config_subsystems.go:338` |

## `[browser]`: BrowserConfig (`config_subsystems.go:213`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `enabled` | bool | `false` | n/a | Opts the instance into the managed browser runtime: the native web-actuation tools (browser_navigate/read_page/screenshot/click/type/evaluate) and the /api/browser/* mutating routes light up only when this is true. Default false — the runtime attaches to an operator-launched Chrome over CDP, so it is opt-in rather than started on every daemon. | `config_subsystems.go:219` |
| `mode` | string | `unset` | n/a | CODE-ENFORCED web-actuation posture: "shadow" (plan-only: read/observe run, all actuation is refused and staged — the DEFAULT), "assisted" (actuate, but the irreversible action is gated for approval), or "autonomous" (actuate freely, still subject to [approvals]). Empty or unknown FAIL-CLOSES to shadow — an unconfigured instance never auto-actuates. | `config_subsystems.go:224` |
| `cdp_port` | int | `9222` | n/a | Chrome DevTools Protocol port. (with `enabled`) | `config_subsystems.go:226` |
| `timeout_seconds` | int | `30` | n/a | Browser op timeout. (with `enabled`) | `config_subsystems.go:228` |
| `profile_dir` | string | `unset` | n/a | Chrome profile dir. (with `enabled`) | `config_subsystems.go:230` |
| `executable_path` | string | `unset` | n/a | Chrome executable. (with `enabled`) | `config_subsystems.go:232` |
| `backend` | string | `"native_cdp"` | n/a | Browser backend. (with `enabled`) | `config_subsystems.go:234` |
| `carbonyl_path` | string | `unset` | n/a | Carbonyl binary path. (with `backend=carbonyl`) | `config_subsystems.go:236` |
| `carbonyl_args` | string | `unset` | n/a | Carbonyl args. (with `carbonyl`) | `config_subsystems.go:238` |
| `headless` | bool | `true` | n/a | Headless mode. (with `enabled`) | `config_subsystems.go:240` |
| `require_observed_navigation` | bool | `true` | n/a | Read-first navigation contract (default true): browser_navigate refuses a URL the agent has not observed on a page it read — permitting a site's first entry and any link it can see, but rejecting a fabricated deep URL — so a model that ignores the read-first shaping cannot guess its way around the page. Set false to allow free-form navigation. | `config_subsystems.go:245` |
| `receipt_retention_max_count` | int | `0` | n/a | Bounds how many actuation-receipt screenshots (<workspace>/receipts) are kept; the oldest beyond it are pruned. A receipt is the durable proof of an autonomous real-world action, so the retention window IS the audit-evidence window — do not leave it an undocumented ~4-day default an operator never chose. 0 uses DefaultReceiptRetentionMaxCount; a negative value disables pruning (keep everything — the operator owns their disk). | `config_subsystems.go:251` |

## `[daemon]`: DaemonConfig (`config_subsystems.go:326`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `pid_file` | string | `unset` | n/a | Where the daemon writes its process id (tilde-expanded). | `config_subsystems.go:328` |

## `[update]`: UpdateConfig (`config_subsystems.go:308`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `enabled` | bool | `true` | n/a | Turns on automatic update checks. | `config_subsystems.go:310` |
| `registries` | []string | `[]` | n/a | catalog sources; default: ["https://kopos.ai/registry"] | `config_subsystems.go:311` |

## `[tier_adapt]`: TierAdaptConfig (`config_subsystems.go:291`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `enabled` | bool | `false` | n/a | Adaptive model tiering. | `config_subsystems.go:293` |

## `[personality]`: PersonalityConfig (`config_subsystems.go:281`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `os_path` | string | `unset` | n/a | Agent's base personality file (tilde-expanded). | `config_subsystems.go:283` |
| `firmware_path` | string | `unset` | n/a | Operator-authored behavioural rules file layered over the base personality (tilde-expanded). | `config_subsystems.go:285` |
| `operator_path` | string | `unset` | n/a | Operator-profile file describing who the agent works for (tilde-expanded). | `config_subsystems.go:287` |

## `[digest]`: DigestConfig (`config_subsystems.go:123`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `enabled` | bool | `true` | n/a | Turns on conversation digests. | `config_subsystems.go:125` |
| `max_tokens` | int | `512` | n/a | Caps the size of a generated digest (with enabled). | `config_subsystems.go:127` |
| `decay_half_life_days` | float64 | `7` | n/a | Half-life used to age older material out of a digest's weighting (with enabled). | `config_subsystems.go:129` |

## `[compaction]`: CompactionConfig (`config_subsystems.go:141`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `use_digest` | bool | `true` | n/a | Compacts history into a rolling digest instead of dropping oldest turns. | `config_subsystems.go:143` |
| `summary_enabled` | bool | `false` | n/a | Enables the optional cheap-model chaff and structured summary pass during compaction (default off). | `config_subsystems.go:145` |
| `summary_model` | string | `unset` | n/a | Overrides the model used for compaction summaries when summary_enabled is true; empty falls back to the main route. | `config_subsystems.go:147` |
| `keep_recent_messages` | int | `0` | n/a | Number of most-recent session messages kept verbatim outside the compaction window (0 = auto, DefaultCompactionKeepRecentMessages). | `config_subsystems.go:149` |
| `budget_tokens` | int | `0` | n/a | Advisory token budget for compaction chaff compression (0 = auto, DefaultCompactionBudgetTokens). | `config_subsystems.go:151` |
| `max_previous_digest_runes` | int | `0` | n/a | Caps the carried prior digest summary length in runes during deterministic compaction (0 = auto, DefaultCompactionMaxPreviousDigestRunes). | `config_subsystems.go:153` |
| `user_verbatim_max_runes` | int | `0` | n/a | Keeps older user messages up to this rune length 100% verbatim; longer older user messages apply the constraint/entity spine (0 = auto, DefaultCompactionUserVerbatimMaxRunes; negative disables long-user compaction). | `config_subsystems.go:155` |
| `deduplicate_assistant_echoes` | *bool | `unset` | n/a | Drops older assistant sentences whose load-bearing facts are already covered by a newer message in the same digest (nil = auto, true). | `config_subsystems.go:157` |

## `[learning]`: LearningConfig (`config_subsystems.go:113`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `enabled` | bool | `true` | n/a | Pattern learning. | `config_subsystems.go:115` |
| `stale_procedural_days` | int | `30` | n/a | Stale-procedural age. | `config_subsystems.go:117` |
| `dead_skill_priority_threshold` | int | `0` | n/a | Priority below which a skill is dead. | `config_subsystems.go:119` |

## `[multimodal]`: MultimodalConfig (`config_subsystems.go:48`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `vision_enabled` | bool | `false` | n/a | Enables vision input. | `config_subsystems.go:50` |
| `max_image_size_bytes` | int64 | `10485760` | n/a | Max image size. | `config_subsystems.go:52` |
| `max_audio_size_bytes` | int64 | `26214400` | n/a | Max audio size. | `config_subsystems.go:54` |
| `max_video_size_bytes` | int64 | `52428800` | n/a | Max video size. | `config_subsystems.go:56` |
| `max_document_size_bytes` | int64 | `52428800` | n/a | Max document size. | `config_subsystems.go:58` |
| `vision_model` | string | `unset` | n/a | Vision model. (with `vision`) | `config_subsystems.go:60` |
| `auto_describe_images` | bool | `false` | n/a | Auto-describe images. (with `vision`) | `config_subsystems.go:62` |

## `[voice]`: VoiceRuntimeConfig (`config_channels.go:366`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `enabled` | bool | `false` | n/a | Enables runtime voice I/O. | `config_channels.go:368` |
| `stt_backend` | string | `"openai"` | n/a | STT backend. | `config_channels.go:370` |
| `tts_backend` | string | `"openai"` | n/a | TTS backend. | `config_channels.go:372` |
| `stt_model` | string | `"whisper-large-v3"` | n/a | STT model. | `config_channels.go:374` |
| `stt_locale` | string | `"en-US"` | n/a | BCP-47 recognizer locale (e.g. en-US, fr-FR) handed to the macOS on-device Speech helper's --locale flag. Only the macos_speech backend reads it; other backends ignore it. Empty means en-US. | `config_channels.go:376` |
| `tts_model` | string | `"tts-1"` | n/a | TTS model. | `config_channels.go:378` |
| `tts_voice` | string | `"alloy"` | n/a | TTS voice. | `config_channels.go:380` |
| `tts_path` | string | `unset` | n/a | Local TTS binary path. | `config_channels.go:382` |
| `api_base_url` | string | `"https://api.openai.com/v1"` | n/a | Voice API base URL. | `config_channels.go:384` |
| `whisper_path` | string | `unset` | n/a | Whisper.cpp binary. | `config_channels.go:386` |
| `whisper_model_path` | string | `unset` | n/a | Whisper model file. | `config_channels.go:388` |
| `whisper_sidecar_enable` | bool | `false` | n/a | Turns on the roboticus-managed whisper.cpp sidecar transcriber, provisioned from the pinned spec in the whisper_sidecar_* fields below. This is a separate seam from WhisperPath/WhisperModelPath, which point at an operator-supplied binary and model instead. When on, the sidecar IS the transcriber and takes precedence over stt_backend; the daemon provisions the pinned model, runs whisper-server on its own loopback port, and attests both that model name and the SHA256 it MEASURED off the provisioned file. The transcriber refuses to send audio to an endpoint that attests no artifact or a different one, so a listener that is not serving the pinned model receives nothing. | `config_channels.go:398` |
| `whisper_sidecar_repo` | string | `unset` | n/a | HuggingFace repo id the pinned whisper sidecar model is fetched from, e.g. "ggerganov/whisper.cpp" (with whisper_sidecar_enable). | `config_channels.go:401` |
| `whisper_sidecar_revision` | string | `unset` | n/a | Immutable HuggingFace commit SHA (not a branch name) the pinned whisper sidecar model is resolved at. Required unless whisper_sidecar_url is set instead. | `config_channels.go:405` |
| `whisper_sidecar_file` | string | `unset` | n/a | File name within the repo for the pinned whisper sidecar model. | `config_channels.go:408` |
| `whisper_sidecar_sha256` | string | `unset` | n/a | Lowercase hex SHA256 of the pinned whisper sidecar model file's content, verified before the sidecar is allowed to serve it. | `config_channels.go:411` |
| `whisper_sidecar_url` | string | `unset` | n/a | Exact download URL for the pinned whisper sidecar model, overriding the HuggingFace-derived resolve URL; an alternative to whisper_sidecar_revision for sources addressed by a self-contained URL. The sha256 pin still governs tamper-evidence either way. | `config_channels.go:416` |
| `whisper_sidecar_model_name` | string | `unset` | n/a | Exact model identifier the whisper sidecar names in every transcript it produces, for forensic traceability. | `config_channels.go:419` |
| `whisper_sidecar_extra_args` | []string | `[]` | n/a | Appends additional raw CLI arguments to the bundled whisper-server invocation after Roboticus's derived flags (for example ["--threads", "4"] or ["--language", "en"]). Empty by default. | `config_channels.go:423` |
| `ffmpeg_path` | string | `unset` | n/a | Ffmpeg binary. | `config_channels.go:425` |
| `stream_sentences` | bool | `false` | n/a | Enables sentence-by-sentence streaming TTS with 1-ahead prefetch. | `config_channels.go:427` |
| `stream_min_chars` | int | `0` | n/a | Sets the minimum rune length per streamed TTS sentence chunk (0 = DefaultVoiceStreamMinChars). | `config_channels.go:429` |
| `speech_style` | string | `unset` | n/a | Sets optional spoken cadence on voice/listen turns ("" = normal, "concise", "staccato"). | `config_channels.go:431` |
| `input_device_id` | string | `unset` | n/a | Input device. | `config_channels.go:433` |
| `output_device_id` | string | `unset` | n/a | Output device. | `config_channels.go:435` |
| `sample_rate` | int | `16000` | n/a | Sample rate. | `config_channels.go:437` |
| `min_confidence` | float64 | `0` | n/a | Min STT confidence. | `config_channels.go:439` |

## `[listen]`: ListenConfig (`config_channels.go:28`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `enabled` | bool | `false` | n/a | Starts the listen session when the daemon boots. | `config_channels.go:30` |
| `device_id` | string | `unset` | n/a | Selects the capture input device. Empty auto-selects the capture provider's own default input, which is the turnkey behavior. | `config_channels.go:33` |
| `wake_phrase` | string | `unset` | n/a | Literal phrase that triggers a turn. Empty uses the shipped default (DefaultListenWakePhrase). | `config_channels.go:36` |
| `wake_aliases` | []string | `[]` | n/a | Lists extra literal spellings/phrases that also trigger the wake word (for example, ["dunkin"] for Whisper transcription drift on "Duncan"). | `config_channels.go:39` |
| `always_respond` | bool | `false` | n/a | Disables the wake-phrase gate so any spoken utterance dispatches directly without saying the wake phrase first (free-conversation mode). | `config_channels.go:42` |
| `sample_rate` | int | `0` | n/a | Capture sample rate in Hz. 0 uses DefaultListenSampleRate. | `config_channels.go:44` |
| `channels` | int | `0` | n/a | Capture channel count. 0 uses DefaultListenChannels (mono). | `config_channels.go:46` |
| `energy_floor` | int | `0` | n/a | VAD root-mean-square amplitude a frame must reach to be voiced. 0 uses DefaultListenEnergyFloor. | `config_channels.go:49` |
| `min_zero_crossings` | int | `0` | n/a | VAD minimum sign changes a frame must contain to be voiced, rejecting high-energy non-speech. 0 uses DefaultListenMinZeroCrossings. | `config_channels.go:52` |
| `hangover_frames` | int | `0` | n/a | How many silent frames are tolerated inside a speech run before the segment closes, so a brief pause does not split an utterance. 0 uses DefaultListenHangoverFrames. | `config_channels.go:56` |
| `retry_backoff_seconds` | int | `0` | n/a | Idle wait between capture retries (0 = default). | `config_channels.go:58` |
| `max_segment_seconds` | int | `0` | n/a | Caps one voiced run length (0 = default). | `config_channels.go:60` |
| `handle_timeout_seconds` | int | `0` | n/a | Bounds one segment's transcribe-plus-dispatch so a hung transcriber or a stalled pipeline run cannot block the capture loop forever. 0 uses DefaultListenHandleTimeoutSeconds. | `config_channels.go:64` |
| `stt_backend` | string | `unset` | n/a | Selects the local/cloud speech-to-text engine (empty = "local"). | `config_channels.go:66` |
| `adaptive_turn_end` | bool | `false` | n/a | Extends VAD hangover on incomplete mid-clause pauses. | `config_channels.go:68` |
| `mid_clause_hangover_multiplier` | float64 | `0` | n/a | Scales HangoverFrames when AdaptiveTurnEnd sees an incomplete clause. | `config_channels.go:70` |
| `authority` | string | `unset` | n/a | Sets default microphone turn authority ("external", "peer", or "operator"). | `config_channels.go:72` |
| `speaker.enabled` | bool | `false` | n/a | Turns on local voiceprint verification per wake-hit utterance. | `config_authority_validation.go:82` |
| `speaker.unknown_authority` | string | `unset` | n/a | Sets the authority for unrecognized speakers: "drop" (ignore), "external" (default, chat-only with tools omitted), "peer", or "operator". | `config_authority_validation.go:85` |
| `speaker.known_authority` | string | `unset` | n/a | Sets the default authority for matched/enrolled speakers: "operator" (default), "peer", or "external". Individual voiceprints may override this. | `config_authority_validation.go:88` |
| `speaker.min_similarity` | float64 | `0` | n/a | Cosine similarity threshold in (0, 1] required to match an enrolled speaker voiceprint (0 uses DefaultListenSpeakerMinSimilarity = 0.72). | `config_authority_validation.go:91` |
| `speaker.embedder_bin` | string | `unset` | n/a | Optional path to the local sherpa-onnx speaker embedding binary. | `config_authority_validation.go:93` |
| `speaker.embedder_model` | string | `unset` | n/a | Optional path to the local ONNX speaker embedding model. | `config_authority_validation.go:95` |
| `omni.enabled` | bool | `false` | n/a | Routes live listen/vision turns through the duplex omni sidecar. | `config_authority_validation.go:139` |
| `omni.server_url` | string | `unset` | n/a | Base HTTP URL of llama-omni-server (default http://127.0.0.1:19095). | `config_authority_validation.go:141` |
| `omni.auto_start` | bool | `false` | n/a | Launches and supervises llama-omni-server when Enabled is true. | `config_authority_validation.go:143` |
| `omni.binary_path` | string | `unset` | n/a | Path to the llama-omni-server executable. | `config_authority_validation.go:145` |
| `omni.model_path` | string | `unset` | n/a | Path to the MiniCPM-o GGUF (or LES 2.0 LCO-*.gguf) model file. | `config_authority_validation.go:147` |
| `omni.context_size` | int | `0` | n/a | Sets -c for llama-omni-server (0 = default 16384). | `config_authority_validation.go:149` |
| `omni.gpu_layers` | int | `0` | n/a | Sets -ngl for llama-omni-server (0 = default 99). | `config_authority_validation.go:151` |
| `omni.tts_gpu_layers` | int | `0` | n/a | Sets tts_gpu_layers passed to /v1/stream/omni_init (0 = default 100). | `config_authority_validation.go:153` |
| `omni.use_tts` | *bool | `unset` | n/a | Enables native omni speech synthesis (nil = true). | `config_authority_validation.go:155` |
| `omni.duplex_mode` | *bool | `unset` | n/a | Enables native full-duplex time-division multiplexing (nil = true). | `config_authority_validation.go:157` |
| `omni.vision_backend` | string | `unset` | n/a | Selects "metal" (default) or "coreml". | `config_authority_validation.go:159` |
| `omni.token2wav_device` | string | `unset` | n/a | Selects the vocoder device (default "gpu:0"). | `config_authority_validation.go:161` |
| `omni.extra_args` | []string | `[]` | n/a | Appends operator-supplied flags to llama-omni-server without code changes. | `config_authority_validation.go:163` |
| `omni.request_timeout_seconds` | int | `0` | n/a | Bounds HTTP calls to llama-omni-server (0 = default 60). | `config_authority_validation.go:165` |
| `no_reasoning` | *bool | `unset` | n/a | Disables hidden thinking on local hybrid-reasoning models for listen turns (default true). | `config_channels.go:78` |
| `eye_theme` | string | `unset` | n/a | Selects the Eyes visual theme ("auto", "serious", "robotic", or "friendly"). | `config_channels.go:80` |

## `[camera]`: CameraConfig (`config_subsystems.go:68`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `enabled` | bool | `false` | n/a | Enables runtime camera capture. | `config_subsystems.go:70` |
| `default_provider` | string | `"runtime"` | n/a | Capture provider. | `config_subsystems.go:72` |
| `default_device_id` | string | `unset` | n/a | Default camera device. | `config_subsystems.go:74` |
| `require_consent` | bool | `true` | n/a | Requires consent per capture. | `config_subsystems.go:76` |
| `max_capture_bytes` | int64 | `10485760` | n/a | Max capture size. | `config_subsystems.go:78` |
| `default_retention` | string | `"ephemeral"` | n/a | Frame retention policy. | `config_subsystems.go:80` |
| `ffmpeg_path` | string | `unset` | n/a | Ffmpeg binary. (empty resolves from PATH) | `config_subsystems.go:82` |
| `watch_interval_seconds` | int | `0` | n/a | Sets the polling interval for consent-gated visual watches (0 = DefaultCameraWatchIntervalSeconds). | `config_subsystems.go:84` |
| `watch_max_duration_minutes` | int | `0` | n/a | Caps how long a visual watch may run before auto-stopping (0 = DefaultCameraWatchMaxDurationMinutes). | `config_subsystems.go:86` |

## `[knowledge]`: KnowledgeConfig (`config_subsystems.go:178`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `sources_dir` | string | `unset` | n/a | Directory holding knowledge sources (tilde-expanded). | `config_subsystems.go:180` |
| `enabled` | bool | `false` | n/a | Turns on the knowledge-source ingestion subsystem. | `config_subsystems.go:182` |
| `sources[].name` | string | `unset` | n/a | Identifies this knowledge source. | `config_subsystems.go:189` |
| `sources[].source_type` | string | `unset` | n/a | "file", "url", "directory" | `config_subsystems.go:190` |
| `sources[].path` | string | `unset` | n/a | Local filesystem path to ingest. Mutually exclusive with url. | `config_subsystems.go:192` |
| `sources[].url` | string | `unset` | n/a | Remote source to ingest. Mutually exclusive with path. | `config_subsystems.go:194` |
| `sources[].max_chunks` | int | `0` | n/a | Caps how many chunks this source contributes to the index. | `config_subsystems.go:196` |

## `[workspace]`: WorkspaceCfg (`config_subsystems.go:200`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|

## `[devices]`: DeviceConfig (`config_subsystems.go:342`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|

## `[discovery]`: DiscoveryConfig (`config_subsystems.go:345`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|

## `[obsidian]`: ObsidianConfig (`config_subsystems.go:203`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `vault_path` | string | `unset` | n/a | Obsidian vault (tilde-expanded; auto-detected from workspace when enabled + empty). (auto-adds to `security.allowed_paths`) | `config_subsystems.go:205` |
| `enabled` | bool | `false` | n/a | Enables Obsidian integration. (triggers auto-detect) | `config_subsystems.go:207` |
| `auto_detect_paths` | []string | `[]` | n/a | Extra vault-detection candidates. (with `enabled`) | `config_subsystems.go:209` |

## `[backups]`: BackupsConfig (`config_subsystems.go:348`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `enabled` | bool | `true` | n/a | Enables backups. | `config_subsystems.go:350` |
| `retention_days` | int | `30` | n/a | Backup retention. | `config_subsystems.go:352` |
| `max_count` | int | `24` | n/a | Max backups kept. | `config_subsystems.go:354` |
| `directory` | string | `unset` | n/a | Backup directory. | `config_subsystems.go:356` |
| `database_snapshot_interval_minutes` | int | `360` | n/a | DB snapshot cadence. | `config_subsystems.go:358` |
| `integrity_check_interval_minutes` | int | `60` | n/a | Integrity-check cadence. | `config_subsystems.go:360` |

## `[mechanic]`: MechanicConfig (`config_subsystems.go:422`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `quarantine_retention_days` | int | `30` | n/a | Quarantine retention before reclaim. | `config_subsystems.go:424` |
| `disk_db_snapshot_retention_count` | int | `0` | n/a | How many verified DB snapshots the disk domain keeps. 0 uses the code default. | `config_subsystems.go:433` |
| `disk_corrupt_forensic_retention_count` | int | `0` | n/a | Corruption-forensic set keep count. | `config_subsystems.go:435` |
| `disk_recovery_retention_count` | int | `0` | n/a | Recovery-snapshot dir keep count. | `config_subsystems.go:437` |
| `disk_adhoc_backup_retention_count` | int | `0` | n/a | Ad-hoc/hand-named backup keep count. | `config_subsystems.go:439` |
| `disk_reclaim_model_weights` | bool | `false` | n/a | Grants the disk domain authority to delete orphaned model weights (GGUF) during a WHOLESALE `mechanic repair`. Off by default, and deliberately so: a weight is multiple gigabytes, recovering one means re-downloading it rather than undoing anything, and deciding to remove a model is the operator's call rather than routine hygiene. With this off the weights are still REPORTED as reclaimable and can still be removed by selecting them explicitly, so the space stays visible and the operator keeps the choice. | `config_subsystems.go:446` |
| `disk_capture_stray_max_age_hours` | int | `0` | n/a | How old a media-capture scratch directory in the system temp area must be before it is treated as stranded and reclaimable. 0 uses the code default. | `config_subsystems.go:450` |
| `disk_orphan_profile_min_idle_hours` | int | `0` | n/a | How long a managed browser profile must have gone untouched before it can be proposed for reclaim as orphaned. 0 uses the code default. | `config_subsystems.go:453` |

## `[context_budget]`: ContextBudgetConfig (`config_subsystems.go:512`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `l0` | int | `8000` | n/a | L0 tier token budget. | `config_subsystems.go:514` |
| `l1` | int | `8000` | n/a | L1 tier token budget. | `config_subsystems.go:516` |
| `l2` | int | `16000` | n/a | L2 tier token budget. | `config_subsystems.go:518` |
| `l3` | int | `32000` | n/a | L3 tier token budget. | `config_subsystems.go:520` |
| `channel_minimum` | string | `"L1"` | L0 \| L1 \| L2 \| L3 | Minimum tier for channels. | `config_subsystems.go:522` |
| `soul_max_context_pct` | float64 | `0.4` | n/a | Max fraction of context for soul/system prompt. | `config_subsystems.go:524` |
| `slow_route_budget` | int | `0` | n/a | Caps the TOTAL context budget on a slow local route (the bundled chat host and other local providers), where uncached prefill dominates latency: a generous ceiling that only bites when history is long, trimming deep history on high-tier turns while leaving normal short conversations untouched. The system prompt (soul cap) and memory are protected; history — selected last — absorbs the cut. 0 = the code default (DefaultSlowRouteContextBudget); set higher to trim less (more history) or lower to trim more (faster, less continuity). | `config_subsystems.go:532` |

## `[budget]`: BudgetConfig (`config_types.go:304`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `background_share` | float64 | `0` | n/a | Fraction (0..1) of daily_inference_budget that cron and subagent background work may consume. 0 disables the background split (uses full ceiling). | `config_types.go:307` |
| `warn_at` | float64 | `0` | n/a | Fraction (0..1) of daily_inference_budget at which one operator warning is emitted per calendar day. 0 disables the warning threshold. | `config_types.go:310` |

## `[tool_search]`: ToolSearchConfig (`config_types.go:12`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `top_k` | int | `3` | n/a | Maximum number of tools kept after ranking, regardless of token budget. Rust default: 15. Zero falls back to the default. | `config_types.go:15` |
| `token_budget` | int | `4000` | n/a | Cumulative token cap for the selected tool set. Rust default: 4000. Zero falls back to the default. | `config_types.go:19` |
| `always_include` | []string | `["request_tools", "recall_memory", "get_tool_list", "search_capabilities"]` | n/a | Names tools pinned into the selected set regardless of score. Rust pins a 12-item operational-tools list at runtime (see the Rust implementation). Go pins only names that exist in Go's registry — pinning a name that isn't registered is a silent no-op and hides the intent. Go's default list is the functional analogue: memory recall primitives plus operational introspection tools. Names beyond Rust's list that exist in Go (e.g. get_subagent_status) are included because they serve the same purpose Rust's pinned tools serve — keeping memory + subagent/skill reach reachable at every turn regardless of the query. Empty list disables pinning entirely; the default list is applied when this field is unset. | `config_types.go:35` |
| `catalog_desc_max_runes` | int | `0` | n/a | Bounds each unselected tool's description in the prompt's Tool catalog section (0 = auto DefaultToolCatalogDescMaxRunes; negative disables truncation). Compact 1-line entries cut ~2.4K-3.2K tokens per cold prompt while keeping every tool discoverable via request_tools. | `config_types.go:41` |

## `[web_tools]`: WebToolsConfig (`config_subsystems.go:263`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `web_search_enabled` | bool | `false` | n/a | Enables `web_search` tool. (requires `web_search_url`) | `config_subsystems.go:265` |
| `web_search_url` | string | `unset` | n/a | Search gateway. (with enabled) | `config_subsystems.go:267` |
| `web_search_api_key` | string | `unset` | n/a | Search API key. (with url) | `config_subsystems.go:269` |
| `http_fetch_enabled` | bool | `false` | n/a | Enables `http_fetch` tool. | `config_subsystems.go:271` |
| `ghola_enabled` | bool | `false` | n/a | Enables ghola tool. (with ghola_path) | `config_subsystems.go:273` |
| `ghola_path` | string | `unset` | n/a | Ghola binary. (with `ghola_enabled`) | `config_subsystems.go:275` |
| `max_fetch_download_bytes` | int | `0` | n/a | Bounds bytes downloaded by http_fetch. 0 = auto (DefaultWebMaxFetchDownloadBytes). | `config_subsystems.go:277` |

## `[subagents]`: SubagentsConfig (`config.go:111`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `max_concurrency` | int | `3` | n/a | Caps concurrent child subagent loops in parallel workflows (default 3). | `config.go:113` |
| `max_iterations` | int | `8` | n/a | Caps ReAct think turns per child subagent run before returning truncated (default 8). | `config.go:115` |
| `timeout_seconds` | int | `120` | n/a | Bounds wall-clock duration for a single child subagent run (default 120). | `config.go:117` |
| `max_depth` | int | `1` | n/a | Caps subagent delegation nesting depth (default 1, hard-capped at 1). | `config.go:119` |

## `disabled_bundled_providers` (`config.go:100`)

- Type: `[]string`; Default: `[]`. 

