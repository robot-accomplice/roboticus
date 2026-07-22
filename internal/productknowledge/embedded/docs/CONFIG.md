# Roboticus Configuration Reference

GENERATED from the Go config structs in `internal/core` by `cmd/gen-config-doc` (`just gen-config-doc`). Do not edit by hand — edit the field doc-comments and regenerate. Enumeration is structural: every `core.Config` field appears here, including the element types of map, slice, and pointer-of-struct fields. (Once this doc is cut over to generated output, a byte-diff drift test fails the build on any un-regenerated change.)

The TOML path is each field's `toml:` tag; nested structs flatten with dotted keys, dynamic map entries show as `<name>` and slice entries as `[]`. Sections appear in top-level `Config` struct order. Defaults are from `DefaultConfig()`; permitted values come from the config enum registry; the Source column anchors each field to its declaration.

---

## `[agent]` — AgentConfig (`config_types.go:119`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `name` | string | `"roboticus"` | — | Agent display name. Required (validateAgent). | `config_types.go:121` |
| `id` | string | `"roboticus-default"` | — | Agent identity id. Required (validateAgent). | `config_types.go:123` |
| `workspace` | string | `"<dataDir>/workspace"` | — | Agent workspace root (tilde-expanded on load). | `config_types.go:125` |
| `autonomy_max_react_turns` | int | `10` | — | Max ReAct turns per autonomous run. Must be > 0. | `config_types.go:127` |
| `autonomy_max_turn_duration_seconds` | int | `90` | — | Per-turn wall-clock ceiling in seconds. Must be > 0. | `config_types.go:129` |
| `log_level` | string | `"info"` | — | Zerolog level (trace/debug/info/warn/error/fatal via ParseLogLevel; unknown -> info). | `config_types.go:131` |
| `log_format` | string | `"console"` | — | Log output format: console (default, human-readable) \| json (structured, for log aggregation). | `config_types.go:133` |
| `delegation_enabled` | bool | `true` | — | Enables subagent delegation; gates the delegation thresholds below. | `config_types.go:135` |
| `delegation_min_complexity` | float64 | `0.35` | — | Min task complexity to delegate (with delegation_enabled). | `config_types.go:137` |
| `delegation_min_utility_margin` | float64 | `0.15` | — | Min utility margin to delegate (Rust parity, 0.15 default), with delegation_enabled. | `config_types.go:139` |
| `specialist_creation_requires_approval` | bool | `true` | — | Gates specialist-agent creation on approval (Rust parity, true default). | `config_types.go:141` |
| `composition_policy` | string | `"propose"` | propose \| sequential \| parallel \| adaptive | Multi-agent orchestration strategy (empty -> default). | `config_types.go:143` |
| `skill_creation_rigor` | string | `"validate"` | generate \| validate \| full | Rigor of the skill-creation pipeline (Rust parity; empty -> default). | `config_types.go:145` |
| `output_validation_policy` | string | `"sample"` | strict \| sample \| off | Output-validation policy (Rust parity; empty -> default); gates output_validation_sample_rate. | `config_types.go:147` |
| `output_validation_sample_rate` | float64 | `0.1` | — | Fraction of outputs validated under the sample policy (Rust parity, 0.1 default). | `config_types.go:149` |
| `max_output_retries` | int | `2` | — | Max output-revalidation retries (Rust parity, 2 default). | `config_types.go:151` |
| `retirement_success_threshold` | float64 | `0.7` | — | Success ratio below which a specialist is retired (Rust parity, 0.7 default), with retirement_min_delegations. | `config_types.go:153` |
| `retirement_min_delegations` | int | `10` | — | Min delegations before retirement eligibility (Rust parity, 10 default). | `config_types.go:155` |
| `grounding_judge_enabled` | bool | `true` | — | Enables grounding-judge adjudication; gates grounding_judge_model/timeout below. | `config_types.go:157` |
| `grounding_judge_model` | string | `unset` | — | Model for the grounding judge (empty -> default route), with grounding_judge_enabled. | `config_types.go:159` |
| `grounding_judge_timeout_ms` | int | `15000` | — | Grounding-judge timeout in milliseconds, with grounding_judge_enabled. | `config_types.go:161` |
| `home_location` | string | `unset` | — | Agent's default physical location (e.g. "Geneva, Switzerland"). Empty means unset. Scheduled tasks authored from natural language may carry an unbound placeholder ("current location") that a web provider resolves to its own default (a datacenter city); at execution the scheduler binds such placeholders to this value so location-relative tasks target the real place. See internal/schedule/location_binding.go. | `config_types.go:168` |

## `[server]` — ServerConfig (`config_types.go:172`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `port` | int | `18789` | — | HTTP listen port. | `config_types.go:174` |
| `bind` | string | `"localhost"` | — | Bind address. | `config_types.go:176` |
| `log_dir` | string | `"<dataDir>/logs"` | — | Log directory (tilde-expanded). | `config_types.go:178` |
| `cron_max_concurrency` | int | `8` | — | Max concurrent cron jobs. | `config_types.go:180` |
| `api_key` | string | `unset` | — | Dashboard/API bearer key; loopback is trusted when unset. | `config_types.go:182` |
| `log_max_days` | int | `7` | — | Log-file retention. | `config_types.go:184` |
| `trusted_proxy_cidrs` | []string | `[]` | — | Proxies trusted for client-IP extraction. | `config_types.go:186` |
| `rate_limit_requests` | int | `100` | — | Global request budget per window. (with `rate_limit_window_secs`) | `config_types.go:188` |
| `rate_limit_window_secs` | int | `60` | — | Global rate-limit window. (with above) | `config_types.go:190` |
| `per_ip_rate_limit_requests` | int | `300` | — | Per-IP request budget per window. | `config_types.go:192` |
| `per_actor_rate_limit_requests` | int | `200` | — | Per-actor request budget per window. | `config_types.go:194` |

## `[database]` — DatabaseConfig (`config_types.go:198`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `path` | string | `"<dataDir>/roboticus.db"` | — | SQLite DB path (tilde-expanded); also derives `InstanceDir`. | `config_types.go:200` |

