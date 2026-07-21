# Roboticus Configuration Reference

This document is **generated from the Go config structs** in `internal/core`
(`config.go`, `config_types.go`, `config_subsystems.go`, `config_models.go`,
`config_channels.go`, `personality.go`, `agency_config.go`), with defaults from
`config_defaults.go` / `config_defaults_mechanic.go`, permitted values from
`config_enums.go` / `config_validation.go` / `config_validation_financial.go` /
`threat_ceiling.go`, and load-time healing from `config_loader.go`. It is the
**authoritative field-level reference** for `roboticus.toml`.

Every field carries a `toml:` tag; the TOML path here is that tag. `<name>` marks a
map/dynamic table key. Sections appear in top-level `Config` struct order
(`internal/core/config.go:33`).

Conventions used below:
- **duration-secs / -mins / -hours / -days** = an `int` interpreted as that time unit.
- **`0 = auto`** = the field is config-driven and `0` (or unset) resolves to a code default.
- **`unset`** default = no value in `DefaultConfig()`; Go zero value applies unless a resolver is noted.
- Defaults come from `DefaultConfig()` unless the field's own `Default*`/`Effective*` resolver is cited.

---

## `[agent]` — AgentConfig (`config_types.go:95`)

| Key | Type | Default | Permitted | Purpose | Dependencies |
|---|---|---|---|---|---|
| `name` | string | `"roboticus"` | free-form, non-empty | Agent display name. | Required (`validateAgent`). |
| `id` | string | `"roboticus-default"` | free-form, non-empty | Agent identity id. | Required (`validateAgent`). |
| `workspace` | string | `<dataDir>/workspace` | path | Agent workspace root (tilde-expanded). | none |
| `autonomy_max_react_turns` | int | `10` | `> 0` | Max ReAct turns per autonomous run. | Must be `> 0`. |
| `autonomy_max_turn_duration_seconds` | duration-secs | `90` | `> 0` | Per-turn wall-clock ceiling. | Must be `> 0`. |
| `log_level` | string | `"info"` | trace/debug/info/warn/warning/error/fatal (via `ParseLogLevel`; unknown → info) | Zerolog level. | none |
| `log_format` | string | `"console"` | `console` \| `json` | Log output format. | none |
| `delegation_enabled` | bool | `true` | — | Enable subagent delegation. | Gates delegation thresholds below. |
| `delegation_min_complexity` | float64 | `0.35` | free-form | Min task complexity to delegate. | with `delegation_enabled` |
| `delegation_min_utility_margin` | float64 | `0.15` | free-form | Min utility margin to delegate (Rust parity). | with `delegation_enabled` |
| `specialist_creation_requires_approval` | bool | `true` | — | Gate specialist-agent creation on approval. | none |
| `composition_policy` | string | `"propose"` | propose \| sequential \| parallel \| adaptive (`ValidCompositionPolicies`); empty→default | Multi-agent orchestration strategy. | none |
| `skill_creation_rigor` | string | `"validate"` | generate \| validate \| full; empty→default | Rigor of skill creation pipeline. | none |
| `output_validation_policy` | string | `"sample"` | strict \| sample \| off; empty→default | Output-validation policy. | gates `output_validation_sample_rate` |
| `output_validation_sample_rate` | float64 | `0.1` | free-form | Fraction of outputs validated under `sample`. | policy=sample |
| `max_output_retries` | int | `2` | free-form | Max output-revalidation retries. | none |
| `retirement_success_threshold` | float64 | `0.7` | free-form | Success ratio below which a specialist is retired. | with `retirement_min_delegations` |
| `retirement_min_delegations` | int | `10` | free-form | Min delegations before retirement eligibility. | with threshold |
| `grounding_judge_enabled` | bool | `true` | — | Enable grounding-judge adjudication. | gates model/timeout below |
| `grounding_judge_model` | string | unset | model spec | Model used for the grounding judge. | judge enabled |
| `grounding_judge_timeout_ms` | int (ms) | `15000` | free-form | Grounding-judge call timeout. | judge enabled |
| `home_location` | string | unset | free-form | Agent's default physical location; scheduler binds "current location" placeholders to it. | consumed by `internal/schedule/location_binding.go` |

---

## `[server]` — ServerConfig (`config_types.go:127`)

| Key | Type | Default | Permitted | Purpose | Dependencies |
|---|---|---|---|---|---|
| `port` | int | `18789` (`DefaultServerPort`) | 1–65535 | HTTP listen port. | validated range |
| `bind` | string | `"localhost"` (`DefaultServerBind`) | `localhost` or a valid IP | Bind address. | validated |
| `log_dir` | string | `<dataDir>/logs` | path | Log directory (tilde-expanded). | none |
| `cron_max_concurrency` | int | `8` | 1–16 | Max concurrent cron jobs. | validated range |
| `api_key` | string | unset | free-form | Dashboard/API bearer key; loopback is trusted when unset. | none |
| `log_max_days` | int (days) | `7` | free-form | Log-file retention. | none |
| `trusted_proxy_cidrs` | []string | unset | CIDRs | Proxies trusted for client-IP extraction. | none |
| `rate_limit_requests` | int | `100` | free-form | Global request budget per window. | with `rate_limit_window_secs` |
| `rate_limit_window_secs` | duration-secs | `60` | free-form | Global rate-limit window. | with above |
| `per_ip_rate_limit_requests` | int | `300` | free-form | Per-IP request budget per window. | none |
| `per_actor_rate_limit_requests` | int | `200` | free-form | Per-actor request budget per window. | none |

> Note: a separate top-level `[rate_limit]` section (AbuseConfig sibling) also exists — see below. The `[server]` rate-limit knobs and `[rate_limit]` are two distinct surfaces (audit finding A-6).

---

## `[database]` — DatabaseConfig (`config_types.go:142`)

| Key | Type | Default | Permitted | Purpose | Dependencies |
|---|---|---|---|---|---|
| `path` | string | `<dataDir>/roboticus.db` | path | SQLite DB path (tilde-expanded); also derives `InstanceDir`. | Required (`validateRequired`). |

---

## `[models]` — ModelsConfig (`config_models.go:4`)

| Key | Type | Default | Permitted | Purpose | Dependencies |
|---|---|---|---|---|---|
| `primary` | string | `"claude-sonnet-4-20250514"` | model spec | Primary model. Required. A `provider/model` spec whose provider is unknown is flagged as a dead ref (`config_dead_refs.go`). | Required (`validateRequired`). |
| `fallbacks` | []string | unset | model specs | Ordered fallback models. | dead-ref scanned |
| `policy.<model>` | map→ModelPolicyConfig | `{}` | see below | Per-model lifecycle policy. | none |
| `role_eligibility.<model>` | map→ModelRoleConfig | `{}` | see below | Per-model orchestrator/subagent eligibility. | none |
| `model_overrides.<model>` | map→ModelOverride | unset | see below | Per-model sampling/provider overrides. | none |
| `stream_by_default` | bool | `false` | — | Stream responses by default. | none |
| `timeouts.<model>` | map[string]int (secs) | unset | free-form | Per-model timeout override (via `ResolveModelTimeout`; 0→caller default). | none |
| `tool_blocklist` | []string | unset | tool names | Globally blocked tools. | none |
| `tool_allowlist` | []string | unset | tool names | Global tool allowlist. | none |

### `[models.routing]` — RoutingConfig (`config_models.go:197`)