## `[models]` — ModelsConfig (`config_models.go:4`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `primary` | string | `"claude-sonnet-4-20250514"` | — | Primary model. Required. A `provider/model` spec whose provider is unknown is flagged as a dead ref (`config_dead_refs.go`). | `config_models.go:6` |
| `fallbacks` | []string | `[]` | — | Ordered fallback models. (dead-ref scanned) | `config_models.go:8` |
| `policy.<name>.state` | string | `unset` | enabled \| niche \| disabled \| benchmark_only | Policy decision for this model (e.g. whether it may be routed to). | `config_models.go:186` |
| `policy.<name>.primary_reason_code` | string | `unset` | under_scrutiny \| latency_heavy \| latency_nonviable \| provider_instability \| hardware_mismatch | Single machine-readable code that most explains the state. | `config_models.go:188` |
| `policy.<name>.reason_codes` | []string | `[]` | under_scrutiny \| latency_heavy \| latency_nonviable \| provider_instability \| hardware_mismatch | All machine-readable codes contributing to the state. | `config_models.go:190` |
| `policy.<name>.human_reason` | string | `unset` | — | Operator-facing explanation of the state. | `config_models.go:192` |
| `policy.<name>.evidence_refs` | []string | `[]` | — | Point at the recorded evidence behind the decision, so a policy state can be audited rather than taken on trust. | `config_models.go:195` |
| `policy.<name>.source` | string | `unset` | configured_policy \| persisted_policy \| default | Records who set the policy (e.g. operator vs an automated evaluation). | `config_models.go:197` |
| `routing.mode` | string | `"auto"` | primary \| fallback \| auto \| routed \| metascore | Selects the routing strategy. Empty resolves to the default strategy; a non-empty value must name a known mode (validateRouting). | `config_models.go:216` |
| `routing.confidence_threshold` | float64 | `0.9` | — | Router confidence below which it escalates to a stronger model. Must be in [0,1]. | `config_models.go:219` |
| `routing.estimated_output_tokens` | int | `500` | — | Assumed completion length used when scoring cost/latency before a response exists. Must be >= 1 when set. | `config_models.go:222` |
| `routing.accuracy_floor` | float64 | `0.5` | — | Minimum measured accuracy a model must hold to stay eligible. Must be in [0,1]. | `config_models.go:225` |
| `routing.accuracy_min_obs` | int | `5` | — | How many recorded observations a model needs before its accuracy is trusted against the floor. Must be > 0 when set. | `config_models.go:228` |
| `routing.latency_budget_fraction` | float64 | `1` | — | Share of the turn budget routing may spend on inference latency. Must be >= 0. | `config_models.go:231` |
| `routing.cost_weight` | *float64 | `unset` | — | Overrides how heavily cost counts in the routing score. Nil uses the built-in weight (with cost_aware). | `config_models.go:234` |
| `routing.cost_aware` | bool | `false` | — | Makes routing factor per-token cost into model selection. | `config_models.go:236` |
| `routing.canary_fraction` | float64 | `0` | — | Share of traffic mirrored to canary_model. Must be in [0,1], and requires canary_model when > 0. | `config_models.go:239` |
| `routing.canary_model` | string | `unset` | — | Model receiving canary traffic. Requires canary_fraction > 0 and must not appear in blocked_models. | `config_models.go:242` |
| `routing.blocked_models` | []string | `[]` | — | Names models the router may never select. Entries must be non-empty. | `config_models.go:244` |
| `routing.per_provider_timeout_seconds` | int | `30` | — | Bounds a single provider attempt before the router falls through. Must be >= 5. | `config_models.go:247` |
| `routing.max_fallback_attempts` | int | `6` | — | Caps how many fallback providers are tried in one turn. Must be >= 1 when set. | `config_models.go:250` |
| `routing.local_first` | bool | `true` | — | Prefers a local route over a cloud one when both are eligible. | `config_models.go:252` |
| `routing.profile.efficacy` | float64 | `0` | — | Learned weight for answer quality on the routing profile. | `config_models.go:262` |
| `routing.profile.cost` | float64 | `0` | — | Learned weight for per-token spend on the routing profile. | `config_models.go:264` |
| `routing.profile.availability` | float64 | `0` | — | Learned weight for provider reachability on the routing profile. | `config_models.go:266` |
| `routing.profile.locality` | float64 | `0` | — | Learned weight preferring local routes on the routing profile. | `config_models.go:268` |
| `routing.profile.confidence` | float64 | `0` | — | Learned weight for router self-confidence on the routing profile. | `config_models.go:270` |
| `routing.profile.speed` | float64 | `0` | — | Learned weight for latency on the routing profile. | `config_models.go:272` |
| `role_eligibility.<name>.orchestrator` | bool | `false` | — | Marks this model eligible to run the operator-facing orchestrator turn. | `config_models.go:175` |
| `role_eligibility.<name>.subagent` | bool | `false` | — | Marks this model eligible to run bounded subagent work. | `config_models.go:177` |
| `role_eligibility.<name>.reason` | string | `unset` | — | Records why the eligibility was set, so a role restriction can be audited. | `config_models.go:179` |
| `model_overrides.<name>.max_tokens` | int | `0` | — | Overrides the completion-token ceiling for this model. Zero keeps the default. | `config_models.go:364` |
| `model_overrides.<name>.temperature` | float64 | `0` | — | Overrides the sampling temperature for this model. Zero keeps the default. | `config_models.go:366` |
| `model_overrides.<name>.top_p` | float64 | `0` | — | Overrides nucleus-sampling top-p for this model. Zero keeps the default. | `config_models.go:368` |
| `model_overrides.<name>.provider` | string | `unset` | — | Pins which provider serves this model, overriding normal provider resolution. | `config_models.go:370` |
| `model_overrides.<name>.timeout_seconds` | int | `0` | — | Overrides the per-request timeout for this model. Zero keeps the default. | `config_models.go:372` |
| `stream_by_default` | bool | `false` | — | Stream responses by default. | `config_models.go:14` |
| `tiered_inference.enabled` | bool | `false` | — | Turns on tiered inference, which starts on a cheaper tier and escalates when needed. | `config_subsystems.go:302` |
| `tiered_inference.confidence_floor` | float64 | `0.6` | — | Confidence below which the turn escalates to a stronger tier (with enabled). | `config_subsystems.go:304` |
| `tiered_inference.escalation_latency_budget_ms` | int64 | `3000` | — | Bounds the extra latency an escalation may add (with enabled). | `config_subsystems.go:306` |
| `timeouts` | map[string]int | `[]` | — | Overrides the per-request timeout in seconds, keyed by model name. | `config_models.go:17` |
| `tool_blocklist` | []string | `[]` | — | Globally blocked tools. | `config_models.go:19` |
| `tool_allowlist` | []string | `[]` | — | Global tool allowlist. | `config_models.go:21` |
| `local_chat_host.enable` | bool | `false` | — | Turns the chat host on. Off by default; on its own it does nothing until a chat GGUF is also configured. NOT omitempty: config writes go through ApplyConfigPatch (a deep JSON merge), so an omitted key keeps the prior value. With omitempty, setting Enable=false dropped it from the patch and the merge left enable=true — disable silently no-opped (the sidecar restarted and kept serving). Marshaling false explicitly makes disable real. | `config_models.go:80` |
| `local_chat_host.gguf.repo` | string | `unset` | — | HuggingFace repo id | `config_models.go:158` |
| `local_chat_host.gguf.revision` | string | `unset` | — | immutable commit SHA (NOT a branch) | `config_models.go:159` |
| `local_chat_host.gguf.file` | string | `unset` | — | file name within the repo | `config_models.go:160` |
| `local_chat_host.gguf.sha256` | string | `unset` | — | lowercase hex SHA256 of the file content | `config_models.go:161` |
| `local_chat_host.gguf.size` | int64 | `0` | — | expected byte size (pre-hash sanity check) | `config_models.go:162` |
| `local_chat_host.gguf.url` | string | `unset` | — | URL, when set, is the explicit download URL for the pinned bytes, overriding the HuggingFace-derived resolve URL. Persisted so a model installed from an alternative source (e.g. Hugging Bay) re-provisions from that same source on the next daemon start instead of falling back to a HuggingFace URL it has no commit revision for. Mirrors llm.GGUFSpec.URL. | `config_models.go:168` |
| `local_chat_host.threads` | int | `0` | — | Overrides the llama.cpp --threads (CPU generation threads) for the chat sidecar. 0 or unset = AUTO (scaled to the host's physical cores, the default); an explicit N pins it. The daemon clamps N to [1, logical cores] and warns if N exceeds physical cores (SMT siblings buy ~nothing for CPU inference). A fixed default throttled a large model on a many-core host. | `config_models.go:92` |
| `local_chat_host.ctx_size` | int | `0` | — | Overrides the llama.cpp --ctx-size (context window) for the chat sidecar. 0 or unset = AUTO (the built-in default sized to a real agent prompt). A lower N shrinks the per-turn KV-cache footprint (a memory-pressure lever on a RAM-tight host); too low rejects real turns with HTTP 400 "exceeds context size". | `config_models.go:97` |
| `local_chat_host.batch_size` | int | `0` | — | Overrides the llama.cpp --batch-size (logical prompt-ingest batch). 0 or unset = AUTO (the built-in default). | `config_models.go:100` |
| `local_chat_host.ubatch_size` | int | `0` | — | Overrides the llama.cpp --ubatch-size (physical micro-batch). 0 or unset = AUTO (the built-in default). | `config_models.go:103` |
| `local_chat_host.gpu_layers` | int | `0` | — | Overrides the llama.cpp --n-gpu-layers (layers offloaded to the GPU). 0 or unset = AUTO: no flag is passed, so llama.cpp uses its own default (full offload where a GPU backend — Metal/CUDA/ROCm/Vulkan — is present). Set N to CAP offload (e.g. when full offload over-commits a shared GPU). | `config_models.go:108` |
| `local_chat_host.flash_attn` | *bool | `unset` | — | Overrides the llama.cpp --flash-attn (flash-attention kernel) for the chat sidecar. nil or unset = AUTO: on only where the bundled binary supports it reliably (macOS Metal), fail-safe OFF everywhere else because --flash-attn on an unsupported backend can fail the sidecar's launch. Set true to force it on (e.g. a Vulkan device known to support it) or false to force it off. | `config_models.go:114` |
| `local_chat_host.reasoning_budget` | int | `0` | — | Overrides the llama.cpp --reasoning-budget (the max thinking tokens a "thinking" model may emit before it is forced to conclude). 0 or unset = AUTO: a conservative anti-runaway default derived from the ctx window, so a hybrid thinking model (Qwen3, GLM) cannot spend the WHOLE context window on reasoning_content and hit finish_reason=length with an EMPTY answer (the observed ~62s empty pass). -1 = UNLIMITED (restore the pre-cap behavior). N>0 pins the thinking-token cap. Paired with llama-server's --reasoning-budget-message so hitting the cap forces a graceful final answer instead of a hard cut. No effect on non-thinking models (they emit no reasoning to bound). Tuned per-model from soak evidence. | `config_models.go:124` |
| `local_chat_host.repeat_penalty` | float64 | `0` | — | Overrides the llama.cpp --repeat-penalty (token repetition penalty). 0 or unset = AUTO: a mild anti-repetition default (defaultRepeatPenalty) so a weak local model cannot degenerate into repeating the same phrases — the token-level half of the group "quiet confidence storm" loop-cure (the other half is recall-hygiene: not storing/recalling greetings). 1.0 disables it; >1.0 strengthens it. Applies to the bundled chat sidecar's default sampling (honored by its completions endpoint when a request does not override it). Tuned per-model from soak evidence. | `config_models.go:132` |
| `local_chat_host.enable_constrained_caller` | *bool | `unset` | — | Controls the LittleLamb constrained-call router: when a turn's native tool-calling emits no tool call (native + text-fallback both empty), the framework grammar-forces a single on-surface tool call via this sidecar's /completion endpoint, deterministically, instead of leaving tool-calling to each model's whim. It is the DEFAULT-ON deterministic tool-caller (nil = on) rather than an opt-in backstop; set it false to opt out. It only activates when Enable=true (it routes through THIS bundled sidecar's grammar endpoint) and is fail-open — it never replaces a valid tool call and never blocks a turn on its own error. Tri-state *bool (nil=default-on) matches the FlashAttn convention above. | `config_models.go:143` |

## `[providers.<name>]` — ProviderConfig (`config_models.go:276`)