| Key | Type | Default | Permitted | Purpose | Dependencies |
|---|---|---|---|---|---|
| `mode` | string | `"auto"` | primary \| fallback \| auto \| routed \| metascore; empty→default | Routing strategy. | validated |
| `confidence_threshold` | float64 | `0.9` | [0,1] | Confidence threshold for routing decisions. | validated |
| `estimated_output_tokens` | int | `500` | `>=1` if set | Output-length estimate for cost/latency. | validated |
| `accuracy_floor` | float64 | `0.5` | [0,1] | Min accuracy for a model to route. | with `accuracy_min_obs` |
| `accuracy_min_obs` | int | `5` | `> 0` when set | Min observations before accuracy gating. | validated |
| `latency_budget_fraction` | float64 | `1.0` | `>= 0` | Fraction of latency budget to spend. | validated |
| `cost_weight` | *float64 | unset (nil) | free-form | Cost weight in metascore (tri-state). | none |
| `cost_aware` | bool | `false` | — | Enable cost-aware routing. | none |
| `canary_fraction` | float64 | `0` | [0,1] | Fraction of traffic to canary model. | requires `canary_model` when > 0 |
| `canary_model` | string | unset | model spec | Canary model. | requires `canary_fraction` > 0; must not be in `blocked_models` |
| `blocked_models` | []string | unset | non-empty entries | Models excluded from routing. | entries non-empty |
| `per_provider_timeout_seconds` | duration-secs | `30` | `>= 5` | Per-provider attempt timeout. | validated |
| `max_fallback_attempts` | int | `6` | `>= 1` when set | Max fallback attempts per turn. | validated |
| `local_first` | bool | `true` | — | Prefer local providers first. | none |
| `profile` | *RoutingProfileData | unset | — | Persisted 6-axis metascore profile. | none |

`[models.routing.profile]` — RoutingProfileData (`config_models.go:217`): `efficacy`, `cost`, `availability`, `locality`, `confidence`, `speed` — all float64, default `0`, free-form; the lossless persisted metascore axes.

### `[models.tiered_inference]` — TieredInferenceConfig (`config_subsystems.go:218`)

| Key | Type | Default | Permitted | Purpose | Dependencies |
|---|---|---|---|---|---|
| `enabled` | bool | `false` | — | Confidence-based model escalation. | gates below |
| `confidence_floor` | float64 | `0.6` | free-form | Escalate below this confidence. | enabled |
| `escalation_latency_budget_ms` | int64 (ms) | `3000` | free-form | Latency budget for escalation. | enabled |

### `[models.local_chat_host]` — LocalChatHostConfig (`config_models.go:67`)

Bundled llama.cpp chat sidecar. Ctx-size bounds (code constants): floor `4096`, step `2048`, ceiling `16384` (`config_models.go:37`).

| Key | Type | Default | Permitted | Purpose | Dependencies |
|---|---|---|---|---|---|
| `enable` | bool | `false` | — | Turn the chat host on (NOT omitempty — marshaled explicitly so disable is real). | needs a chat GGUF to actually serve |
| `gguf` | GGUFSpecConfig | unset | — | Pinned chat model (operator seam), overrides package default. | with `enable` |
| `threads` | int | `0` (auto) | `0`=auto else clamped [1, logical cores] | llama.cpp `--threads`. | enable |
| `ctx_size` | int | `0` (auto) | `0`=auto (RAM-scaled, see `DeriveLocalChatHostCtxSize`) | llama.cpp `--ctx-size`. | enable |
| `batch_size` | int | `0` (auto) | `0`=auto | llama.cpp `--batch-size`. | enable |
| `ubatch_size` | int | `0` (auto) | `0`=auto | llama.cpp `--ubatch-size`. | enable |
| `gpu_layers` | int | `0` (auto) | `0`=auto (llama.cpp default full offload), N caps offload | llama.cpp `--n-gpu-layers`. | enable |
| `flash_attn` | *bool | nil (auto: on for macOS Metal only) | true/false/nil | llama.cpp `--flash-attn`. | enable |
| `reasoning_budget` | int | `0` (auto) | `0`=auto, `-1`=unlimited, N=cap | Max thinking tokens for hybrid thinking models. | enable |
| `repeat_penalty` | float64 | `0` (auto) | `0`=auto, `1.0`=off, `>1`=stronger | Default token-repetition penalty. | enable |
| `enable_constrained_caller` | *bool | nil (default-on) | true/false/nil | LittleLamb grammar-forced tool caller. | active only when `enable=true` (`ConstrainedCallerActive`) |

`[models.local_chat_host.gguf]` — GGUFSpecConfig (`config_models.go:151`): `repo`, `revision` (immutable commit SHA), `file`, `sha256` (lowercase hex), `size` (int64 bytes), `url` (explicit download URL override). All default unset.

### `[models.policy.<model>]` — ModelPolicyConfig (`config_models.go:175`)
`state` (string), `primary_reason_code`, `reason_codes` ([]string), `human_reason`, `evidence_refs` ([]string), `source` — model lifecycle state + rationale. All default unset/zero. Free-form (validator does not enum-check).

### `[models.role_eligibility.<model>]` — ModelRoleConfig (`config_models.go:167`)
`orchestrator` (bool), `subagent` (bool), `reason` (string) — controls whether a model may serve as operator-facing orchestrator, bounded subagent, or both.

### `[models.model_overrides.<model>]` — ModelOverride (`config_models.go:290`)
`max_tokens` (int), `temperature` (float64), `top_p` (float64), `provider` (string), `timeout_seconds` (int) — per-model sampling/provider/timeout overrides. All default unset/zero.

---

## `[providers.<name>]` — ProviderConfig (`config_models.go:227`)

Map keyed by provider name; default `{}` (bundled providers merged in at load via `MergeBundledProviders`, provider-pack via `MergeProviderPackFromFile`; operator entries win, then pack, then embedded).

| Key | Type | Default | Permitted | Purpose | Dependencies |
|---|---|---|---|---|---|
| `url` | string | unset (bundled-filled) | URL | Provider base URL. | none |
| `tier` | string | unset (bundled-filled) | free-form | Provider tier label. | none |
| `format` | string | unset | wire format | Wire-format id (e.g. openai-compat). | none |
| `chat_path` | string | unset | path | Chat-completions endpoint path. | none |
| `balance_path` | string | unset | path | Remaining-credit endpoint; enables `provider balance`. | none |
| `embedding_path` | string | unset | path | Embedding endpoint path. | none |
| `embedding_model` | string | unset | model | Embedding model id. | none |
| `embedding_dimensions` | int | `0` | free-form | Embedding vector dimensions. | none |
| `is_local` | bool | `false` | — | Marks a local provider (timeout/routing implications). | none |
| `x402_enabled` | bool | `false` | — | Opt into x402 micropayment-on-402. OFF by default: a keyed provider's 402 means "out of credits", not "pay via x402". | wallet/x402 path |
| `cost_per_input_token` | float64 | `0` | free-form | Input-token cost (cost-aware routing). | none |
| `cost_per_output_token` | float64 | `0` | free-form | Output-token cost. | none |
| `auth_header` | string | unset | header name | Auth header name override. | none |
| `extra_headers.<k>` | map[string]string | unset | — | Extra request headers. | none |
| `tpm_limit` | uint64 | `0` | free-form | Tokens-per-minute limit. | none |
| `rpm_limit` | uint64 | `0` | free-form | Requests-per-minute limit. | none |
| `auth_mode` | string | unset | free-form | Auth mode (e.g. oauth). | may pair with oauth fields |
| `oauth_client_id` | string | unset | — | OAuth client id. | auth_mode |
| `oauth_redirect_uri` | string | unset | — | OAuth redirect URI. | auth_mode |
| `api_key_ref` | string | unset | keystore ref | Keystore reference for the API key (keys never in TOML/env). | none |
| `timeout_seconds` | duration-secs | `0` | free-form | Per-provider timeout. | none |
| `behavior` | ProviderBehavior | unset | — | Provider wire-format deviations. | none |

`[providers.<name>.behavior]` — ProviderBehavior (`config_models.go:265`), all tri-state `*bool` (nil=off): `require_reasoning_content_for_tool_calls`, `reject_image_content`, `reject_required_tool_choice`.

## `providers_file` (top-level, `config.go:41`)
string, default `<dataDir>/providers.toml`. Path to refreshable provider metadata pack. Operator config > pack > embedded defaults.