Defaults below are zero values: each entry is populated per-entry (operator config or the bundled pack), not from a single default instance.

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `url` | string | `unset` | — | Provider base URL. | `config_models.go:278` |
| `tier` | string | `unset` | — | Provider tier label. | `config_models.go:280` |
| `format` | string | `unset` | — | Wire-format id (e.g. openai-compat). | `config_models.go:282` |
| `chat_path` | string | `unset` | — | Provider-relative chat-completions endpoint path. | `config_models.go:286` |
| `balance_path` | string | `unset` | — | Provider-relative endpoint that reports remaining account credit (e.g. DeepSeek "/user/balance"). Optional: a provider without it does not support the `provider balance` command. Config-driven so no provider-name conditionals live in code. | `config_models.go:291` |
| `embedding_path` | string | `unset` | — | Embedding endpoint path. | `config_models.go:293` |
| `embedding_model` | string | `unset` | — | Embedding model id. | `config_models.go:295` |
| `embedding_dimensions` | int | `0` | — | Embedding vector dimensions. | `config_models.go:297` |
| `is_local` | bool | `false` | — | Marks a local provider (timeout/routing implications). | `config_models.go:299` |
| `x402_enabled` | bool | `false` | — | Opts this provider into x402 micropayment-on-402. OFF by default: a standard keyed provider (e.g. DeepSeek) returns HTTP 402 to mean "account out of credits", NOT "pay me via x402/EIP-3009". Only set this for a provider that genuinely charges per call via x402, or a routine "out of credits" 402 is misread as a crypto payment request and an on-chain wallet payment is attempted. | `config_models.go:305` |
| `cost_per_input_token` | float64 | `0` | — | Input-token cost (cost-aware routing). | `config_models.go:307` |
| `cost_per_output_token` | float64 | `0` | — | Output-token cost. | `config_models.go:309` |
| `auth_header` | string | `unset` | — | Auth header name override. | `config_models.go:311` |
| `extra_headers` | map[string]string | `[]` | — | Additional HTTP headers sent on every request to this provider. | `config_models.go:313` |
| `tpm_limit` | uint64 | `0` | — | Tokens-per-minute limit. | `config_models.go:315` |
| `rpm_limit` | uint64 | `0` | — | Requests-per-minute limit. | `config_models.go:317` |
| `auth_mode` | string | `unset` | — | Auth mode (e.g. oauth). (may pair with oauth fields) | `config_models.go:319` |
| `oauth_client_id` | string | `unset` | — | OAuth client id. (with `auth_mode`) | `config_models.go:321` |
| `oauth_redirect_uri` | string | `unset` | — | OAuth redirect URI. (with `auth_mode`) | `config_models.go:323` |
| `api_key_ref` | string | `unset` | — | Keystore reference for the API key (keys never in TOML/env). | `config_models.go:325` |
| `timeout_seconds` | int | `0` | — | Per-provider timeout. | `config_models.go:327` |
| `behavior.require_reasoning_content_for_tool_calls` | *bool | `unset` | — | Marks a provider whose tool calls are only valid when reasoning content is preserved. Nil means unknown. | `config_models.go:336` |
| `behavior.reject_image_content` | *bool | `unset` | — | Marks a provider that errors on image parts, so multimodal content is stripped before the call. Nil means the behaviour is unknown and nothing is stripped. | `config_models.go:338` |
| `behavior.reject_required_tool_choice` | *bool | `unset` | — | Marks a provider that errors on tool_choice=required, so the framework must not force a tool call. Nil means unknown. | `config_models.go:340` |

## `providers_file` (`config.go:41`)

- Type: `string`; Default: `"<dataDir>/providers.toml"`. Points at the refreshable provider metadata pack. Operator config wins over this pack; the pack wins over embedded defaults.

## `[memory]` — MemoryConfig (`config_types.go:215`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `working_budget` | float64 | `30` | — | Working-memory budget %. (sum invariant) | `config_types.go:217` |
| `working_budget_pct` | float64 | `0` | — | Alias; when non-zero, overwrites `working_budget` at load (`config_loader.go:96`). (overrides `working_budget`) | `config_types.go:219` |
| `episodic_budget` | float64 | `25` | — | Episodic budget %. (sum invariant) | `config_types.go:221` |
| `semantic_budget` | float64 | `20` | — | Semantic budget %. (sum invariant) | `config_types.go:223` |
| `procedural_budget` | float64 | `15` | — | Procedural budget %. (sum invariant) | `config_types.go:225` |
| `relationship_budget` | float64 | `10` | — | Relationship budget %. (sum invariant) | `config_types.go:227` |
| `embedding_provider` | string | `unset` | — | Legacy embedder provider selection. (see `embedding_engine` resolution) | `config_types.go:229` |
| `embedding_model` | string | `unset` | — | Embedding model. | `config_types.go:231` |
| `embedding_engine` | string | `unset` | — | Selects the embedder backend. "bundled" runs the roboticus-managed llama-server sidecar over the pinned nomic GGUF; "" keeps the legacy config-resolved behavior (local-first provider selection / n-gram floor). Workstream 3b makes "bundled" the standing default with an upgrade migration; until the sidecar binary ships it stays opt-in so existing installs are unaffected. | `config_types.go:238` |
| `expected_embedder_runtime` | string | `unset` | — | Legacy Ollama runtime-version pin. It is DECOMMISSIONED as a default in v1.2.0: the bundled embedder sidecar owns its runtime and is pinned by GGUF content hash (see internal/llm embedder_gguf.go), which supersedes the version-string drift guard the pin provided for the old Ollama path. The field is retained (empty by default, disabling the check) so an operator running their OWN Ollama embedder can still opt into version pinning; the bundled default no longer needs it. | `config_types.go:246` |
| `hybrid_weight_override` | float64 | `0` | — | 0 = adaptive (default); >0 = manual override | `config_types.go:247` |
| `decay_half_life_days` | float64 | `7` | — | Memory decay half-life. | `config_types.go:249` |
| `similarity_threshold` | float64 | `0` | — | Similarity cutoff. | `config_types.go:251` |
| `vector_index_threshold` | int | `1000` | — | corpus size for HNSW promotion (default 1000) | `config_types.go:252` |
| `reranker_min_score` | float64 | `0.1` | — | discard evidence below this (default 0.1) | `config_types.go:253` |
| `reranker_authority_boost` | float64 | `1.5` | — | canonical source multiplier (default 1.5) | `config_types.go:254` |
| `reranker_recency_penalty` | float64 | `0.8` | — | old entry multiplier (default 0.8) | `config_types.go:255` |
| `reranker_collapse_spread` | float64 | `0.05` | — | spread below which collapse detected (default 0.05) | `config_types.go:256` |
| `llm_reranker_enabled` | bool | `false` | — | Enables LLM reranker. (gates below) | `config_types.go:258` |
| `llm_reranker_min_candidates` | int | `5` | — | Min candidates to invoke LLM reranker. (with `enabled`) | `config_types.go:260` |
| `llm_reranker_max_candidates` | int | `8` | — | Max candidates to LLM reranker. (with `enabled`) | `config_types.go:262` |
| `llm_reranker_keep_top` | int | `5` | — | Keep-top after reranking. (with `enabled`) | `config_types.go:264` |
| `llm_reranker_model` | string | `unset` | — | LLM reranker model. (with `enabled`) | `config_types.go:266` |
| `embedding_backfill_batch` | int | `0` | — | Caps how many active-but-unembedded memories the consolidation embedding-backfill re-embeds per cycle. 0 = the built-in default. Raising it heals a large dark corpus (RCA CC-3) faster at the cost of more embed calls per cycle; lowering it eases load on a slow local embedder. | `config_types.go:271` |

## `[cache]` — CacheConfig (`config_types.go:277`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `prompt_compression` | bool | `false` | — | Enables prompt compression. (with target ratio) | `config_types.go:279` |
| `compression_target_ratio` | float64 | `0.5` | — | Target compression ratio. (with above) | `config_types.go:281` |

## `[treasury]` — TreasuryConfig (`config_types.go:285`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `daily_cap` | float64 | `2000` | — | Daily spend cap (Go alias mirroring `daily_transfer_limit`). | `config_types.go:287` |
| `per_payment_cap` | float64 | `100` | — | Per-payment cap. | `config_types.go:289` |
| `transfer_limit` | float64 | `500` | — | Transfer limit (Go alias mirroring `hourly_transfer_limit`). (no consumer found in scan) | `config_types.go:291` |
| `minimum_reserve` | float64 | `5` | — | Minimum wallet reserve. | `config_types.go:293` |
| `hourly_transfer_limit` | float64 | `500` | — | Hourly transfer limit. | `config_types.go:295` |
| `daily_transfer_limit` | float64 | `2000` | — | Daily transfer limit. | `config_types.go:297` |
| `daily_inference_budget` | float64 | `50` | — | Daily inference spend budget. | `config_types.go:299` |
| `revenue_swap.target_symbol` | string | `"USDC"` | — | Token symbol revenue is swapped into. | `config_subsystems.go:312` |
| `revenue_swap.default_chain` | string | `"ETH"` | — | Chain used when a swap does not name one. | `config_subsystems.go:314` |
| `revenue_swap.chains[].chain` | string | `unset` | — | Names the chain this swap route applies to. | `config_subsystems.go:321` |
| `revenue_swap.chains[].target_contract_address` | string | `unset` | — | Token contract revenue is swapped into on this chain. | `config_subsystems.go:323` |
| `revenue_swap.chains[].swap_contract_address` | string | `unset` | — | Swap/router contract used on this chain. | `config_subsystems.go:325` |

## `[channels]` — ChannelsConfig (`config_channels.go:6`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `telegram.enabled` | bool | `false` | — | Turns the Telegram adapter on. | `config_channels.go:32` |
| `telegram.token_ref` | string | `unset` | — | Names the keystore entry holding the bot token. Tokens are never read from the environment or stored in config. | `config_channels.go:35` |
| `telegram.allowed_chat_ids` | []int64 | `[]` | — | Restricts which Telegram chat ids may reach the agent. Empty allows none. | `config_channels.go:37` |
| `telegram.poll_timeout_seconds` | int | `0` | — | Long-poll timeout used when webhook_mode is false. | `config_channels.go:39` |
| `telegram.webhook_mode` | bool | `false` | — | Receives updates via webhook instead of long polling; requires webhook_path. | `config_channels.go:41` |
| `telegram.webhook_path` | string | `unset` | — | HTTP path the webhook is served on (with webhook_mode). | `config_channels.go:43` |
| `telegram.webhook_secret` | string | `unset` | — | Shared secret Telegram must present on webhook calls (with webhook_mode). | `config_channels.go:45` |
| `whatsapp.enabled` | bool | `false` | — | Turns the WhatsApp adapter on. | `config_channels.go:51` |
| `whatsapp.token_ref` | string | `unset` | — | Names the keystore entry holding the Cloud API access token. Tokens are never read from the environment or stored in config. | `config_channels.go:54` |
| `whatsapp.phone_number_id` | string | `unset` | — | WhatsApp Cloud API phone-number id messages are sent from. | `config_channels.go:56` |
| `whatsapp.verify_token` | string | `unset` | — | Token Meta echoes during webhook verification. | `config_channels.go:58` |
| `whatsapp.allowed_numbers` | []string | `[]` | — | Restricts which sender numbers may reach the agent. Empty allows none. | `config_channels.go:60` |
| `whatsapp.app_secret` | string | `unset` | — | Meta app secret used to verify the webhook signature. Without it, webhooks are rejected unless allow_unsigned_webhooks is explicitly set. | `config_channels.go:63` |
| `whatsapp.allow_unsigned_webhooks` | bool | `false` | — | Explicit INSECURE dev opt-out: accept webhooks when no app_secret is set. Default false — validation fails closed. | `config_channels.go:66` |
| `discord.enabled` | bool | `false` | — | Turns the Discord adapter on. | `config_channels.go:72` |
| `discord.token_ref` | string | `unset` | — | Names the keystore entry holding the bot token. Tokens are never read from the environment or stored in config. | `config_channels.go:75` |
| `discord.application_id` | string | `unset` | — | Discord application id the bot runs as. | `config_channels.go:77` |
| `discord.allowed_guild_ids` | []string | `[]` | — | Restricts which guilds may reach the agent. Empty allows none. | `config_channels.go:79` |
| `signal.enabled` | bool | `false` | — | Turns the Signal adapter on. | `config_channels.go:85` |
| `signal.phone_number` | string | `unset` | — | Registered Signal number the agent sends from. | `config_channels.go:87` |
| `signal.daemon_url` | string | `unset` | — | Signal-cli daemon endpoint the adapter talks to. | `config_channels.go:89` |
| `signal.allowed_numbers` | []string | `[]` | — | Restricts which sender numbers may reach the agent. Empty allows none. | `config_channels.go:91` |
| `email.enabled` | bool | `false` | — | Turns the email adapter on. | `config_channels.go:97` |
| `email.imap_host` | string | `unset` | — | IMAP server hostname used to receive mail. | `config_channels.go:99` |
| `email.imap_port` | int | `0` | — | IMAP server port. | `config_channels.go:101` |
| `email.imap_security` | string | `unset` | — | Selects the receive-path transport security: auto, tls, or plain. Auto uses implicit TLS for conventional remote ports and plain sockets for local bridge-style endpoints (e.g. Proton Bridge on 127.0.0.1). | `config_channels.go:105` |
| `email.pop3_host` | string | `unset` | — | POP3 server hostname, an alternative to IMAP for receiving mail. | `config_channels.go:107` |
| `email.pop3_port` | int | `0` | — | POP3 server port (with pop3_host). | `config_channels.go:109` |
| `email.pop3_security` | string | `unset` | — | Selects the POP3 transport security: auto, tls, or plain (with pop3_host). | `config_channels.go:111` |
| `email.smtp_host` | string | `unset` | — | SMTP server hostname used to send mail. | `config_channels.go:113` |
| `email.smtp_port` | int | `0` | — | SMTP server port. | `config_channels.go:115` |
| `email.smtp_security` | string | `unset` | — | Selects the send-path transport security (auto, tls, plain, starttls). Local bridges (e.g. Proton Bridge on 127.0.0.1) use starttls. | `config_channels.go:118` |
| `email.username` | string | `unset` | — | Mailbox account name used for IMAP/POP3/SMTP auth. The password is never stored here: it comes from the keystore. | `config_channels.go:121` |
| `email.from_address` | string | `unset` | — | Envelope/from address outgoing mail is sent as. | `config_channels.go:123` |
| `email.allowed_senders` | []string | `[]` | — | Restricts which sender addresses may reach the agent. Empty allows none. | `config_channels.go:125` |
| `email.poll_interval_seconds` | int | `0` | — | How often the mailbox is polled when IMAP IDLE is off. | `config_channels.go:127` |
| `email.oauth2_token_env` | string | `unset` | — | Names the environment variable holding an OAuth2 access token (with use_oauth2). | `config_channels.go:129` |
| `email.use_oauth2` | bool | `false` | — | Authenticates with an OAuth2 token instead of a password. | `config_channels.go:131` |
| `email.imap_idle_enabled` | bool | `false` | — | Uses IMAP IDLE for push delivery instead of interval polling. | `config_channels.go:133` |
| `voice.enabled` | bool | `false` | — | Turns the legacy voice channel adapter on. Prefer the top-level [voice] section. | `config_channels.go:176` |
| `voice.stt_backend` | string | `unset` | — | Selects the speech-to-text backend (legacy; superseded by [voice]). | `config_channels.go:178` |
| `voice.tts_backend` | string | `unset` | — | Selects the text-to-speech backend (legacy; superseded by [voice]). | `config_channels.go:180` |
| `voice.stt_model` | string | `unset` | — | Speech-to-text model name (legacy; superseded by [voice]). | `config_channels.go:182` |
| `voice.tts_model` | string | `unset` | — | Text-to-speech model name (legacy; superseded by [voice]). | `config_channels.go:184` |
| `voice.tts_voice` | string | `unset` | — | Text-to-speech voice name (legacy; superseded by [voice]). | `config_channels.go:186` |
| `voice.tts_path` | string | `unset` | — | Local text-to-speech binary path (legacy; superseded by [voice]). | `config_channels.go:188` |
| `voice.whisper_path` | string | `unset` | — | Whisper.cpp binary path (legacy; superseded by [voice]). | `config_channels.go:190` |
| `voice.whisper_model_path` | string | `unset` | — | Whisper model file path (legacy; superseded by [voice]). | `config_channels.go:192` |
| `startup_announcements` | []string | `[]` | — | Lists the channels on which to announce to the operator that the agent is online when the daemon starts. Empty disables startup announcements. | `config_channels.go:23` |