---

## `[memory]` — MemoryConfig (`config_types.go:155`)

Budgets are percentages that must sum to **100 (±0.01)** (`validateMemory`).

| Key | Type | Default | Permitted | Purpose | Dependencies |
|---|---|---|---|---|---|
| `working_budget` | float64 | `30` | budgets sum to 100 | Working-memory budget %. | sum invariant |
| `working_budget_pct` | float64 | unset | — | Alias; when non-zero, overwrites `working_budget` at load (`config_loader.go:96`). | overrides `working_budget` |
| `episodic_budget` | float64 | `25` | — | Episodic budget %. | sum invariant |
| `semantic_budget` | float64 | `20` | — | Semantic budget %. | sum invariant |
| `procedural_budget` | float64 | `15` | — | Procedural budget %. | sum invariant |
| `relationship_budget` | float64 | `10` | — | Relationship budget %. | sum invariant |
| `embedding_provider` | string | unset | provider name | Legacy embedder provider selection. | see `embedding_engine` resolution |
| `embedding_model` | string | unset | model | Embedding model. | none |
| `embedding_engine` | string | unset | `bundled` \| any other→provider path | Embedder backend. Unset resolves via `EffectiveEmbeddingEngine`: **bundled is the standing default**; a set-but-unresolved provider (e.g. legacy `llama-cpp`) also maps to bundled. | interacts with `embedding_provider` |
| `expected_embedder_runtime` | string | `""` (check disabled) | version string | Legacy Ollama runtime-version pin (decommissioned as default v1.2.0). | consumed only by `cmd/models/embedder_check.go` for own-Ollama path |
| `hybrid_weight_override` | float64 | `0` (adaptive) | `0`=adaptive, `>0`=manual | Hybrid lexical/semantic weight. | none |
| `decay_half_life_days` | float64 (days) | `7.0` | free-form | Memory decay half-life. | none |
| `similarity_threshold` | float64 | `0` | free-form | Similarity cutoff. | none |
| `vector_index_threshold` | int | `1000` | free-form | Corpus size for HNSW promotion. | none |
| `reranker_min_score` | float64 | `0.1` | free-form | Discard evidence below this. | none |
| `reranker_authority_boost` | float64 | `1.5` | free-form | Canonical-source multiplier. | none |
| `reranker_recency_penalty` | float64 | `0.8` | free-form | Old-entry multiplier. | none |
| `reranker_collapse_spread` | float64 | `0.05` | free-form | Spread below which collapse is detected. | none |
| `llm_reranker_enabled` | bool | `false` | — | Enable LLM reranker. | gates below |
| `llm_reranker_min_candidates` | int | `5` | free-form | Min candidates to invoke LLM reranker. | enabled |
| `llm_reranker_max_candidates` | int | `8` | free-form | Max candidates to LLM reranker. | enabled |
| `llm_reranker_keep_top` | int | `5` | free-form | Keep-top after reranking. | enabled |
| `llm_reranker_model` | string | unset | model | LLM reranker model. | enabled |
| `embedding_backfill_batch` | int | `0` (built-in default) | free-form | Cap re-embeds per consolidation cycle. | none |

---

## `[cache]` — CacheConfig (`config_types.go:202`)

| Key | Type | Default | Permitted | Purpose | Dependencies |
|---|---|---|---|---|---|
| `prompt_compression` | bool | `false` | — | Enable prompt compression. | with target ratio |
| `compression_target_ratio` | float64 | `0.5` | free-form | Target compression ratio. | with above |

(The semantic response cache this section once configured was removed in v1.1.1; the section name is retained.)

---

## `[treasury]` — TreasuryConfig (`config_types.go:208`)

All monetary; validated non-negative except `per_payment_cap` (> 0).

| Key | Type | Default | Permitted | Purpose | Dependencies |
|---|---|---|---|---|---|
| `daily_cap` | float64 | `2000.0` | `>= 0` | Daily spend cap (Go alias mirroring `daily_transfer_limit`). | none |
| `per_payment_cap` | float64 | `100.0` | `> 0` | Per-payment cap. | validated |
| `transfer_limit` | float64 | `500.0` | `>= 0` | Transfer limit (Go alias mirroring `hourly_transfer_limit`). | no consumer found in scan |
| `minimum_reserve` | float64 | `5.0` | `>= 0` | Minimum wallet reserve. | none |
| `hourly_transfer_limit` | float64 | `500.0` | free-form | Hourly transfer limit. | none |
| `daily_transfer_limit` | float64 | `2000.0` | free-form | Daily transfer limit. | none |
| `daily_inference_budget` | float64 | `50.0` | free-form | Daily inference spend budget. | none |
| `revenue_swap` | RevenueSwapConfig | — | — | Revenue-swap execution settings. | none |

`[treasury.revenue_swap]` — RevenueSwapConfig (`config_subsystems.go:225`): `target_symbol` (default `"USDC"`), `default_chain` (default `"ETH"`), `chains` ([]RevenueSwapChainConfig).
`[[treasury.revenue_swap.chains]]` — RevenueSwapChainConfig (`config_subsystems.go:232`): `chain`, `target_contract_address`, `swap_contract_address` (optional).

---

## `[channels]` — ChannelsConfig (`config_channels.go:6`)

| Key | Type | Default | Permitted | Purpose | Dependencies |
|---|---|---|---|---|---|
| `startup_announcements` | []string | unset | channel names | Channels to announce online on daemon start; empty disables. | referenced channels must be configured |

Per-channel sub-tables are pointers (absent = disabled):

### `[channels.telegram]` — TelegramConfig (`config_channels.go:24`)
`enabled` (bool), `token_ref` (keystore ref), `allowed_chat_ids` ([]int64), `poll_timeout_seconds` (int), `webhook_mode` (bool), `webhook_path` (string), `webhook_secret` (string).

### `[channels.whatsapp]` — WhatsAppConfig (`config_channels.go:36`)
`enabled` (bool), `token_ref`, `phone_number_id`, `verify_token`, `allowed_numbers` ([]string), `app_secret`, `allow_unsigned_webhooks` (bool, default false — INSECURE dev opt-out; validation fails closed without `app_secret`).

### `[channels.discord]` — DiscordConfig (`config_channels.go:50`)
`enabled` (bool), `token_ref`, `application_id`, `allowed_guild_ids` ([]string).

### `[channels.signal]` — SignalConfig (`config_channels.go:59`)
`enabled` (bool), `phone_number`, `daemon_url`, `allowed_numbers` ([]string).

### `[channels.email]` — EmailConfig (`config_channels.go:67`)

| Key | Type | Default | Permitted | Purpose | Dependencies |
|---|---|---|---|---|---|
| `enabled` | bool | `false` | — | Enable email channel. | none |
| `imap_host` | string | unset | host | IMAP host. | none |
| `imap_port` | int | `0` | free-form | IMAP port. | none |
| `imap_security` | string | unset | `""`/auto/tls/plain/starttls | IMAP transport security. | validated when email set |
| `pop3_host` | string | unset | host | POP3 host. | none |
| `pop3_port` | int | `0` | free-form | POP3 port. | none |
| `pop3_security` | string | unset | auto/tls/plain/starttls | POP3 transport security. | validated when email set |
| `smtp_host` | string | unset | host | SMTP host. | none |
| `smtp_port` | int | `0` | free-form | SMTP port. | none |
| `smtp_security` | string | unset | auto/tls/plain/starttls | SMTP transport security. | validated when email set |
| `username` | string | unset | — | Mailbox username (password from keystore). | none |
| `from_address` | string | unset | email | From address. | none |
| `allowed_senders` | []string | unset | emails | Sender allowlist. | none |
| `poll_interval_seconds` | duration-secs | `0` | free-form | Mailbox poll interval. | none |
| `oauth2_token_env` | string | unset | env name | OAuth2 token env var. | with `use_oauth2` |
| `use_oauth2` | bool | `false` | — | Use OAuth2 auth. | none |
| `imap_idle_enabled` | bool | `false` | — | Use IMAP IDLE push. | none |

### `[channels.voice]` — VoiceConfig (LEGACY, `config_channels.go:115`)
`enabled` (bool), `stt_backend`, `tts_backend`, `stt_model`, `tts_model`, `tts_voice`, `tts_path`, `whisper_path`, `whisper_model_path`. Superseded by top-level `[voice]` (VoiceRuntimeConfig) — audit finding A-2.

---

## `[security]` — SecurityConfig (`config_types.go:251`)

| Key | Type | Default | Permitted | Purpose | Dependencies |
|---|---|---|---|---|---|
| `allowed_paths` | []string | unset | paths | Filesystem allowlist (tilde-expanded; auto-augmented with vault + script paths in `NormalizePaths`). | none |
| `protected_paths` | []string | unset | paths | Never-writable paths. | none |
| `extra_protected_paths` | []string | unset | paths | Additional protected paths. | none |
| `interpreter_allow` | []string | unset | interpreters | Allowed script interpreters (top-level). | no consumer found in scan (see A-4; `skills.allowed_interpreters` is the wired knob) |
| `script_allowed_paths` | []string | unset | absolute paths | Script-accessible paths. | entries must be absolute (`validateSecurityPaths`); merged into `allowed_paths` |
| `threat_caution_ceiling` | string | unset (`External` at resolve) | External \| Peer \| SelfGenerated (must be below Operator) | Authority cap when a message is judged "caution". Load-time heal converges invalid/legacy values to `External`. | validated below-top; healed on load |
| `allowlist_authority` | string | `"Peer"` | External \| Peer \| SelfGenerated \| Operator \| Creator(alias) | Authority granted to allowlisted peers. | healed + validated |
| `trusted_authority` | string | `"Operator"` | same set | Authority granted via trusted-sender grant. | healed + validated |
| `api_authority` | string | `"Operator"` | same set | Authority granted to API/dashboard actors. | healed + validated |
| `sandbox_required` | bool | `false` | — | Require sandbox for confined children. | none |
| `script_fs_confinement` | bool | `false` | — | Confine scripts to workspace dir. | no consumer found in scan (A-4) |
| `trusted_sender_ids` | []string | unset | ids | Sender/chat IDs granted `trusted_authority`. | none |
| `operator_sender_ids` | []string | unset | ids | Sender/chat IDs that ARE the operator (top authority). | none |
| `filesystem` | FilesystemSecurityConfig | see below | — | Fine-grained filesystem access. | none |

### `[security.filesystem]` — FilesystemSecurityConfig (`config_types.go:487`)

| Key | Type | Default | Permitted | Purpose | Dependencies |
|---|---|---|---|---|---|
| `tool_allowed_paths` | []string | unset | paths | Paths tools may access. | none |
| `script_allowed_paths` | []string | unset | paths | Paths scripts may access. | none |
| `workspace_only` | bool | `true` | — | Confine FS access to workspace (`IsWorkspaceConfined`). | none |
| `deny_on_empty_allowlist` | bool | `true` | — | Empty allowlist denies all (fail-closed); false warns (fail-open, `WarnEmptyFilesystemAllowlistFailureOpen`). | none |

---

## `[skills]` — SkillsConfig (`config_subsystems.go:58`)

| Key | Type | Default | Permitted | Purpose | Dependencies |
|---|---|---|---|---|---|
| `directory` | string | unset (→ `<InstanceDir>/skills` via `SkillsDir`) | path | Skills directory (tilde-expanded). | none |
| `watch_mode` | bool | `true` | — | Watch skills dir for changes. | none |
| `script_timeout_seconds` | duration-secs | `30` | free-form | Per-script timeout. | none |
| `script_max_output_bytes` | int | `1048576` (1 MiB) | free-form | Max script stdout captured. | none |
| `allowed_interpreters` | []string | `[sh, bash, python3, node, ruby, perl, pwsh, gosh]` | interpreter names | Allowed script interpreters (WIRED). | none |
| `sandbox_env` | bool | `true` | — | Sandbox script environment. | none |
| `hot_reload` | bool | `true` | — | Hot-reload skills. | none |
| `script_max_memory_bytes` | int64 | `268435456` (256 MiB) | free-form | Per-script memory cap; overrides sandbox mem ceiling for scripts. | `ScriptSandboxConfig` |
| `workspace_dir` | string | unset | path | Script workspace dir override. | none |

---

## `[session]` — SessionConfig (`config_types.go:147`)

| Key | Type | Default | Permitted | Purpose | Dependencies |
|---|---|---|---|---|---|
| `scope_mode` | string | `"peer"` | agent \| peer \| group (`ValidSessionScopeModes`) | Session scoping. | validated |
| `ttl_seconds` | duration-secs | `86400` | free-form | Session TTL. | none |
| `reset_schedule` | string | unset | cron-like | Optional session reset schedule. | none |

---

## `[wallet]` — WalletConfig (`config_types.go:220`)

| Key | Type | Default | Permitted | Purpose | Dependencies |
|---|---|---|---|---|---|
| `path` | string | `<dataDir>/wallet.enc` | path | Encrypted wallet file (tilde-expanded). | none |
| `chain_id` | uint64 | `8453` (Base) | free-form | EVM chain id. | none |
| `rpc_url` | string | `"https://mainnet.base.org"` | http(s)/ws(s) URL with host | Chain RPC endpoint. | scheme+host validated (`validateWallet`) |
| `balance_poll_seconds` | duration-secs | `60` | `0`=disabled | Balance poll interval. | none |
| `usdc_address` | string | unset | address | USDC contract for x402 minimum-reserve gate; empty disables reserve gate. | x402 reserve gate |

---

## `[plugins]` — PluginsConfig (`config_types.go:233`)

| Key | Type | Default | Permitted | Purpose | Dependencies |
|---|---|---|---|---|---|
| `dir` | string | `<dataDir>/plugins` | path | Plugin directory (tilde-expanded). | none |
| `allow` | []string | unset | plugin names | Plugin allowlist. | none |
| `deny` | []string | unset | plugin names | Plugin denylist. | none |
| `strict_permissions` | bool | `true` | — | Enforce strict plugin permissions. | none |
| `catalog_url` | string | `"https://roboticus.ai/registry/plugins.json"` | URL | Plugin catalog URL. | none |

---

## `[apps]` — AppsConfig (`config_types.go:244`)

| Key | Type | Default | Permitted | Purpose | Dependencies |
|---|---|---|---|---|---|
| `source` | string | `DefaultAppsSourceURL` (roboticus-apps main.tar.gz) | archive URL or local dir | Installable-app package source. | none |

---

## `[approvals]` — ApprovalsConfig (`config_types.go:66`)

| Key | Type | Default | Permitted | Purpose | Dependencies |
|---|---|---|---|---|---|
| `enabled` | bool | `false` | — | Human-in-the-loop tool gating. | gates `async` |
| `gated_tools` | []string | unset | tool names | Tools requiring approval. | enabled |
| `blocked_tools` | []string | unset | tool names | Tools always blocked. | none |
| `timeout_seconds` | duration-secs | `300` | free-form | Approval wait timeout. | enabled |
| `async` | bool | `false` | — | Yield-resume approval instead of synchronous block. | requires `enabled` |

---

## `[abuse]` — AbuseConfig (`config_types.go:79`)

| Key | Type | Default | Permitted | Purpose | Dependencies |
|---|---|---|---|---|---|
| `enabled` | bool | `false` | — | Abuse tracking. | gates below |
| `window_minutes` | duration-mins | `0` | free-form | Tracking window. | enabled |
| `slowdown_threshold` | float64 | `0` | free-form | Score triggering slowdown. | enabled |
| `quarantine_threshold` | float64 | `0` | free-form | Score triggering quarantine. | enabled |