## `[security]` — SecurityConfig (`config_types.go:344`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `allowed_paths` | []string | `[]` | — | Filesystem allowlist (tilde-expanded; auto-augmented with vault + script paths in `NormalizePaths`). | `config_types.go:346` |
| `protected_paths` | []string | `[]` | — | Never-writable paths. | `config_types.go:348` |
| `extra_protected_paths` | []string | `[]` | — | Additional protected paths. | `config_types.go:350` |
| `interpreter_allow` | []string | `[]` | — | Allowed script interpreters (top-level). (no consumer found in scan (see A-4; `skills.allowed_interpreters` is the wired knob)) | `config_types.go:352` |
| `script_allowed_paths` | []string | `[]` | — | Paths scripts may access. | `config_types.go:354` |
| `threat_caution_ceiling` | string | `unset` | External \| Peer \| SelfGenerated | Authority cap when a message is judged "caution". Load-time heal converges invalid/legacy values to `External`. | `config_types.go:356` |
| `allowlist_authority` | string | `"Peer"` | External \| Peer \| SelfGenerated \| Operator | Authority granted to allowlisted peers. (healed + validated) | `config_types.go:358` |
| `trusted_authority` | string | `"Operator"` | External \| Peer \| SelfGenerated \| Operator | Authority granted via trusted-sender grant. (healed + validated) | `config_types.go:360` |
| `api_authority` | string | `"Operator"` | External \| Peer \| SelfGenerated \| Operator | Authority granted to API/dashboard actors. (healed + validated) | `config_types.go:362` |
| `sandbox_required` | bool | `false` | — | Requires sandbox for confined children. | `config_types.go:364` |
| `script_fs_confinement` | bool | `false` | — | Confine scripts to workspace directory | `config_types.go:365` |
| `trusted_sender_ids` | []string | `[]` | — | Lists sender/chat IDs that receive Operator authority via the SecurityClaim resolver's TrustedAuthority grant. Matches Rust's channels.trusted_sender_ids configuration. | `config_types.go:369` |
| `operator_sender_ids` | []string | `[]` | — | Lists the sender/chat IDs that ARE the operator (the agent's owner), captured at onboarding. A match grants the top human authority via the SecurityClaim resolver's operator-identity grant — distinct from the manual trusted_sender_ids escape hatch and from the allowlist (non-operator allowlisted peers stay Peer). This makes the operator's own channel operator-level without manual wiring. | `config_types.go:376` |
| `filesystem.tool_allowed_paths` | []string | `[]` | — | Extra roots tools may read/write outside the workspace. | `config_subsystems.go:634` |
| `filesystem.script_allowed_paths` | []string | `[]` | — | Extra roots scripts may access; entries must be absolute (validateSecurityPaths). | `config_subsystems.go:636` |
| `filesystem.workspace_only` | bool | `true` | — | Confines filesystem access to the agent workspace. | `config_subsystems.go:638` |
| `filesystem.deny_on_empty_allowlist` | bool | `true` | — | Makes an empty tool allowlist deny every path. Setting it false is fail-OPEN and is warned about at startup. | `config_subsystems.go:640` |

## `[skills]` — SkillsConfig (`config_subsystems.go:74`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `directory` | string | `unset` | — | Skills directory (tilde-expanded). | `config_subsystems.go:76` |
| `watch_mode` | bool | `true` | — | Watches the skills dir for changes. | `config_subsystems.go:78` |
| `script_timeout_seconds` | int | `30` | — | Per-script timeout. | `config_subsystems.go:80` |
| `script_max_output_bytes` | int | `1048576` | — | Max script stdout captured. | `config_subsystems.go:82` |
| `allowed_interpreters` | []string | `8 entries` | — | Allowed script interpreters (WIRED). | `config_subsystems.go:84` |
| `sandbox_env` | bool | `true` | — | Sandbox script environment. | `config_subsystems.go:86` |
| `hot_reload` | bool | `true` | — | Hot-reload skills. | `config_subsystems.go:88` |
| `script_max_memory_bytes` | int64 | `268435456` | — | Per-script memory cap; overrides sandbox mem ceiling for scripts. (`ScriptSandboxConfig`) | `config_subsystems.go:90` |
| `workspace_dir` | string | `unset` | — | Script workspace dir override. | `config_subsystems.go:92` |

## `[session]` — SessionConfig (`config_types.go:204`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `scope_mode` | string | `"peer"` | agent \| peer \| group | Session scoping. | `config_types.go:206` |
| `ttl_seconds` | int | `86400` | — | Session TTL. | `config_types.go:208` |
| `reset_schedule` | string | `unset` | — | Optional session reset schedule. | `config_types.go:210` |

## `[wallet]` — WalletConfig (`config_types.go:304`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `path` | string | `"<dataDir>/wallet.enc"` | — | Encrypted wallet file (tilde-expanded). | `config_types.go:306` |
| `chain_id` | uint64 | `8453` | — | EVM chain id. | `config_types.go:308` |
| `rpc_url` | string | `"https://mainnet.base.org"` | — | Chain RPC endpoint. (scheme+host validated (`validateWallet`)) | `config_types.go:310` |
| `balance_poll_seconds` | int | `60` | — | 0 = disabled, default 60 | `config_types.go:311` |
| `usdc_address` | string | `unset` | — | USDC ERC-20 contract for this chain, used by the x402 autonomous-payment minimum-reserve gate to read the spendable balance. When empty, the reserve gate is disabled (per-payment + hourly/daily still enforce) and the daemon warns at activation. | `config_types.go:316` |

## `[plugins]` — PluginsConfig (`config_types.go:320`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `dir` | string | `"<dataDir>/plugins"` | — | Plugin directory (tilde-expanded). | `config_types.go:322` |
| `allow` | []string | `[]` | — | Plugin allowlist. | `config_types.go:324` |
| `deny` | []string | `[]` | — | Plugin denylist. | `config_types.go:326` |
| `strict_permissions` | bool | `true` | — | Enforces strict plugin permissions. | `config_types.go:328` |
| `catalog_url` | string | `"https://roboticus.ai/registry/plugins.json"` | — | Plugin catalog URL. | `config_types.go:330` |

## `[apps]` — AppsConfig (`config_types.go:336`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `source` | string | `"https://github.com/robot-accomplice/roboticus-apps/archive/refs/heads/main.tar.gz"` | — | Installable-app package source. | `config_types.go:338` |

## `[approvals]` — ApprovalsConfig (`config_types.go:79`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `enabled` | bool | `false` | — | Human-in-the-loop tool gating. (gates `async`) | `config_types.go:81` |
| `gated_tools` | []string | `[]` | — | Tools requiring approval. (with `enabled`) | `config_types.go:83` |
| `blocked_tools` | []string | `[]` | — | Tools always blocked. | `config_types.go:85` |
| `timeout_seconds` | int | `300` | — | Approval wait timeout. (with `enabled`) | `config_types.go:87` |
| `async` | bool | `false` | — | Switches gated-tool approval from the synchronous block (the turn goroutine waits on ApprovalManager.Wait) to yield-resume: the turn SUSPENDS at the gated call (freeing the goroutine, surviving a daemon restart) and a reconciler resumes it once the operator approves. Default false keeps the synchronous model. Requires Enabled. | `config_types.go:92` |

## `[abuse]` — AbuseConfig (`config_types.go:96`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `enabled` | bool | `false` | — | Abuse tracking. (gates below) | `config_types.go:98` |
| `window_minutes` | int | `0` | — | Tracking window. (with `enabled`) | `config_types.go:100` |
| `slowdown_threshold` | float64 | `0` | — | Score triggering slowdown. (with `enabled`) | `config_types.go:102` |
| `quarantine_threshold` | float64 | `0` | — | Score triggering quarantine. (with `enabled`) | `config_types.go:104` |

## `[rate_limit]` — RateLimitConfig (`config_types.go:108`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `enabled` | bool | `false` | — | Per-IP HTTP rate limiting. (gates below) | `config_types.go:110` |
| `requests_per_window` | int | `0` | — | Requests per window. (with `enabled`) | `config_types.go:112` |
| `window_seconds` | int | `0` | — | Window length. (with `enabled`) | `config_types.go:114` |

## `[agency]` — AgencyConfig (`agency_config.go:75`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `enabled` | bool | `false` | — | Enables proactive-work discovery + autonomous exec. | `agency_config.go:77` |
| `agency_level` | string | `"disabled"` | disabled \| conservative \| balanced \| proactive \| aggressive | Proactivity level. | `agency_config.go:79` |
| `autonomy_level` | string | `"always_ask"` | always_ask \| ask_for_writes \| ask_for_sensitive_actions \| ask_only_on_policy_escalation \| never_ask_not_recommended | Autonomy/approval posture. | `agency_config.go:81` |
| `cadence_minutes` | int | `360` | — | Agency loop cadence. | `agency_config.go:83` |
| `max_concurrent_tasks` | int | `1` | — | Max concurrent agency tasks. | `agency_config.go:85` |
| `cloud_token_daily_limit` | int | `0` | — | Daily cloud-token budget for agency. | `agency_config.go:87` |
| `allowed_scopes` | []string | `3 entries` | — | Enabled provider scopes. `relationship`/`vault` valid but off by default. (each validated) | `agency_config.go:89` |
| `allowed_action_classes` | []string | `3 entries` | — | Emittable action classes; `queue_scheduler_job` has no executor (degraded to propose_only). (each validated) | `agency_config.go:91` |
| `quiet_hours_start` | string | `unset` | — | Quiet-hours start. (with end) | `agency_config.go:93` |
| `decision_cooldown_minutes` | int | `30` | — | Suppresses re-deciding the same candidate within this window, bounding audit bloat. | `agency_config.go:107` |
| `max_candidate_attempts` | int | `5` | — | Park a candidate after N failed investigations. | `agency_config.go:109` |
| `attempt_window_hours` | int | `24` | — | Attempt-counting window. | `agency_config.go:111` |
| `park_retry_after_hours` | int | `168` | — | Parking horizon before reconsidering. | `agency_config.go:113` |
| `quiet_hours_end` | string | `unset` | — | Quiet-hours end. (with start) | `agency_config.go:115` |
| `notification_policy` | string | `"summary_only"` | summary_only \| every_action \| silent_audit | Notification policy. | `agency_config.go:117` |
| `prefer_local_model` | bool | `true` | — | Routes agency-delegated (autonomous) turns to a local model (free) instead of a paid cloud provider, with cloud as fallback when no local model is available. Scoped to autonomous turns only — it never affects interactive user turns. Default true: the agency loop runs low-complexity observe/summarize/diagnose checks every cadence tick, so paying a cloud provider for them is the recurring autonomous-cost burn. | `agency_config.go:124` |

## `[mcp]` — MCPConfig (`config_types.go:40`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `servers[].name` | string | `unset` | — | Unique identifier for this MCP server; it keys the server's keystore entries. | `config_types.go:47` |
| `servers[].transport` | string | `unset` | — | How the server is reached: "stdio" (launch a local process) or "sse" (connect to a URL). | `config_types.go:50` |
| `servers[].command` | string | `unset` | — | Executable launched for a stdio server (with transport="stdio"). | `config_types.go:52` |
| `servers[].args` | []string | `[]` | — | Arguments passed to Command (with transport="stdio"). | `config_types.go:54` |
| `servers[].url` | string | `unset` | — | Endpoint for an sse server (with transport="sse"). | `config_types.go:56` |
| `servers[].env` | map[string]string | `[]` | — | Extra environment variables set for a stdio server process. | `config_types.go:58` |
| `servers[].enabled` | bool | `false` | — | Turns this MCP server on; a disabled entry stays in config but is not connected. | `config_types.go:60` |
| `servers[].auth_token_env` | string | `unset` | — | Names the environment variable holding a bearer token for the server. | `config_types.go:62` |
| `servers[].tool_allowlist` | []string | `[]` | — | Restricts which of the server's tools are exposed to the agent. Empty exposes all of them. | `config_types.go:65` |
| `servers[].oauth` | bool | `false` | — | Marks a server authorized via the turnkey OAuth flow (`mcp auth <name>`): the access/refresh token lives in the keystore (key "mcp_oauth_<name>"), and the runtime applies + auto-refreshes it on connect. OAuthClientID/OAuthTokenURL are the dynamically-registered client id and the token endpoint used to refresh; they are non-secret, so they persist in config while the token stays in the keystore. | `config_types.go:71` |
| `servers[].oauth_client_id` | string | `unset` | — | Dynamically-registered client id used to refresh the OAuth token. Non-secret, so it persists in config while the token stays in the keystore (with oauth). | `config_types.go:73` |
| `servers[].oauth_token_url` | string | `unset` | — | Token endpoint used to refresh the OAuth token (with oauth). | `config_types.go:75` |

## `[matrix]` — MatrixChannelConfig (`config_subsystems.go:603`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `enabled` | bool | `false` | — | Turns the Matrix channel adapter on. | `config_subsystems.go:605` |
| `homeserver_url` | string | `unset` | — | Matrix homeserver the agent connects to. | `config_subsystems.go:607` |
| `access_token_env` | string | `unset` | — | Names the environment variable holding the access token, for deployments that inject it rather than storing it in config. | `config_subsystems.go:610` |
| `access_token` | string | `unset` | — | Matrix access token when supplied directly in config. Prefer access_token_env or the keystore over an in-config secret. | `config_subsystems.go:613` |
| `device_id` | string | `unset` | — | Identifies this client session to the homeserver; it scopes the E2EE device keys. | `config_subsystems.go:615` |
| `allowed_rooms` | []string | `[]` | — | Restricts which room ids may reach the agent. Empty allows none. | `config_subsystems.go:617` |
| `auto_join` | bool | `false` | — | Accepts room invitations automatically (subject to allowed_rooms). | `config_subsystems.go:619` |
| `sync_timeout_seconds` | int | `0` | — | Long-poll timeout for the Matrix sync loop. | `config_subsystems.go:621` |
| `e2ee_enabled` | bool | `false` | — | Turns on end-to-end encryption; requires a persistent device store. | `config_subsystems.go:623` |
| `device_store_path` | string | `unset` | — | Where E2EE device/session keys persist across restarts (with e2ee_enabled). | `config_subsystems.go:625` |
| `device_display_name` | string | `unset` | — | Client name other Matrix users see for this device. | `config_subsystems.go:627` |

## `[sandbox]` — SandboxCfg (`config_subsystems.go:556`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `enabled` | bool | `false` | — | OS-level process confinement. (gates applier) | `config_subsystems.go:558` |
| `max_memory_bytes` | int64 | `0` | — | Memory ceiling for confined children. (with `enabled`) | `config_subsystems.go:560` |
| `allowed_paths` | []string | `[]` | — | Extra writable roots under confinement. (with `enabled`) | `config_subsystems.go:562` |

## `[retention]` — RetentionConfig (`config_subsystems.go:413`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `financial_days` | int | `2555` | — | Bounds transactions, x402_payments, and inference_costs. Default DefaultFinancialRetentionDays; shortening below FinancialRetentionAdvisoryFloorDays warns (accounting/tax records typically must survive years). | `config_subsystems.go:417` |
| `audit_days` | int | `730` | — | Bounds the authority/accountability trails: rbac_audit_events, policy_decisions, agency_decisions, approval_requests, consent_requests. Default DefaultAuditRetentionDays. This is the Rule 14 record of what the agent did on its own authority, so shortening it below the advisory floor warns. | `config_subsystems.go:422` |
| `security_days` | int | `365` | — | Bounds abuse_events (security forensics). Default DefaultSecurityRetentionDays; a short window warns because it shrinks the window in which an incident can still be investigated. | `config_subsystems.go:426` |

## `[sessions]` — SessionsConfig (`config_subsystems.go:435`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `retention_days` | int | `90` | — | How long a DORMANT conversation is kept before the reaper deletes it and its turns/messages/telemetry. It applies only after a session has already gone expired (7 dormant days), so an active conversation is never on this clock. 0 = DefaultSessionRetentionDays; any value is floored at SessionRetentionMinDays so a misconfigured value cannot wipe conversation history. | `config_subsystems.go:441` |

## `[classifier]` — ClassifierConfig (`config_subsystems.go:566`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `enabled` | bool | `false` | — | Turns on the intent classifier that routes a turn before the model runs. | `config_subsystems.go:568` |
| `confidence_threshold` | float64 | `0` | — | Classifier confidence below which its label is not acted on (with enabled). | `config_subsystems.go:570` |

## `[planner]` — PlannerConfig (`config_subsystems.go:574`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `enabled` | bool | `false` | — | Turns on the multi-step planner. | `config_subsystems.go:576` |

## `[themes]` — ThemesConfig (`config_subsystems.go:580`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `catalog_url` | string | `"https://roboticus.ai/registry/themes.json"` | — | Where the UI theme catalog is fetched from. | `config_subsystems.go:582` |

## `[dkim]` — DKIMConfig (`config_subsystems.go:586`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `enabled` | bool | `false` | — | Turns on DKIM verification for inbound mail. | `config_subsystems.go:588` |
| `require_valid` | bool | `false` | — | Rejects mail whose DKIM signature does not verify, instead of only recording the result (with enabled). | `config_subsystems.go:590` |

## `[cors]` — CORSConfig (`config_subsystems.go:594`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `allowed_origins` | []string | `[]` | — | Lists the origins permitted to call the HTTP API from a browser. Empty allows none. | `config_subsystems.go:596` |
| `max_age_seconds` | int | `3600` | — | How long a browser may cache the CORS preflight response. | `config_subsystems.go:598` |

## `[revenue]` — RevenueConfig (`config_types.go:388`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `enabled` | bool | `false` | — | Enables revenue settlement. (gates below) | `config_types.go:390` |
| `tax_rate` | float64 | `0` | — | Revenue tax rate. (with `enabled`) | `config_types.go:392` |
| `destination_wallet` | string | `unset` | — | Settlement wallet. | `config_types.go:394` |

## `[heartbeat]` — HeartbeatConfig (`config_subsystems.go:144`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `interval_seconds` | int | `60` | — | Base heartbeat interval. | `config_subsystems.go:146` |
| `treasury_interval_seconds` | int | `300` | — | Treasury loop cadence. | `config_subsystems.go:148` |
| `yield_interval_seconds` | int | `600` | — | Yield loop cadence. | `config_subsystems.go:150` |
| `memory_interval_seconds` | int | `60` | — | Memory loop cadence. | `config_subsystems.go:152` |
| `maintenance_interval_seconds` | int | `60` | — | Maintenance loop cadence. | `config_subsystems.go:154` |
| `session_interval_seconds` | int | `60` | — | Session loop cadence. | `config_subsystems.go:156` |
| `discovery_interval_seconds` | int | `300` | — | Discovery loop cadence. | `config_subsystems.go:158` |

## `[circuit_breaker]` — CircuitBreakerConfig (`config_types.go:398`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `threshold` | int | `3` | — | How many consecutive provider failures trip the breaker open. | `config_types.go:400` |
| `window_seconds` | int | `60` | — | Rolling window over which failures are counted toward the threshold. | `config_types.go:402` |
| `cooldown_seconds` | int | `60` | — | Initial wait before an open breaker retries the provider. | `config_types.go:404` |
| `max_cooldown_seconds` | int | `900` | — | Caps the backoff so a breaker cannot wait indefinitely before re-probing. | `config_types.go:406` |

## `[self_funding]` — SelfFundingConfig (`config_types.go:420`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `tax.enabled` | bool | `false` | — | Turns on the self-funding tax that diverts a share of revenue. | `config_types.go:412` |
| `tax.rate` | float64 | `0` | — | Fraction of revenue diverted to the destination wallet (with enabled). | `config_types.go:414` |
| `tax.destination_wallet` | string | `unset` | — | Receives the diverted share (with enabled). | `config_types.go:416` |

## `[yield]` — YieldConfig (`config_types.go:425`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `enabled` | bool | `false` | — | Enables DeFi yield. | `config_types.go:427` |
| `protocol` | string | `"aave"` | aave | Yield protocol. | `config_types.go:429` |
| `chain` | string | `"base"` | base | Yield chain. | `config_types.go:431` |
| `min_deposit` | float64 | `50` | — | Min deposit. | `config_types.go:433` |
| `withdrawal_threshold` | float64 | `30` | — | Withdrawal threshold. | `config_types.go:435` |
| `chain_rpc_url` | string | `unset` | — | Yield chain RPC. | `config_types.go:437` |
| `pool_address` | string | `unset` | — | Aave pool address. | `config_types.go:439` |
| `usdc_address` | string | `unset` | — | USDC contract. | `config_types.go:441` |
| `atoken_address` | string | `unset` | — | AToken contract. | `config_types.go:443` |

## `[a2a]` — A2AConfig (`config_types.go:447`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `enabled` | bool | `true` | — | Agent-to-agent protocol. | `config_types.go:449` |
| `max_message_size` | int | `65536` | — | Max A2A message bytes. | `config_types.go:451` |
| `rate_limit_per_peer` | int | `10` | — | Per-peer rate limit. | `config_types.go:453` |
| `session_timeout_seconds` | int | `3600` | — | A2A session timeout. | `config_types.go:455` |
| `require_on_chain_identity` | bool | `true` | — | Requires on-chain identity. | `config_types.go:457` |
| `nonce_ttl_seconds` | int | `7200` | — | Nonce TTL. | `config_types.go:459` |

## `[context]` — ContextConfig (`config_subsystems.go:357`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `max_tokens` | int | `128000` | — | Context-window token ceiling. | `config_subsystems.go:359` |
| `soft_trim_ratio` | float64 | `0.8` | — | Soft-trim trigger ratio. | `config_subsystems.go:361` |
| `hard_clear_ratio` | float64 | `0.95` | — | Hard-clear trigger ratio. | `config_subsystems.go:363` |
| `preserve_recent` | int | `10` | — | Recent turns preserved on trim. | `config_subsystems.go:365` |
| `checkpoint_enabled` | bool | `false` | — | Enables context checkpoints. (gates interval) | `config_subsystems.go:367` |
| `checkpoint_interval_turns` | int | `10` | — | Turns between checkpoints. (with `enabled`) | `config_subsystems.go:369` |

## `[browser]` — BrowserConfig (`config_subsystems.go:210`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `enabled` | bool | `false` | — | Opts the instance into the managed browser runtime: the native web-actuation tools (browser_navigate/read_page/screenshot/click/type/evaluate) and the /api/browser/* mutating routes light up only when this is true. Default false — the runtime attaches to an operator-launched Chrome over CDP, so it is opt-in rather than started on every daemon. | `config_subsystems.go:216` |
| `mode` | string | `unset` | — | CODE-ENFORCED web-actuation posture: "shadow" (plan-only: read/observe run, all actuation is refused and staged — the DEFAULT), "assisted" (actuate, but the irreversible action is gated for approval), or "autonomous" (actuate freely, still subject to [approvals]). Empty or unknown FAIL-CLOSES to shadow — an unconfigured instance never auto-actuates. | `config_subsystems.go:221` |
| `cdp_port` | int | `9222` | — | Chrome DevTools Protocol port. (with `enabled`) | `config_subsystems.go:223` |
| `timeout_seconds` | int | `30` | — | Browser op timeout. (with `enabled`) | `config_subsystems.go:225` |
| `profile_dir` | string | `unset` | — | Chrome profile dir. (with `enabled`) | `config_subsystems.go:227` |
| `executable_path` | string | `unset` | — | Chrome executable. (with `enabled`) | `config_subsystems.go:229` |
| `backend` | string | `"native_cdp"` | — | Browser backend. (with `enabled`) | `config_subsystems.go:231` |
| `carbonyl_path` | string | `unset` | — | Carbonyl binary path. (with `backend=carbonyl`) | `config_subsystems.go:233` |
| `carbonyl_args` | string | `unset` | — | Carbonyl args. (with `carbonyl`) | `config_subsystems.go:235` |
| `headless` | bool | `true` | — | Headless mode. (with `enabled`) | `config_subsystems.go:237` |
| `require_observed_navigation` | bool | `true` | — | Read-first navigation contract (default true): browser_navigate refuses a URL the agent has not observed on a page it read — permitting a site's first entry and any link it can see, but rejecting a fabricated deep URL — so a model that ignores the read-first shaping cannot guess its way around the page. Set false to allow free-form navigation. | `config_subsystems.go:242` |
| `receipt_retention_max_count` | int | `0` | — | Bounds how many actuation-receipt screenshots (<workspace>/receipts) are kept; the oldest beyond it are pruned. A receipt is the durable proof of an autonomous real-world action, so the retention window IS the audit-evidence window — do not leave it an undocumented ~4-day default an operator never chose. 0 uses DefaultReceiptRetentionMaxCount; a negative value disables pruning (keep everything — the operator owns their disk). | `config_subsystems.go:248` |

## `[daemon]` — DaemonConfig (`config_subsystems.go:349`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `auto_restart` | bool | `false` | — | Relaunches the daemon after an unexpected exit. | `config_subsystems.go:351` |
| `pid_file` | string | `unset` | — | Where the daemon writes its process id (tilde-expanded). | `config_subsystems.go:353` |

## `[update]` — UpdateConfig (`config_subsystems.go:329`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `enabled` | bool | `true` | — | Turns on automatic update checks. | `config_subsystems.go:331` |
| `check_interval_hours` | int | `24` | — | How often an update check runs (with enabled). | `config_subsystems.go:333` |
| `registries` | []string | `[]` | — | catalog sources; default: ["https://roboticus.ai/registry"] | `config_subsystems.go:334` |

## `[tier_adapt]` — TierAdaptConfig (`config_subsystems.go:286`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `enabled` | bool | `false` | — | Adaptive model tiering. | `config_subsystems.go:288` |
| `t1_strip_system` | bool | `false` | — | Strips the system prompt on T1. | `config_subsystems.go:290` |
| `t1_condense_turns` | bool | `false` | — | Condenses turns on T1. | `config_subsystems.go:292` |
| `t2_default_preamble` | string | `"Be concise and direct. Focus on accuracy."` | — | T2 default preamble. | `config_subsystems.go:294` |
| `t3_t4_passthrough` | bool | `true` | — | Passthrough on T3/T4. | `config_subsystems.go:296` |

## `[personality]` — PersonalityConfig (`config_subsystems.go:276`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `os_path` | string | `unset` | — | Agent's base personality file (tilde-expanded). | `config_subsystems.go:278` |
| `firmware_path` | string | `unset` | — | Operator-authored behavioural rules file layered over the base personality (tilde-expanded). | `config_subsystems.go:280` |
| `operator_path` | string | `unset` | — | Operator-profile file describing who the agent works for (tilde-expanded). | `config_subsystems.go:282` |

## `[digest]` — DigestConfig (`config_subsystems.go:116`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `enabled` | bool | `true` | — | Turns on conversation digests. | `config_subsystems.go:118` |
| `min_turns` | int | `3` | — | How many turns must accumulate before a digest is produced (with enabled). | `config_subsystems.go:120` |
| `max_tokens` | int | `512` | — | Caps the size of a generated digest (with enabled). | `config_subsystems.go:122` |
| `decay_half_life_days` | float64 | `7` | — | Half-life used to age older material out of a digest's weighting (with enabled). | `config_subsystems.go:124` |

## `[compaction]` — CompactionConfig (`config_subsystems.go:136`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `use_digest` | bool | `true` | — | Compacts history into a rolling digest instead of dropping oldest turns. | `config_subsystems.go:138` |

## `[learning]` — LearningConfig (`config_subsystems.go:96`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `enabled` | bool | `true` | — | Pattern learning. | `config_subsystems.go:98` |
| `min_sequence_length` | int | `3` | — | Min sequence length to learn. | `config_subsystems.go:100` |
| `min_success_ratio` | float64 | `0.7` | — | Min success ratio to promote. | `config_subsystems.go:102` |
| `priority_boost_on_success` | int | `5` | — | Priority boost on success. | `config_subsystems.go:104` |
| `priority_decay_on_failure` | int | `10` | — | Priority decay on failure (2:1 asymmetry). | `config_subsystems.go:106` |
| `max_learned_skills` | int | `100` | — | Cap on learned skills. | `config_subsystems.go:108` |
| `stale_procedural_days` | int | `30` | — | Stale-procedural age. | `config_subsystems.go:110` |
| `dead_skill_priority_threshold` | int | `0` | — | Priority below which a skill is dead. | `config_subsystems.go:112` |

## `[multimodal]` — MultimodalConfig (`config_subsystems.go:32`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `vision_enabled` | bool | `false` | — | Enables vision input. | `config_subsystems.go:34` |
| `audio_enabled` | bool | `false` | — | Enables audio input. | `config_subsystems.go:36` |
| `max_image_size_bytes` | int64 | `10485760` | — | Max image size. | `config_subsystems.go:38` |
| `max_audio_size_bytes` | int64 | `26214400` | — | Max audio size. | `config_subsystems.go:40` |
| `max_video_size_bytes` | int64 | `52428800` | — | Max video size. | `config_subsystems.go:42` |
| `max_document_size_bytes` | int64 | `52428800` | — | Max document size. | `config_subsystems.go:44` |
| `vision_model` | string | `unset` | — | Vision model. (with `vision`) | `config_subsystems.go:46` |
| `transcription_model` | string | `unset` | — | Transcription model. (with `audio`) | `config_subsystems.go:48` |
| `auto_transcribe_audio` | bool | `false` | — | Auto-transcribe audio. (with `audio`) | `config_subsystems.go:50` |
| `auto_describe_images` | bool | `false` | — | Auto-describe images. (with `vision`) | `config_subsystems.go:52` |

## `[voice]` — VoiceRuntimeConfig (`config_channels.go:139`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `enabled` | bool | `false` | — | Enables runtime voice I/O. | `config_channels.go:141` |
| `stt_backend` | string | `"openai"` | — | STT backend. | `config_channels.go:143` |
| `tts_backend` | string | `"openai"` | — | TTS backend. | `config_channels.go:145` |
| `stt_model` | string | `"whisper-large-v3"` | — | STT model. | `config_channels.go:147` |
| `tts_model` | string | `"tts-1"` | — | TTS model. | `config_channels.go:149` |
| `tts_voice` | string | `"alloy"` | — | TTS voice. | `config_channels.go:151` |
| `tts_path` | string | `unset` | — | Local TTS binary path. | `config_channels.go:153` |
| `api_base_url` | string | `"https://api.openai.com/v1"` | — | Voice API base URL. | `config_channels.go:155` |
| `whisper_path` | string | `unset` | — | Whisper.cpp binary. | `config_channels.go:157` |
| `whisper_model_path` | string | `unset` | — | Whisper model file. | `config_channels.go:159` |
| `ffmpeg_path` | string | `unset` | — | Ffmpeg binary. | `config_channels.go:161` |
| `input_device_id` | string | `unset` | — | Input device. | `config_channels.go:163` |
| `output_device_id` | string | `unset` | — | Output device. | `config_channels.go:165` |
| `sample_rate` | int | `16000` | — | Sample rate. | `config_channels.go:167` |
| `min_confidence` | float64 | `0` | — | Min STT confidence. | `config_channels.go:169` |

## `[camera]` — CameraConfig (`config_subsystems.go:58`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `enabled` | bool | `false` | — | Enables runtime camera capture. | `config_subsystems.go:60` |
| `default_provider` | string | `"runtime"` | — | Capture provider. | `config_subsystems.go:62` |
| `default_device_id` | string | `unset` | — | Default camera device. | `config_subsystems.go:64` |
| `require_consent` | bool | `true` | — | Requires consent per capture. | `config_subsystems.go:66` |
| `max_capture_bytes` | int64 | `10485760` | — | Max capture size. | `config_subsystems.go:68` |
| `default_retention` | string | `"ephemeral"` | — | Frame retention policy. | `config_subsystems.go:70` |

## `[knowledge]` — KnowledgeConfig (`config_subsystems.go:162`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `sources_dir` | string | `unset` | — | Directory holding knowledge sources (tilde-expanded). | `config_subsystems.go:164` |
| `enabled` | bool | `false` | — | Turns on the knowledge-source ingestion subsystem. | `config_subsystems.go:166` |
| `sources[].name` | string | `unset` | — | Identifies this knowledge source. | `config_subsystems.go:173` |
| `sources[].source_type` | string | `unset` | — | "file", "url", "directory" | `config_subsystems.go:174` |
| `sources[].path` | string | `unset` | — | Local filesystem path to ingest. Mutually exclusive with url. | `config_subsystems.go:176` |
| `sources[].url` | string | `unset` | — | Remote source to ingest. Mutually exclusive with path. | `config_subsystems.go:178` |
| `sources[].max_chunks` | int | `0` | — | Caps how many chunks this source contributes to the index. | `config_subsystems.go:180` |

## `[workspace]` — WorkspaceCfg (`config_subsystems.go:184`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `indexing_enabled` | bool | `false` | — | Enables workspace indexing. | `config_subsystems.go:186` |
| `soul_versioning` | bool | `false` | — | Versions the soul/identity. (no consumer found in scan (A-4)) | `config_subsystems.go:188` |
| `index_on_start` | bool | `false` | — | Indexes the workspace on daemon start. (no consumer found in scan (A-4)) | `config_subsystems.go:190` |
| `watch_for_changes` | bool | `false` | — | Watches the workspace for changes. (no consumer found in scan (A-4)) | `config_subsystems.go:192` |

## `[devices]` — DeviceConfig (`config_subsystems.go:373`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `pairing_enabled` | bool | `false` | — | Allows new devices to pair with this agent. | `config_subsystems.go:375` |

## `[discovery]` — DiscoveryConfig (`config_subsystems.go:379`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `mdns_enabled` | bool | `false` | — | Advertises and discovers peers on the local network over mDNS. | `config_subsystems.go:381` |

## `[obsidian]` — ObsidianConfig (`config_subsystems.go:196`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `vault_path` | string | `unset` | — | Obsidian vault (tilde-expanded; auto-detected from workspace when enabled + empty). (auto-adds to `security.allowed_paths`) | `config_subsystems.go:198` |
| `enabled` | bool | `false` | — | Enables Obsidian integration. (triggers auto-detect) | `config_subsystems.go:200` |
| `auto_detect_paths` | []string | `[]` | — | Extra vault-detection candidates. (with `enabled`) | `config_subsystems.go:202` |
| `sync_on_start` | bool | `false` | — | Sync on start. (with `enabled`) | `config_subsystems.go:204` |
| `auto_sync_interval_seconds` | int | `0` | — | Auto-sync interval. (with `enabled`) | `config_subsystems.go:206` |

## `[backups]` — BackupsConfig (`config_subsystems.go:385`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `enabled` | bool | `true` | — | Enables backups. | `config_subsystems.go:387` |
| `retention_days` | int | `30` | — | Backup retention. | `config_subsystems.go:389` |
| `max_count` | int | `24` | — | Max backups kept. | `config_subsystems.go:391` |
| `directory` | string | `unset` | — | Backup directory. | `config_subsystems.go:393` |
| `database_snapshot_interval_minutes` | int | `360` | — | DB snapshot cadence. | `config_subsystems.go:395` |
| `integrity_check_interval_minutes` | int | `60` | — | Integrity-check cadence. | `config_subsystems.go:397` |

## `[mechanic]` — MechanicConfig (`config_subsystems.go:445`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `quarantine_retention_days` | int | `30` | — | Quarantine retention before reclaim. | `config_subsystems.go:447` |
| `disk_db_snapshot_retention_count` | int | `0` | — | How many verified DB snapshots the disk domain keeps. 0 uses the code default. | `config_subsystems.go:456` |
| `disk_corrupt_forensic_retention_count` | int | `0` | — | Corruption-forensic set keep count. | `config_subsystems.go:458` |
| `disk_recovery_retention_count` | int | `0` | — | Recovery-snapshot dir keep count. | `config_subsystems.go:460` |
| `disk_adhoc_backup_retention_count` | int | `0` | — | Ad-hoc/hand-named backup keep count. | `config_subsystems.go:462` |

## `[context_budget]` — ContextBudgetConfig (`config_subsystems.go:501`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `l0` | int | `8000` | — | L0 tier token budget. | `config_subsystems.go:503` |
| `l1` | int | `8000` | — | L1 tier token budget. | `config_subsystems.go:505` |
| `l2` | int | `16000` | — | L2 tier token budget. | `config_subsystems.go:507` |
| `l3` | int | `32000` | — | L3 tier token budget. | `config_subsystems.go:509` |
| `channel_minimum` | string | `"L1"` | L0 \| L1 \| L2 \| L3 | Minimum tier for channels. | `config_subsystems.go:511` |
| `soul_max_context_pct` | float64 | `0.4` | — | Max fraction of context for soul/system prompt. | `config_subsystems.go:513` |
| `slow_route_budget` | int | `0` | — | Caps the TOTAL context budget on a slow local route (the bundled chat host and other local providers), where uncached prefill dominates latency: a generous ceiling that only bites when history is long, trimming deep history on high-tier turns while leaving normal short conversations untouched. The system prompt (soul cap) and memory are protected; history — selected last — absorbs the cut. 0 = the code default (DefaultSlowRouteContextBudget); set higher to trim less (more history) or lower to trim more (faster, less continuity). | `config_subsystems.go:521` |

## `[tool_search]` — ToolSearchConfig (`config_types.go:13`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `top_k` | int | `3` | — | Maximum number of tools kept after ranking, regardless of token budget. Rust default: 15. Zero falls back to the default. | `config_types.go:16` |
| `token_budget` | int | `4000` | — | Cumulative token cap for the selected tool set. Rust default: 4000. Zero falls back to the default. | `config_types.go:20` |
| `always_include` | []string | `3 entries` | — | Names tools pinned into the selected set regardless of score. Rust pins a 12-item operational-tools list at runtime (see crates/roboticus-pipeline/src/core/tool_prune.rs::always_include_operational_tools). Go pins only names that exist in Go's registry — pinning a name that isn't registered is a silent no-op and hides the intent. Go's default list is the functional analogue: memory recall primitives plus operational introspection tools. Names beyond Rust's list that exist in Go (e.g. get_subagent_status) are included because they serve the same purpose Rust's pinned tools serve — keeping memory + subagent/skill reach reachable at every turn regardless of the query. Empty list disables pinning entirely; the default list is applied when this field is unset. | `config_types.go:36` |

## `[web_tools]` — WebToolsConfig (`config_subsystems.go:260`)

| Key | Type | Default | Permitted | Purpose | Source |
|---|---|---|---|---|---|
| `web_search_enabled` | bool | `false` | — | Enables `web_search` tool. (requires `web_search_url`) | `config_subsystems.go:262` |
| `web_search_url` | string | `unset` | — | Search gateway. (with enabled) | `config_subsystems.go:264` |
| `web_search_api_key` | string | `unset` | — | Search API key. (with url) | `config_subsystems.go:266` |
| `http_fetch_enabled` | bool | `false` | — | Enables `http_fetch` tool. | `config_subsystems.go:268` |
| `ghola_enabled` | bool | `false` | — | Enables ghola tool. (with ghola_path) | `config_subsystems.go:270` |
| `ghola_path` | string | `unset` | — | Ghola binary. (with `ghola_enabled`) | `config_subsystems.go:272` |

## `disabled_bundled_providers` (`config.go:96`)

- Type: `[]string`; Default: `[]`. 