---

## `[rate_limit]` — RateLimitConfig (`config_types.go:87`)

| Key | Type | Default | Permitted | Purpose | Dependencies |
|---|---|---|---|---|---|
| `enabled` | bool | `false` | — | Per-IP HTTP rate limiting. | gates below |
| `requests_per_window` | int | `0` | free-form | Requests per window. | enabled |
| `window_seconds` | duration-secs | `0` | free-form | Window length. | enabled |

---

## `[agency]` — AgencyConfig (`agency_config.go:75`)

| Key | Type | Default | Permitted | Purpose | Dependencies |
|---|---|---|---|---|---|
| `enabled` | bool | `false` | — | Enable proactive-work discovery + autonomous exec. | none |
| `agency_level` | string | `"disabled"` | disabled \| conservative \| balanced \| proactive \| aggressive | Proactivity level. | validated (non-empty required) |
| `autonomy_level` | string | `"always_ask"` | always_ask \| ask_for_writes \| ask_for_sensitive_actions \| ask_only_on_policy_escalation \| never_ask_not_recommended | Autonomy/approval posture. | validated |
| `cadence_minutes` | duration-mins | `360` | `> 0` | Agency loop cadence. | validated |
| `max_concurrent_tasks` | int | `1` | 1–16 | Max concurrent agency tasks. | validated range |
| `cloud_token_daily_limit` | int | `0` | `>= 0` | Daily cloud-token budget for agency. | validated |
| `allowed_scopes` | []string | `[scheduler, tasks, memory]` | scheduler \| tasks \| memory \| relationship \| vault (`KnownAgencyScopes`) | Enabled provider scopes. `relationship`/`vault` valid but off by default. | each validated |
| `allowed_action_classes` | []string | `[observe, summarize, diagnose]` | observe \| summarize \| diagnose \| queue_scheduler_job (`KnownAgencyActionClasses`) | Emittable action classes; `queue_scheduler_job` has no executor (degraded to propose_only). | each validated |
| `quiet_hours_start` | string | unset | time | Quiet-hours start. | with end |
| `quiet_hours_end` | string | unset | time | Quiet-hours end. | with start |
| `notification_policy` | string | `"summary_only"` | summary_only \| every_action \| silent_audit | Notification policy. | validated |
| `decision_cooldown_minutes` | duration-mins | `30` | `0`=disabled | Suppress re-deciding same candidate within window. | none |
| `max_candidate_attempts` | int | `5` (`DefaultAgencyMaxCandidateAttempts`) | `0`=disabled | Park a candidate after N failed investigations. | none |
| `attempt_window_hours` | duration-hours | `24` | free-form | Attempt-counting window. | none |
| `park_retry_after_hours` | duration-hours | `168` | free-form | Parking horizon before reconsidering. | none |
| `prefer_local_model` | bool | `true` | — | Route autonomous turns to local model (cloud fallback); autonomous turns only. | none |

---

## `[mcp]` — MCPConfig (`config_types.go:40`)

`servers` = []MCPServerEntry (`config_types.go:45`):

| Key | Type | Default | Permitted | Purpose | Dependencies |
|---|---|---|---|---|---|
| `name` | string | — | — | Server name. | none |
| `transport` | string | — | `stdio` \| `sse` | Transport. | none |
| `command` | string | — | — | stdio command. | transport=stdio |
| `args` | []string | — | — | Command args. | stdio |
| `url` | string | — | URL | SSE URL. | transport=sse |
| `env` | map[string]string | — | — | Child env. | none |
| `enabled` | bool | `false` | — | Enable server. | none |
| `auth_token_env` | string | unset | env name | Auth-token env var. | none |
| `tool_allowlist` | []string | unset | tool names | Allowed tools from server. | none |
| `oauth` | bool | `false` | — | Server authorized via turnkey OAuth (`mcp auth`). | token in keystore |
| `oauth_client_id` | string | unset | — | Dynamically-registered client id. | oauth |
| `oauth_token_url` | string | unset | URL | Token refresh endpoint. | oauth |

---

## `[matrix]` — MatrixChannelConfig (`config_subsystems.go:471`)
`enabled` (bool), `homeserver_url`, `access_token_env`, `access_token`, `device_id`, `allowed_rooms` ([]string), `auto_join` (bool), `sync_timeout_seconds` (int), `e2ee_enabled` (bool), `device_store_path` (optional), `device_display_name`. All default zero/unset.

---

## `[sandbox]` — SandboxCfg (`config_subsystems.go:435`)

| Key | Type | Default | Permitted | Purpose | Dependencies |
|---|---|---|---|---|---|
| `enabled` | bool | `false` | — | OS-level process confinement. | gates applier |
| `max_memory_bytes` | int64 | `0` | free-form | Memory ceiling for confined children. | enabled |
| `allowed_paths` | []string | unset | paths | Extra writable roots under confinement. | enabled |

---

## `[retention]` — RetentionConfig (`config_subsystems.go:305`)

Educate-never-forbid: values below advisory floors are honored + logged (`educateRetentionWindows`); only `0` → class default.

| Key | Type | Default | Permitted | Purpose | Dependencies |
|---|---|---|---|---|---|
| `financial_days` | duration-days | `2555` (~7y) | `0`=default; below `365` warns | Bounds transactions/x402_payments/inference_costs. | none |
| `audit_days` | duration-days | `730` (~2y) | `0`=default; below `180` warns | Bounds authority/accountability trails. | none |
| `security_days` | duration-days | `365` (~1y) | `0`=default; below `90` warns | Bounds abuse_events (security forensics). | none |

---

## `[sessions]` — SessionsConfig (`config_subsystems.go:327`)

| Key | Type | Default | Permitted | Purpose | Dependencies |
|---|---|---|---|---|---|
| `retention_days` | duration-days | `90` (`DefaultSessionRetentionDays`) | `0`=default; floored at `30` (`SessionRetentionMinDays`) | Dormant-conversation retention before reaper deletes it. | none |

---

## `[classifier]` — ClassifierConfig (`config_subsystems.go:442`)
`enabled` (bool, default false), `confidence_threshold` (float64, default 0).

## `[planner]` — PlannerConfig (`config_subsystems.go:448`)
`enabled` (bool, default false).

## `[themes]` — ThemesConfig (`config_subsystems.go:453`)
`catalog_url` (string, default `"https://roboticus.ai/registry/themes.json"`).

## `[dkim]` — DKIMConfig (`config_subsystems.go:458`)
`enabled` (bool, default false), `require_valid` (bool, default false).

## `[cors]` — CORSConfig (`config_subsystems.go:464`)
`allowed_origins` ([]string, default `[]` — same-origin only), `max_age_seconds` (int, default `3600`).

---

## `[revenue]` — RevenueConfig (`config_types.go:285`)

| Key | Type | Default | Permitted | Purpose | Dependencies |
|---|---|---|---|---|---|
| `enabled` | bool | `false` | — | Enable revenue settlement. | gates below |
| `tax_rate` | float64 | `0` | [0,1] when enabled | Revenue tax rate. | enabled |
| `destination_wallet` | string | unset | address | Settlement wallet. | required when enabled |

---

## `[heartbeat]` — HeartbeatConfig (`config_subsystems.go:106`)

| Key | Type | Default | Permitted | Purpose | Dependencies |
|---|---|---|---|---|---|
| `interval_seconds` | duration-secs | `60` | `>= 30` when set | Base heartbeat interval. | validated |
| `treasury_interval_seconds` | duration-secs | `300` | free-form | Treasury loop cadence. | none |
| `yield_interval_seconds` | duration-secs | `600` | free-form | Yield loop cadence. | none |
| `memory_interval_seconds` | duration-secs | `60` | free-form | Memory loop cadence. | none |
| `maintenance_interval_seconds` | duration-secs | `60` | free-form | Maintenance loop cadence. | none |
| `session_interval_seconds` | duration-secs | `60` | free-form | Session loop cadence. | none |
| `discovery_interval_seconds` | duration-secs | `300` | free-form | Discovery loop cadence. | none |

---

## `[circuit_breaker]` — CircuitBreakerConfig (`config_types.go:292`)
`threshold` (int, default `3`), `window_seconds` (default `60`), `cooldown_seconds` (default `60`), `max_cooldown_seconds` (default `900`).

## `[self_funding]` — SelfFundingConfig (`config_types.go:307`)
`[self_funding.tax]` — SelfFundingTaxConfig: `enabled` (bool, default false), `rate` (float64, default `0.0`), `destination_wallet` (string).

---

## `[yield]` — YieldConfig (`config_types.go:312`)

| Key | Type | Default | Permitted | Purpose | Dependencies |
|---|---|---|---|---|---|
| `enabled` | bool | `false` | — | Enable DeFi yield. | none |
| `protocol` | string | `"aave"` | `aave` only (`ValidYieldProtocols`; others roadmapped) | Yield protocol. | validated |
| `chain` | string | `"base"` | `base` only (`ValidYieldChains`) | Yield chain. | validated |
| `min_deposit` | float64 | `50.0` | free-form | Min deposit. | none |
| `withdrawal_threshold` | float64 | `30.0` | free-form | Withdrawal threshold. | none |
| `chain_rpc_url` | string | unset | URL | Yield chain RPC. | none |
| `pool_address` | string | unset | address | Aave pool address. | none |
| `usdc_address` | string | unset | address | USDC contract. | none |
| `atoken_address` | string | unset | address | aToken contract. | none |

---

## `[a2a]` — A2AConfig (`config_types.go:325`)

| Key | Type | Default | Permitted | Purpose | Dependencies |
|---|---|---|---|---|---|
| `enabled` | bool | `true` | — | Agent-to-agent protocol. | none |
| `max_message_size` | int | `65536` | free-form | Max A2A message bytes. | none |
| `rate_limit_per_peer` | int | `10` | free-form | Per-peer rate limit. | none |
| `session_timeout_seconds` | duration-secs | `3600` | free-form | A2A session timeout. | none |
| `require_on_chain_identity` | bool | `true` | — | Require on-chain identity. | none |
| `nonce_ttl_seconds` | duration-secs | `7200` | free-form | Nonce TTL. | none |

---

## `[context]` — ContextConfig (`config_subsystems.go:263`)

| Key | Type | Default | Permitted | Purpose | Dependencies |
|---|---|---|---|---|---|
| `max_tokens` | int | `128000` | free-form | Context-window token ceiling. | none |
| `soft_trim_ratio` | float64 | `0.8` | free-form | Soft-trim trigger ratio. | none |
| `hard_clear_ratio` | float64 | `0.95` | free-form | Hard-clear trigger ratio. | none |
| `preserve_recent` | int | `10` | free-form | Recent turns preserved on trim. | none |
| `checkpoint_enabled` | bool | `false` | — | Enable context checkpoints. | gates interval |
| `checkpoint_interval_turns` | int | `10` | free-form | Turns between checkpoints. | enabled |

---

## `[browser]` — BrowserConfig (`config_subsystems.go:150`)

| Key | Type | Default | Permitted | Purpose | Dependencies |
|---|---|---|---|---|---|
| `enabled` | bool | `false` | — | Opt into managed browser runtime + web-actuation tools/routes. | gates browser tools |
| `mode` | string | unset (→ shadow) | shadow \| assisted \| autonomous (empty/unknown → shadow, fail-closed) | Web-actuation posture. | `assisted`/`autonomous` still subject to `[approvals]` |
| `cdp_port` | int | `9222` | free-form | Chrome DevTools Protocol port. | enabled |
| `timeout_seconds` | duration-secs | `30` | free-form | Browser op timeout. | enabled |
| `profile_dir` | string | unset | path | Chrome profile dir. | enabled |
| `executable_path` | string | unset | path | Chrome executable. | enabled |
| `backend` | string | `"native_cdp"` (`DefaultBrowserBackend`) | free-form | Browser backend. | enabled |
| `carbonyl_path` | string | unset | path | Carbonyl binary path. | backend=carbonyl |
| `carbonyl_args` | string | unset | args | Carbonyl args. | carbonyl |
| `headless` | bool | `true` | — | Headless mode. | enabled |
| `require_observed_navigation` | bool | `true` | — | Read-first navigation contract; false allows free-form nav. | enabled |
| `receipt_retention_max_count` | int | `0` (→ `300`, `DefaultReceiptRetentionMaxCount`) | `0`=default, `<0`=keep all | Actuation-receipt screenshot retention. | enabled |

---

## `[daemon]` — DaemonConfig (`config_subsystems.go:257`)
`auto_restart` (bool, default false), `pid_file` (string, tilde-expanded).

## `[update]` — UpdateConfig (`config_subsystems.go:239`)
`enabled` (bool, default `true`), `check_interval_hours` (int, default `24`), `registries` ([]string; default via `EffectiveRegistries` → `["https://roboticus.ai/registry"]`).

---

## `[tier_adapt]` — TierAdaptConfig (`config_subsystems.go:209`)

| Key | Type | Default | Permitted | Purpose | Dependencies |
|---|---|---|---|---|---|
| `enabled` | bool | `false` | — | Adaptive model tiering. | none |
| `t1_strip_system` | bool | `false` | — | Strip system prompt on T1. | none |
| `t1_condense_turns` | bool | `false` | — | Condense turns on T1. | none |
| `t2_default_preamble` | string | `"Be concise and direct. Focus on accuracy."` | free-form | T2 default preamble. | none |
| `t3_t4_passthrough` | bool | `true` | — | Passthrough on T3/T4. | none |

> **Entire section: no consumer found in scan** (A-3). No runtime reader of `TierAdapt` fields found outside `internal/core` config/tests and the UI schema.

---

## `[personality]` — PersonalityConfig (`config_subsystems.go:202`)
`os_path`, `firmware_path`, `operator_path` — paths (tilde-expanded) to the personality files (OS.toml / FIRMWARE.toml / OPERATOR.toml). Their contents are separate structs — see Appendix A.

## `[digest]` — DigestConfig (`config_subsystems.go:83`)
`enabled` (bool, default `true`), `min_turns` (int, default `3`), `max_tokens` (int, default `512`), `decay_half_life_days` (float64, default `7.0`).

## `[compaction]` — CompactionConfig (`config_subsystems.go:99`)
`use_digest` (bool, default `true`) — enables live-turn digest consumption in `ContextBuilder.BuildRequest`. `validateCompaction` is currently a no-op.

---

## `[learning]` — LearningConfig (`config_subsystems.go:71`)

| Key | Type | Default | Permitted | Purpose | Dependencies |
|---|---|---|---|---|---|
| `enabled` | bool | `true` | — | Pattern learning. | none |
| `min_sequence_length` | int | `3` | free-form | Min sequence length to learn. | none |
| `min_success_ratio` | float64 | `0.7` | free-form | Min success ratio to promote. | none |
| `priority_boost_on_success` | int | `5` | free-form | Priority boost on success. | none |
| `priority_decay_on_failure` | int | `10` | free-form | Priority decay on failure (2:1 asymmetry). | none |
| `max_learned_skills` | int | `100` | free-form | Cap on learned skills. | none |
| `stale_procedural_days` | duration-days | `30` | free-form | Stale-procedural age. | none |
| `dead_skill_priority_threshold` | int | `0` | free-form | Priority below which a skill is dead. | none |

---

## `[multimodal]` — MultimodalConfig (`config_subsystems.go:32`)

| Key | Type | Default | Permitted | Purpose | Dependencies |
|---|---|---|---|---|---|
| `vision_enabled` | bool | `false` | — | Enable vision input. | none |
| `audio_enabled` | bool | `false` | — | Enable audio input. | none |
| `max_image_size_bytes` | int64 | `10485760` (10 MiB) | `>= 0` | Max image size. | validated |
| `max_audio_size_bytes` | int64 | `26214400` (25 MiB) | `>= 0` | Max audio size. | validated |
| `max_video_size_bytes` | int64 | `52428800` (50 MiB) | `>= 0` | Max video size. | validated |
| `max_document_size_bytes` | int64 | `52428800` (50 MiB) | `>= 0` | Max document size. | validated |
| `vision_model` | string | unset | model | Vision model. | vision |
| `transcription_model` | string | unset | model | Transcription model. | audio |
| `auto_transcribe_audio` | bool | `false` | — | Auto-transcribe audio. | audio |
| `auto_describe_images` | bool | `false` | — | Auto-describe images. | vision |

---

## `[voice]` — VoiceRuntimeConfig (`config_channels.go:95`)

| Key | Type | Default | Permitted | Purpose | Dependencies |
|---|---|---|---|---|---|
| `enabled` | bool | `false` | — | Enable runtime voice I/O. | none |
| `stt_backend` | string | `"openai"` | free-form | STT backend. | none |
| `tts_backend` | string | `"openai"` | free-form | TTS backend. | none |
| `stt_model` | string | `"whisper-large-v3"` | model | STT model. | none |
| `tts_model` | string | `"tts-1"` | model | TTS model. | none |
| `tts_voice` | string | `"alloy"` | voice | TTS voice. | none |
| `tts_path` | string | unset | path | Local TTS binary path. | none |
| `api_base_url` | string | `"https://api.openai.com/v1"` | URL | Voice API base URL. | none |
| `whisper_path` | string | unset | path | whisper.cpp binary. | none |
| `whisper_model_path` | string | unset | path | whisper model file. | none |
| `ffmpeg_path` | string | unset | path | ffmpeg binary. | none |
| `input_device_id` | string | unset | device | Input device. | none |
| `output_device_id` | string | unset | device | Output device. | none |
| `sample_rate` | int | `16000` | free-form | Sample rate. | none |
| `min_confidence` | float64 | `0.0` | free-form | Min STT confidence. | none |

---

## `[camera]` — CameraConfig (`config_subsystems.go:48`)

| Key | Type | Default | Permitted | Purpose | Dependencies |
|---|---|---|---|---|---|
| `enabled` | bool | `false` | — | Enable runtime camera capture. | none |
| `default_provider` | string | `"runtime"` | free-form | Capture provider. | none |
| `default_device_id` | string | unset | device | Default camera device. | none |
| `require_consent` | bool | `true` | — | Require consent per capture. | none |
| `max_capture_bytes` | int64 | `10485760` (10 MiB) | `> 0` | Max capture size. | validated `> 0` |
| `default_retention` | string | `"ephemeral"` | unknown \| ephemeral \| persisted \| redacted | Frame retention policy. | validated |

---

## `[knowledge]` — KnowledgeConfig (`config_subsystems.go:117`)
`sources_dir` (string, tilde-expanded), `enabled` (bool, default false), `sources` ([]KnowledgeSourceEntry).
`[[knowledge.sources]]` — KnowledgeSourceEntry (`config_subsystems.go:124`): `name`, `source_type` (file \| url \| directory), `path` (optional), `url` (optional), `max_chunks` (int).

## `[workspace]` — WorkspaceCfg (`config_subsystems.go:133`)

| Key | Type | Default | Permitted | Purpose | Dependencies |
|---|---|---|---|---|---|
| `indexing_enabled` | bool | `false` | — | Enable workspace indexing. | none |
| `soul_versioning` | bool | `false` | — | Version the soul/identity. | no consumer found in scan (A-4) |
| `index_on_start` | bool | `false` | — | Index on daemon start. | no consumer found in scan (A-4) |
| `watch_for_changes` | bool | `false` | — | Watch workspace for changes. | no consumer found in scan (A-4) |

## `[devices]` — DeviceConfig (`config_subsystems.go:273`)
`pairing_enabled` (bool, default false).

## `[discovery]` — DiscoveryConfig (`config_subsystems.go:278`)
`mdns_enabled` (bool, default false).

## `[obsidian]` — ObsidianConfig (`config_subsystems.go:141`)

| Key | Type | Default | Permitted | Purpose | Dependencies |
|---|---|---|---|---|---|
| `vault_path` | string | unset | path | Obsidian vault (tilde-expanded; auto-detected from workspace when enabled + empty). | auto-adds to `security.allowed_paths` |
| `enabled` | bool | `false` | — | Enable Obsidian integration. | triggers auto-detect |
| `auto_detect_paths` | []string | unset | paths | Extra vault-detection candidates. | enabled |
| `sync_on_start` | bool | `false` | — | Sync on start. | enabled |
| `auto_sync_interval_seconds` | duration-secs | `0` | free-form | Auto-sync interval. | enabled |

---

## `[backups]` — BackupsConfig (`config_subsystems.go:283`)

| Key | Type | Default | Permitted | Purpose | Dependencies |
|---|---|---|---|---|---|
| `enabled` | bool | `true` | — | Enable backups. | none |
| `retention_days` | duration-days | `30` | free-form | Backup retention. | none |
| `max_count` | int | `24` | free-form | Max backups kept. | none |
| `directory` | string | unset | path | Backup directory. | none |
| `database_snapshot_interval_minutes` | duration-mins | `360` | free-form | DB snapshot cadence. | none |
| `integrity_check_interval_minutes` | duration-mins | `60` | free-form | Integrity-check cadence. | none |

---

## `[mechanic]` — MechanicConfig (`config_subsystems.go:337`)

All disk-reclaim counts: `0` → the cited `Default*` via `Effective*` resolvers.

| Key | Type | Default | Permitted | Purpose | Dependencies |
|---|---|---|---|---|---|
| `quarantine_retention_days` | duration-days | `30` (`DefaultMechanicQuarantineRetentionDays`) | `> 0` | Quarantine retention before reclaim. | validated `> 0` |
| `disk_db_snapshot_retention_count` | int | `0` (→ `3`) | `0`=default | Verified DB-snapshot keep count. | none |
| `disk_corrupt_forensic_retention_count` | int | `0` (→ `1`) | `0`=default | Corruption-forensic set keep count. | none |
| `disk_recovery_retention_count` | int | `0` (→ `3`) | `0`=default | Recovery-snapshot dir keep count. | none |
| `disk_adhoc_backup_retention_count` | int | `0` (→ `7`) | `0`=default | Ad-hoc/hand-named backup keep count. | none |

---

## `[context_budget]` — ContextBudgetConfig (`config_subsystems.go:386`)

| Key | Type | Default | Permitted | Purpose | Dependencies |
|---|---|---|---|---|---|
| `l0` | int | `8000` | free-form | L0 tier token budget. | none |
| `l1` | int | `8000` | free-form | L1 tier token budget. | none |
| `l2` | int | `16000` | free-form | L2 tier token budget. | none |
| `l3` | int | `32000` | free-form | L3 tier token budget. | none |
| `channel_minimum` | string | `"L1"` | L0 \| L1 \| L2 \| L3 (`ValidChannelMinimums`) | Minimum tier for channels. | validated |
| `soul_max_context_pct` | float64 | `0.4` | free-form | Max fraction of context for soul/system prompt. | none |
| `slow_route_budget` | int | `0` (→ `12288`, `DefaultSlowRouteContextBudget`) | `0`=default | Total context ceiling on slow local routes. | none |

---

## `[tool_search]` — ToolSearchConfig (`config_types.go:13`)

| Key | Type | Default | Permitted | Purpose | Dependencies |
|---|---|---|---|---|---|
| `top_k` | int | `3` (`LeanToolSearchTopK`; Rust default 15) | `0`→default | Max tools kept after ranking. | none |
| `token_budget` | int | `4000` | `0`→default | Cumulative token cap for selected tools. | none |
| `always_include` | []string | `[request_tools, recall_memory, get_tool_list]` | tool names | Tools pinned regardless of score; empty list disables pinning. | unset→default list |

---

## `[web_tools]` — WebToolsConfig (`config_subsystems.go:192`)

| Key | Type | Default | Permitted | Purpose | Dependencies |
|---|---|---|---|---|---|
| `web_search_enabled` | bool | `false` | — | Enable `web_search` tool. | requires `web_search_url` |
| `web_search_url` | string | `""` (`DefaultWebSearchURL`) | JSON search API/gateway URL | Search gateway. | with enabled |
| `web_search_api_key` | string | unset | — | Search API key. | with url |
| `http_fetch_enabled` | bool | `false` | — | Enable `http_fetch` tool. | none |
| `ghola_enabled` | bool | `false` | — | Enable ghola tool. | with ghola_path |
| `ghola_path` | string | unset (→ `"ghola"`) | binary name/path | ghola binary. | ghola_enabled |

---

## `disabled_bundled_providers` (top-level, `config.go:96`)
[]string, default unset. Names of bundled providers to suppress during `mergeProviderDefaults` (case-insensitive). Independent.

---

## Appendix A — Personality files (separate TOML files, not `roboticus.toml`)

Referenced by `[personality]` paths; structs in `personality.go`. Included for completeness — these are NOT sections of `roboticus.toml`.

### OS.toml — OsConfig (`personality.go:4`)
- `[identity]`: `name` (default `"roboticus"`), `version` (default `"1.0"`), `generated_by`.
- `[voice]`: `formality` (`"balanced"`), `proactiveness` (`"suggest"`), `verbosity` (`"concise"`), `humor` (`"dry"`), `warmth`, `domain` (`"general"`), `prompt_text`.
- `prompt_text` (top-level string).

### FIRMWARE.toml — FirmwareConfig (`personality.go:29`)
- `[approvals]`: `spending_threshold` (float64, default `50.0`), `require_confirmation` (default `"risky"`).
- `[[rules]]`: `rule_type` (must/must_not), `rule` (string). Defaults: 5 seeded rules (`DefaultFirmwareConfig`).

### OPERATOR.toml — OperatorConfig (`personality.go:47`)
- `[identity]`: `name`, `role`, `timezone`.
- `[preferences]`: `communication_channels` ([]string).
- `context` (string). Default: empty (`DefaultOperatorConfig`).

### DIRECTIVES.toml — DirectivesConfig (`personality.go:66`)
- `[goals]`: `monthly` ([]string), `yearly` ([]string).
- `[[missions]]`: `name`, `description`, `priority`, `timeframe`.
- `priorities` ([]string).
- `[integrations]`: `platforms` ([]string), `workflow` (string).
- `context` (string). Default: empty (`DefaultDirectivesConfig`).

---

## Audit findings (preliminary)

These are extraction-time observations for human confirmation. Candidate-unwired
findings are "no consumer found in scan" — grep of `internal/`+`cmd/` excluding
`internal/core` config/tests and the UI schema — NOT proof of dead code.

### A-1 — DRY: the provider claim/auth field trio and per-provider metadata
`ProviderConfig` (`config_models.go:227`) and the legacy hand-rolled parser
(`config_loader.go:252` `parseProvidersTOMLLegacy`) each independently enumerate
the same field set (`url`, `tier`, `format`, `chat_path`, `balance_path`,
`api_key_ref`, `is_local`, `auth_header`, `embedding_*`, `cost_per_*`). The
struct-tag parse and the manual `switch key` parser are two sources for one shape
that must be kept in lockstep by hand — a field added to the struct is silently
dropped by the legacy parser. **Candidate for consolidation onto a single
decoder.**

### A-2 — DRY / duplication: three claim-authority strings parsed identically
`security.allowlist_authority` / `trusted_authority` / `api_authority`
(`config_types.go:258-260`) are three separate `string` fields validated by one
loop (`validateSecurityAuthorities`, `config_validation.go:331`) and healed by one
loop (`healSecurityAuthorities`, `threat_ceiling.go:143`) — copy-pasted `{name,
value}` / `{name, ptr, def}` slices. A shared `AuthorityField` type (name +
default + pointer) would remove the parallel literal arrays. Low risk.

### A-3 — DRY / duplication: VoiceConfig vs VoiceRuntimeConfig
`[channels.voice]` (VoiceConfig, `config_channels.go:115`) and `[voice]`
(VoiceRuntimeConfig, `config_channels.go:95`) share the near-identical
`stt_backend`/`tts_backend`/`stt_model`/`tts_model`/`tts_voice`/`tts_path`/
`whisper_path`/`whisper_model_path` cluster. The legacy `[channels.voice]` struct
is explicitly documented as superseded. **Candidate: fold the legacy struct into
the runtime one or mark deprecated in schema.**

### A-4 — Candidate unwired: `[tier_adapt]` (entire section)
No runtime reader of any `TierAdaptConfig` field (`t1_strip_system`,
`t1_condense_turns`, `t2_default_preamble`, `t3_t4_passthrough`, `enabled`) was
found outside `internal/core` config/tests and the config-enum/UI schema. The
section has full defaults (`config_subsystems.go:124`) but **no consumer found in
scan** — candidate for the human to confirm wired or remove.

### A-5 — Candidate unwired: several individual knobs
No consumer found in scan for:
- `security.interpreter_allow` (`config_types.go:255`) — note `skills.allowed_interpreters` IS the wired interpreter allowlist, so this looks like a superseded duplicate.
- `security.script_fs_confinement` (`config_types.go:262`).
- `workspace.soul_versioning`, `workspace.index_on_start`, `workspace.watch_for_changes` (`config_subsystems.go:135-137`) — only `workspace.indexing_enabled` had consumers.
- `treasury.transfer_limit` (`config_types.go:211`) — a Go-only alias for `hourly_transfer_limit`; the alias itself had no reader in scan.

### A-6 — Counter-intuitive: `embedding_engine` unset resolution + legacy remap
`memory.embedding_engine` unset does NOT mean "off": `EffectiveEmbeddingEngine`
(`embedder_sidecar.go:79`) makes **bundled the standing default**, and a
set-but-unresolved `embedding_provider` (notably legacy `"llama-cpp"`) is
**silently remapped to bundled** rather than erroring. An operator reading the
struct default (`unset`) cannot predict the running backend from config alone.

### A-7 — Counter-intuitive: aliased/duplicated treasury + memory knobs
- `treasury.daily_cap` mirrors `daily_transfer_limit`; `treasury.transfer_limit` mirrors `hourly_transfer_limit` (`config_defaults.go:258-259`). Two names, one intended behavior — a change to one alias silently diverges from the other.
- `memory.working_budget_pct` overwrites `memory.working_budget` at load when non-zero (`config_loader.go:96`) — two keys, last-writer-wins, with the `_pct` alias winning. Setting both to different values silently drops `working_budget`.

### A-8 — Counter-intuitive: `[server]` rate limits vs `[rate_limit]` section
Rate limiting is configured in two unrelated places: `server.rate_limit_requests`
/ `server.per_ip_rate_limit_requests` / `server.per_actor_rate_limit_requests`
(`config_types.go:135-138`) AND the top-level `[rate_limit]` section
(RateLimitConfig, `config_types.go:87`). Which governs which surface is not
derivable from the structs; **flag for the human to document or unify.**

### A-9 — Fail-closed defaults worth noting (not defects)
`browser.mode` empty/unknown → shadow (never auto-actuates);
`security.filesystem.deny_on_empty_allowlist` default true (fail-closed);
`whatsapp.allow_unsigned_webhooks` default false. These are intentional
safe-by-default resolutions, recorded so they are not mistaken for missing config.
