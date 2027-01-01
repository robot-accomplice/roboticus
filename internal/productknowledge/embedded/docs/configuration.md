# Configuration Reference

Roboticus loads configuration from `~/.roboticus/roboticus.toml` on startup. All settings can be overridden via environment variables with the `ROBOTICUS_` prefix (e.g., `ROBOTICUS_SERVER_PORT=8080`).

## Configuration File Location

The config file is searched in order:
1. `--config` CLI flag
2. `~/.roboticus/roboticus.toml`
3. `./roboticus.toml` (current directory)

If no file is found, sensible defaults are used.

---

## `[agent]` - Agent Identity

| Field | Type | Default | Description |
|-------|------|---------|-------------|
| `name` | string | `"roboticus"` | Agent display name. Used in prompts and responses. |
| `id` | string | `"roboticus-default"` | Unique agent identifier. Auto-generated if empty. |
| `workspace` | string | `~/.roboticus/workspace` | Root directory for agent file operations. All tool paths are sandboxed to this directory. |
| `autonomy_max_react_turns` | int | `0` | Maximum ReAct loop iterations before forcing a response. `0` = auto (100). A ceiling below ~30 cuts a complex web workflow off mid-flow. |
| `tool_result_context_tokens` | int | `0` | Bounds what ONE tool result may inject into the model's context. Overflow is parked on the task scratchpad and referenced, never dropped. `0` = auto (1/8 of the model window, else 4096 tokens); negative disables. Replaces the deprecated `tool_result_context_bytes`, which is still read once and converted at 4 bytes per token. |
| `parallel_tool_workers` | int | `0` | Bounds how many parallel-safe tool calls from one model response run at once. 0 = auto (4); negative turns the feature off and every call runs serially. |
| `autonomy_max_turn_duration_seconds` | int | `90` | Base wall-clock time for a single turn. Focused authoring, focused analysis-authoring, source-code, and heavy turns are raised to a 300-second runtime floor when this value is lower, so local multi-step source-read/write work is not cut off mid-turn. |

```toml
[agent]
name = "roboticus"
workspace = "~/.roboticus/workspace"
autonomy_max_react_turns = 0  # auto
```

---

## `[agency]` - Agency And Autonomy Controls

Agency controls how proactively the runtime searches for useful work. Autonomy
controls how much confirmation the runtime requires before executing approved
work. The scheduler, dashboard, and channels may trigger or display these
settings, but agency business logic is owned by the runtime service and must
execute through the canonical pipeline.

| Field | Type | Default | Description |
|-------|------|---------|-------------|
| `enabled` | bool | `false` | Enables runtime-owned proactive work discovery. |
| `agency_level` | string | `"disabled"` | Proactivity level: `disabled`, `conservative`, `balanced`, `proactive`, or `aggressive`. |
| `autonomy_level` | string | `"always_ask"` | Confirmation level: `always_ask`, `ask_for_writes`, `ask_for_sensitive_actions`, `ask_only_on_policy_escalation`, or `never_ask_not_recommended`. |
| `cadence_minutes` | int | `360` | Minutes between scheduled agency evaluations. |
| `max_concurrent_tasks` | int | `1` | Maximum concurrent autonomous tasks. Must be 1-16. |
| `allowed_scopes` | string[] | `["scheduler", "tasks", "memory"]` | Runtime state scopes the agency service may inspect. |
| `allowed_action_classes` | string[] | `["observe", "summarize", "diagnose"]` | Action classes the agency policy may consider. |
| `quiet_hours_start` | string | `""` | Optional local quiet-hours start time in `HH:MM`. |
| `quiet_hours_end` | string | `""` | Optional local quiet-hours end time in `HH:MM`. |
| `notification_policy` | string | `"summary_only"` | Reporting policy: `summary_only`, `every_action`, or `silent_audit`. |

```toml
[agency]
enabled = false
agency_level = "disabled"
autonomy_level = "always_ask"
cadence_minutes = 360
max_concurrent_tasks = 1
allowed_scopes = ["scheduler", "tasks", "memory"]
allowed_action_classes = ["observe", "summarize", "diagnose"]
notification_policy = "summary_only"
```

`never_ask_not_recommended` is an explicit footgun mode. Roboticus should warn
and require explicit confirmation before applying dangerous or not-recommended
settings, but a confirmed operator choice is still allowed where hard safety
policy does not block the action class.

---

## `[server]` - HTTP Server

| Field | Type | Default | Description |
|-------|------|---------|-------------|
| `port` | int | `18789` | HTTP server listen port. Must be 1-65535. |
| `bind` | string | `"localhost"` | Bind address. Use `"0.0.0.0"` to expose to network. Must be a valid IP or `"localhost"`. |
| `log_dir` | string | `~/.roboticus/logs` | Directory for log file output. |
| `cron_max_concurrency` | int | `8` | Maximum concurrent cron job executions. Must be 1-16. |

```toml
[server]
port = 18789
bind = "localhost"
cron_max_concurrency = 4
```

---

## `[database]` - SQLite Storage

| Field | Type | Default | Description |
|-------|------|---------|-------------|
| `path` | string | `~/.roboticus/roboticus.db` | Path to SQLite database file. Created automatically if it doesn't exist. |

The database uses WAL journal mode with foreign keys enabled and a 5-second busy timeout. Maximum 4 open connections. The daemon maintenance heartbeat owns periodic database integrity checks and verified SQLite-native backups when `[backups].enabled` is true.

---

## `[models]` - LLM Configuration

| Field | Type | Default | Description |
|-------|------|---------|-------------|
| `primary` | string | `"claude-sonnet-4-20250514"` | Primary model for inference. |
| `fallback` | string[] | `[]` | Ordered list of fallback models tried when the primary fails. |

### `[models.routing]` - Model Routing

| Field | Type | Default | Description |
|-------|------|---------|-------------|
| `mode` | string | `"auto"` | Routing mode: `"auto"` (default), `"primary"`, `"fallback"`, `"routed"`, or `"metascore"`. |
| `confidence_threshold` | float | `0.9` | Minimum confidence score for accepting a local model's response. [0.0, 1.0]. |
| `estimated_output_tokens` | int | `500` | Expected output tokens for cost estimation. |
| `accuracy_floor` | float | `0.5` | Minimum accuracy for a model to be considered. [0.0, 1.0]. |
| `accuracy_min_obs` | int | `10` | Minimum observations before accuracy is evaluated. |
| `cost_aware` | bool | `false` | Prefer cheaper models within the same tier. |
| `cost_weight` | float | - | Weight for cost vs quality trade-off. [0.0, 1.0]. |
| `canary_fraction` | float | `0.0` | Fraction of requests routed to the canary model for A/B testing. |
| `canary_model` | string | `""` | Model for canary testing. Required if `canary_fraction > 0`. |
| `blocked_models` | string[] | `[]` | Models that should never be selected. |
| `per_provider_timeout_seconds` | int | `30` | Timeout per provider attempt. Must be >= 5. |
| `max_fallback_attempts` | int | `3` | Maximum number of fallback provider attempts. |

```toml
[models]
primary = "claude-sonnet-4-20250514"
fallbacks = ["gpt-4o", "gemini-2.0-flash"]

[models.routing]
mode = "metascore"
confidence_threshold = 0.9
cost_aware = false
per_provider_timeout_seconds = 30
```

### `[models.local_chat_host]` - Bundled Chat Host

The optional roboticus-managed `llama-server` that serves generation locally from a
SHA-pinned chat GGUF (registered as the `bundled-llama.cpp` provider; the retired `bundled-chat` prefix is migrated away by config repair).
Off until enabled; `roboticus setup` writes it when you accept a local model. Tuning
fields left at `0` are host-derived by the mechanic (see the Local Models wiki).

| Field | Type | Default | Description |
|-------|------|---------|-------------|
| `enable` | bool | `false` | Enable the bundled chat host. |
| `enable_constrained_caller` | bool | `true` (when host enabled) | Run the LittleLamb grammar-constrained tool-caller as the default tool-decision path: on a no-native-tool-call turn where the model punted (empty / placeholder / promissory / false-denial draft) it forces a valid on-surface tool; a substantive direct answer is trusted and kept. Set `false` to opt out. |
| `gpu_layers` | int | `0` (auto) | Layers to offload to the GPU; `0` lets the host decide. |
| `ctx_size` | int | `0` (auto) | `llama-server` context window; `0` derives from RAM and clamps to a safe ceiling. |
| `[models.local_chat_host.gguf]` | table | - | Pinned model: `repo`, `revision`, `file`, `sha256`, `size` (catalog entry). An optional `url` overrides the download URL for models installed from an alternative source (Hugging Bay); HuggingFace models leave it unset and derive the URL from `repo`/`revision`/`file`. |

```toml
[models.local_chat_host]
enable = true
# enable_constrained_caller = false   # opt out of default-on deterministic tool-calling

[models.local_chat_host.gguf]
repo = "bartowski/Qwen2.5-3B-Instruct-GGUF"
file = "Qwen2.5-3B-Instruct-Q4_K_M.gguf"
```

**Catalog source.** `roboticus models catalog {search,files,install}` (and the
dashboard Models > Catalog tab) discover and install GGUF chat models from a
selectable source. The default is HuggingFace; pass `--source huggingbay` (dashboard:
the `source` control param) to browse and install from
[Hugging Bay](https://huggingbay.xyz), an open registry that mirrors HuggingFace
artifacts and hosts the file bytes with a published per-file SHA-256. Either way the
download is fail-closed verified against that hash before the model is pinned, so the
source of the bytes is untrusted and the content hash is the control.

---

### `[voice]` whisper sidecar - Bundled Speech-To-Text Host

The speech-to-text sibling of the bundled chat host: an optional roboticus-managed
`whisper-server` that transcribes locally from a SHA-pinned ggml model, instead of
running the operator's own `whisper-cli` once per clip. Off until enabled.

| Field | Type | Default | Description |
|-------|------|---------|-------------|
| `whisper_sidecar_enable` | bool | `false` | Enable the bundled whisper.cpp sidecar. Requires `voice.enabled = true`. |
| `whisper_sidecar_repo` | string | - | Pinned model repo (for example `ggerganov/whisper.cpp`). |
| `whisper_sidecar_revision` | string | - | Pinned repo revision. Optional when `whisper_sidecar_url` is set. |
| `whisper_sidecar_file` | string | - | Pinned model filename (for example `ggml-base.en.bin`). |
| `whisper_sidecar_sha256` | string | - | Content hash the download is fail-closed verified against, and the digest the endpoint must attest. |
| `whisper_sidecar_model_name` | string | - | The name every transcript is attributed to. |
| `whisper_sidecar_url` | string | - | Overrides the download URL for a model installed from an alternative source. |

```toml
[voice]
enabled = true
whisper_sidecar_enable = true
whisper_sidecar_repo = "ggerganov/whisper.cpp"
whisper_sidecar_revision = "<commit sha>"
whisper_sidecar_file = "ggml-base.en.bin"
whisper_sidecar_sha256 = "<sha256 of that file>"
whisper_sidecar_model_name = "whisper-base.en"
```

**It overrides `stt_backend`, and it does not fall back.** When the sidecar is enabled it
IS the transcriber, whatever `voice.stt_backend` names. If it cannot run - the binary is
not installed, the model failed to provision, the endpoint is not serving, or the endpoint
does not attest the pinned digest - transcription REFUSES rather than quietly switching to
the exec-per-call `whisper.cpp` binary or to a cloud backend. That is deliberate: an
operator who pinned a local model does not silently get a different one, or a remote one.
`roboticus mechanic` reports an unusable sidecar and says that nothing takes over.

**Platform support.** whisper.cpp publishes prebuilt `whisper-server` binaries for
Linux (x64, arm64) and Windows x64 only, so the release carries a `roboticus-whisper-*`
asset for exactly those platforms; `roboticus upgrade` installs it beside the embedder
runtime. On macOS there is no upstream binary to package, so `roboticus config validate`
refuses `whisper_sidecar_enable` there unless you have built `whisper-server` yourself and
installed it at `<instance dir>/whisper/bin/whisper-server` - the refusal exists so
enabling the sidecar can never turn speech-to-text off by following this page.

---

## `[providers.<name>]` - LLM Provider Configuration

Provider metadata is intentionally configuration-owned. New providers that use
an existing wire format should normally be added through `providers.toml` or
the operator's local config, not through a binary update. Binary changes are
reserved for new client protocols, authentication modes, streaming behavior,
or provider-specific parsing semantics that cannot yet be expressed
declaratively.

`providers_file` points to the refreshable provider pack. It defaults to
`~/.roboticus/providers.toml`. At runtime, precedence is:

1. Provider entries in the operator's main `roboticus.toml`.
2. Provider entries from `providers_file`.
3. Embedded bundled provider defaults.

Each provider is configured as a named section. Higher-precedence entries fill
or override lower-precedence defaults.

Provider secrets are user-scoped, not installation-scoped. Installing the
binary with `sudo` does not mean the daemon or CLI should be run as root; the
process that runs Roboticus reads that user's `~/.roboticus/keystore.enc`.
If the daemon is started as a different OS user than the CLI, those processes
will read different keystores and provider keys will appear missing.

| Field | Type | Default | Description |
|-------|------|---------|-------------|
| `url` | string | - | Base URL for the provider API. |
| `tier` | string | - | Provider tier: `"T1"` (local), `"T2"` (proxy), `"T3"` (cloud). |
| `format` | string | `""` | Wire format: `"openai"`, `"anthropic"`, `"google"`, `"ollama"`. |
| `api_key_env` | string | `""` | Legacy bundled-provider metadata only; runtime authentication uses the keystore. |
| `api_key_ref` | string | `""` | Keystore key reference. Provider keys managed through the workspace API use `<provider>_api_key`; legacy `provider_key:<name>` entries are still read for compatibility. Operator-facing aliases such as `VENICE_API_KEY` normalize to the canonical `venice_api_key` entry before lookup or storage. |
| `chat_path` | string | `""` | Override for the chat completions endpoint path. |
| `embedding_path` | string | `""` | Endpoint path for embeddings. |
| `embedding_model` | string | `""` | Model name for embeddings. |
| `embedding_dimensions` | int | `0` | Expected embedding vector dimensions. |
| `is_local` | bool | `false` | Whether the provider runs locally (affects routing priority). |
| `cost_per_input_token` | float | `0` | Cost per input token (USD). |
| `cost_per_output_token` | float | `0` | Cost per output token (USD). |
| `auth_header` | string | `""` | Custom authentication header name (e.g., `"x-api-key"` for Anthropic). |
| `extra_headers` | map | `{}` | Additional HTTP headers sent with every request. |
| `tpm_limit` | int | `0` | Tokens-per-minute rate limit. 0 = unlimited. |
| `rpm_limit` | int | `0` | Requests-per-minute rate limit. 0 = unlimited. |

```toml
[providers.openai]
url = "https://api.openai.com"
tier = "T3"
format = "openai"
api_key_env = "OPENAI_API_KEY"
embedding_path = "/v1/embeddings"
embedding_model = "text-embedding-3-small"

[providers.anthropic]
url = "https://api.anthropic.com"
tier = "T3"
format = "anthropic"
api_key_env = "ANTHROPIC_API_KEY"
auth_header = "x-api-key"

[providers.ollama]
url = "http://localhost:11434"
tier = "T1"
format = "openai"
is_local = true

[providers.deepseek]
url = "https://api.deepseek.com"
tier = "T3"
format = "openai"
chat_path = "/chat/completions"

[providers.deepseek.behavior]
require_reasoning_content_for_tool_calls = true
reject_image_content = true

[providers.venice]
url = "https://api.venice.ai/api/v1"
tier = "T3"
format = "openai"
chat_path = "/chat/completions"
api_key_env = "VENICE_API_KEY"
api_key_ref = "venice_api_key"
```

DeepSeek is an OpenAI-compatible provider. Prefer provider-qualified model
names in `[models]`:

| Model | Status | Notes |
|-------|--------|-------|
| `deepseek/deepseek-v4-flash` | Current | Non-thinking compatibility target for deprecated `deepseek-chat`. |
| `deepseek/deepseek-v4-pro` | Current | Higher-capability model; DeepSeek examples show it with thinking enabled. |
| `deepseek/deepseek-chat` | Deprecated 2026-07-24 | Compatibility alias for `deepseek-v4-flash` non-thinking mode. |
| `deepseek/deepseek-reasoner` | Deprecated 2026-07-24 | Compatibility alias for `deepseek-v4-flash` thinking mode. |

Provider/model availability and deprecation status should be refreshed through
the provider pack when possible. The main config should only pin a specific
model when the operator intentionally chooses it for routing.

Venice is also OpenAI-compatible. Its documented base URL is
`https://api.venice.ai/api/v1`, so provider-qualified model names use the
normal `venice/<model-id>` form. Venice's public documentation shows model
examples such as `zai-org-glm-5.1`, `zai-org-glm-5`, and
`venice-uncensored-1-2`, but model catalog drift should remain provider-pack
or operator-config data rather than binary routing defaults. If the operator
does not pin a Venice model, Roboticus should not invent one.

Provider compatibility quirks are also provider metadata. If an ostensibly
OpenAI-compatible provider consistently varies from the shared contract, such
as returning text tool-call JSON that needs bounded truncation repair, that
behavior should be documented in the provider profile and surfaced in RCA
rather than silently embedded as a model-specific code path.

Behavior-profile fields are provider wire-contract facts. For example,
`require_reasoning_content_for_tool_calls = true` tells the OpenAI-compatible
message normalizer that replayed assistant tool-call messages must include the
provider reasoning side-channel. Exact messages keep the side-channel; older
historical tool-call exchanges that lack it are downgraded into factual
transcript text before dispatch so Roboticus does not send an invalid provider
request.

`reject_required_tool_choice = true` tells the request marshaller that the
provider rejects provider-native required tool-choice controls even if it uses an
OpenAI-compatible chat shape. Roboticus still records structured required action
evidence and still requires successful evidence or exhausted selected evidence
paths before finalization; this flag only prevents sending an unsupported wire
field.

`fixed_temperature_models` records models that accept exactly one temperature.
Unlike the flags above it is keyed per model, not per provider, because the
constraint is not uniform across a provider's catalogue: on the pay-per-token
Moonshot API the `kimi-*` models reject any temperature but `1` while the
`moonshot-v1-*` models on the same endpoint and key accept `0`. A provider-wide
flag would strip determinism from the models that support it.

```toml
[providers.moonshot.behavior.fixed_temperature_models]
"kimi-k3" = 1.0
"kimi-k2.7-code" = 1.0
```

Roboticus clamps a request's temperature to the declared value once, at the
point every wire format passes through, so no serializer can bypass it. Keys are
exact model ids and glob patterns are deliberately not supported: a pattern such
as `kimi-*` would assert compatibility with models nobody has measured, and a
false compatibility claim is worse than an honest gap. An undeclared model keeps
the caller's temperature and fails at the provider, which is the signal to
measure that model and declare it.

## Web Tools

`web_search` is a configured public-web discovery capability. It is read-only
and uses the `[web_tools]` configuration seam, but it is advertised only when it
points at a real JSON search API or operator-owned search gateway.

```toml
[web_tools]
web_search_enabled = false
web_search_url = ""
http_fetch_enabled = false
ghola_enabled = false
```

Operators may point `web_search_url` at a SearXNG-compatible JSON endpoint or
another configured search API/gateway. Google, DuckDuckGo, and similar consumer
search-result pages must not be used through browser automation or HTML
scraping; if those providers are used, they must be reached through an API or
operator-owned gateway. If no valid API/gateway is configured, `web_search` is
not registered and the agent must use other selected web-read tools such as
direct URL fetches, or report a concrete missing-search blocker.

`web_search_api_key`, when present, is sent as `Authorization: Bearer <token>`.
Use it only for gateways that expect bearer-token authentication. If the
gateway uses a different credential shape, expose that shape through the
operator-owned gateway rather than teaching the agent to scrape a consumer
search page.

Raw URL fetching (`http_fetch`), ghola, and Playwright/browser MCP tools remain
distinct capabilities with broader network or browser behavior. They must not
be used as a substitute for canonical search unless the task specifically
requires page rendering, raw fetch evidence, a prompt-named source URL, or the
operator names that tool.

Executable-backed tools are advertised only when the runtime can resolve the
configured executable in the running process environment. This is a generic
tool-surface rule, not a ghola-specific exception: a model-visible tool is a
capability claim, so optional binary-backed tools must prove availability before
registration.

If `ghola_enabled = true`, set `ghola_path` to the absolute executable path
when the daemon's service environment may not inherit the operator shell
`PATH`:

```toml
[web_tools]
ghola_enabled = true
ghola_path = "/Users/example/go/bin/ghola"
```

If the path is missing or not executable, Roboticus omits the affected
executable-backed tool from the agent's callable tool surface instead of
letting the model select a tool that cannot run. Other configured tools, such
as `web_search` or `http_fetch`, remain available.

The setup wizard supports the bundled cloud provider set directly: OpenAI,
Anthropic, Google, Moonshot, OpenRouter, and DeepSeek. Local-host onboarding is
still intentionally simpler than the Rust wizard; richer SGLang/Apertus
detection remains separate from adding a cloud provider profile.

---

## `[memory]` - Memory System

Budget percentages control how much of the context window is allocated to each memory tier. **Must sum to 100.0** (validated with 0.01 tolerance).

| Field | Type | Default | Description |
|-------|------|---------|-------------|
| `working_budget` | float | `30` | % allocated to working memory (active session context). |
| `episodic_budget` | float | `25.0` | % allocated to episodic memory (past events with decay). |
| `semantic_budget` | float | `20` | % allocated to semantic memory (structured knowledge). |
| `procedural_budget` | float | `15` | % allocated to procedural memory (tool statistics). |
| `relationship_budget` | float | `10.0` | % allocated to relationship memory (entity tracking). |
| `embedding_engine` | string | `unset` (bundled-llama.cpp) | Which backend computes the embedding vectors used for memory recall and semantic search. `bundled-llama.cpp` runs roboticus's own built-in local engine (a daemon-supervised `llama.cpp` process serving `nomic-embed-text` on loopback - no external dependency, runs offline). Any other value (`ollama`, `custom`, or an explicit `embedding_provider`) routes to that provider instead. New installs adopt `bundled-llama.cpp`; an explicit selection always wins. The retired value `bundled` is still read as `bundled-llama.cpp`. |
| `embedding_backfill_batch` | int | `0` | Per-tier cap on how many active-but-unembedded memories the consolidation cycle re-embeds each run. `0` uses the built-in default (25). Raise it to heal a large dark corpus faster (more embed calls per cycle); lower it to ease a slow local embedder. |

```toml
[memory]
working_budget = 40.0
episodic_budget = 25.0
semantic_budget = 15.0
procedural_budget = 10.0
relationship_budget = 10.0
# embedding_backfill_batch = 0   # 0 = default 25 rows/tier re-embedded per consolidation cycle
# Built-in local embedder (default). Switch to an external provider with e.g.
#   embedding_engine = "ollama"   (and configure it under [providers]).
embedding_engine = "bundled-llama.cpp"
```

### `[memory.retention]` - Decay, Demotion and Pruning Windows

These thresholds control how memory ages. The defaults are the values that were hard-coded before they became configurable, so a config with no `[memory.retention]` section behaves as before.

| Field | Type | Default | Description |
|-------|------|---------|-------------|
| `decay_factor` | float | `0.995` | Multiplier applied to `semantic_memory.confidence` once per consolidation pass, for entries not updated in the last 24 hours. Must be in (0, 1]. `1.0` turns decay off. |
| `decay_floor` | float | `0.1` | Confidence never decays below this value. Must be in [0, 1]. |
| `cold_days` | int | `90` | Days an `active` memory may go without being recalled or reinforced before it is demoted to `stale`. `0` never demotes. |
| `stale_days` | int | `45` | Days a `stale` memory is kept, counted from its demotion, before it is deleted. `0` never deletes. |

A days value of `0` disables that rule. It does not mean "use the default".

To exempt one category from the global values, add an `[[memory.retention.override]]` entry. A field left out inherits the global value, so an override can change one setting and leave the rest alone. Each `(tier, category)` pair may appear once.

| Field | Type | Description |
|-------|------|-------------|
| `tier` | string | `"semantic"` matches `semantic_memory.category`. `"episodic"` matches `episodic_memory.classification`. |
| `category` | string | The category or classification the override applies to (`memory.retention.override[].category`). Required. |
| `cold_days` | int | Optional. Overrides `cold_days` for this category. `0` never demotes. |
| `stale_days` | int | Optional. Overrides `stale_days` for this category. `0` never deletes. |
| `decay_factor` | float | Optional. Semantic tier only. |
| `decay_floor` | float | Optional. Semantic tier only. |

```toml
[memory.retention]
cold_days = 90
stale_days = 45

# Keep the app's decisions: never demote, never prune, never decay.
[[memory.retention.override]]
tier = "semantic"
category = "decision"
cold_days = 0
stale_days = 0
decay_factor = 1.0
```

Invalid values (negative days, a `decay_factor` outside (0, 1], a `decay_floor` outside [0, 1], an unknown tier, an empty category, a duplicate `(tier, category)` pair, or a `decay_*` field on an episodic override) are rejected when the config loads.

Since v1.2.0 the **bundled engine is the default**. Operators upgrading from an
older install that still uses an external embedder get a one-time, plain-language
notice on daemon start inviting them to switch; to do so, run
`roboticus config set memory.embedding_engine bundled-llama.cpp` and restart. Keeping the
external setup requires no action - the notice does not repeat until the next update.

---

## `[cache]` - Semantic Cache

| Field | Type | Default | Description |
|-------|------|---------|-------------|

---

## `[sandbox]` - Process Sandbox

Opt-in OS-level confinement of the agent's supervised subprocess. Off by default.
On Linux (kernel >= 5.13) `enabled = true` applies a Landlock ruleset that
restricts filesystem writes to the allowed paths; on other platforms it degrades
safely to a no-op with a warning. `CGO_ENABLED=0` is preserved.

| Field | Type | Default | Description |
|-------|------|---------|-------------|
| `enabled` | bool | `false` | Turn on OS sandbox enforcement. Opt-in. |
| `allowed_paths` | list | `[]` | Filesystem write allowlist for the confined process. |
| `max_memory_bytes` | int | `0` | Memory cap for the confined process (`0` = unlimited). |
| `confine_bash` | bool | `true` | Confine every agent `bash` command. It is independent of `enabled`. A confined command can write only beneath the workspace, the file-tool allowed paths, and `allowed_paths` above. `TMPDIR` is `<workspace>/.tmp`, and the shared `/tmp` is not writable. macOS uses `sandbox-exec`, and Linux uses Landlock. If the command cannot be confined, `bash` refuses it (for example, on Windows or on a Linux kernel without Landlock). Set `false` to run `bash` unconfined. |
| `confine_scripts` | bool | `true` | Confine every plugin script. It is independent of `enabled`. A confined script can write only beneath its plugin directory, a private `TMPDIR` that is removed after the run, `skills.workspace_dir`, and `allowed_paths` above. It cannot write the instance directory. macOS uses `sandbox-exec`, and Linux uses Landlock. If the script cannot be confined, the script does not run (for example, on Windows or on a Linux kernel without Landlock). Set `false` to run plugin scripts unconfined. |
| `env_passthrough` | list | `[]` | Names of environment variables that a `bash` command, a plugin script or a stdio MCP server keeps. By default a child gets only `PATH`, `HOME`, `USER`, `LANG`, `TERM`, `SHELL` and `TMPDIR`, so it cannot print `ROBOTICUS_MASTER_KEY` or a provider API key. A listed name passes even if it is a secret (for example `GITHUB_TOKEN` for `gh`). A `ROBOTICUS_` name never passes, and the daemon logs a warning. The daemon logs each name that passes, but not its value. |

---

## `[treasury]` - Financial Policy

Gates the agent's autonomous pay-per-use (x402 / HTTP 402) payments. Dormant
until a wallet, RPC endpoint, and passphrase are configured; see Autonomous
Payments in the Agency-And-Autonomy guide. Every payment must pass all of the
limits below or it is rejected before signing.

| Field | Type | Default | Description |
|-------|------|---------|-------------|
| `daily_cap` | float | `2000` | Maximum daily spend in USD. **Alias**: resolved on load against `daily_transfer_limit` (the key the x402 gate enforces); if both are set the *more restrictive* wins, and both names then report the enforced value. |
| `per_payment_cap` | float | `100` | Maximum per-payment amount in USD. Must be > 0. |
| `transfer_limit` | float | `500` | Maximum hourly transfer total in USD. **Alias**: resolved on load against `hourly_transfer_limit` (the key the x402 gate enforces); the *more restrictive* wins. This is the gate that bounds a 402-retry runaway, so it is the one to check. |
| `minimum_reserve` | float | `5` | Minimum wallet balance to maintain. Must be >= 0. |

---

## `[session]` - Session Management

| Field | Type | Default | Description |
|-------|------|---------|-------------|
| `scope_mode` | string | `"peer"` | Session scoping: `"agent"` (one session per agent), `"peer"` (per sender), `"group"` (per chat). |
| `tool_work_ledger_entries` | int | `0` | How many prior tool actions a rebuilt session replays to the model as work already done. Only user/assistant/system messages are persisted, so without this a session restored after a suspend, restart, or approval has no record of what the agent did and redoes it. `0` = auto (40); negative disables. |

---

## `[listen]` - Always-On Microphone (v1.7.0)

The listen loop captures audio continuously, gates transcription behind
voice-activity detection, and starts a turn when it hears the wake phrase. It is
off until `enabled = true`; every other field has a working default.

| Field | Type | Default | Description |
| --- | --- | --- | --- |
| `enabled` | bool | `false` | Start the listen session when the daemon boots |
| `device_id` | string | `unset` | Capture input device; unset auto-selects the capture provider's own default input |
| `wake_phrase` | string | `unset` | Literal phrase that triggers a turn. Unset = auto (`hey robot`) |
| `stt_backend` | string | `unset` | Speech-to-text engine. Unset = auto (`local`, on-device); `openai`/`cloud` sends audio off the machine |
| `sample_rate` | int | `0` | Capture sample rate in Hz. `0` = auto (the `[voice]` sample rate) |
| `channels` | int | `0` | Capture channel count. `0` = auto (1, mono) |
| `energy_floor` | int | `0` | VAD root-mean-square amplitude a frame must reach to count as voiced. `0` = auto (500) |
| `min_zero_crossings` | int | `0` | VAD minimum sign changes per frame, rejecting high-energy non-speech. `0` = auto (5) |
| `hangover_frames` | int | `0` | Silent frames tolerated inside a voiced run before the segment closes. `0` = auto (10) |
| `max_segment_seconds` | int | `0` | Caps one voiced run, bounding the segment buffer against a continuously-voiced source. `0` = auto (30) |
| `handle_timeout_seconds` | int | `0` | Bounds one segment's transcribe-plus-dispatch so a hung transcriber cannot block capture. `0` = auto (300) |
| `retry_backoff_seconds` | int | `0` | Idle wait between capture retries after a failure. `0` = auto (2) |

`stt_backend` defaults to `local` even though `[voice]` defaults to a cloud
engine. That difference is deliberate: an always-on ambient microphone
transcribes on-device by default so captured audio never leaves the machine
without an explicit opt-in.

**Authority.** A listen-origin turn runs the full channel pipeline but resolves
authority as ambient: pinned to the lowest authority the system has, with a
ceiling it cannot raise. A wake phrase spoken by a recording, a television, or a
bystander cannot reach operator, peer, fund, or secret capability, whatever the
transcript claims.

```toml
[listen]
enabled = true
wake_phrase = "hey robot"
```

See the wiki page *Voice, Multimodal, And Camera* for the operator-level guide.

## `[channels]` - Channel Adapter Configuration

Channel adapters use per-channel subsections such as `[channels.telegram]`,
`[channels.email]`, and `[channels.signal]`. Secrets are stored in the
Roboticus keystore, not as plaintext TOML values.

**`enabled` is the authority; a stored credential is not.** A channel starts only
when its `enabled` flag is true. A token sitting in the keystore is a credential
kept for whenever you want it, never a request for that channel to go live now,
and nothing infers enablement from one. Telegram previously registered on token
presence alone while every status surface reported it by the flag, so setting
`enabled = false` left it fully live and reported off. It now honours the flag
like every other channel; a token present with the flag unset is reported at boot
and the channel stays down.

## `[channels.email]` - Mail Adapter Configuration

| Field | Type | Default | Description |
|-------|------|---------|-------------|
| `enabled` | bool | `false` | Enable the email adapter/service. |
| `imap_host` | string | `""` | IMAP host for receiving mail. Proton Bridge usually exposes a local host. |
| `imap_port` | int | `993` | IMAP port. |
| `imap_security` | string | `"auto"` | `auto`, `tls`, or `plain`. `auto` uses plain sockets for local bridge ports and TLS for conventional remote IMAP. |
| `pop3_host` | string | `""` | POP3 host for receiving mail when IMAP is not used. |
| `pop3_port` | int | `995` | POP3 port. |
| `pop3_security` | string | `"auto"` | `auto`, `tls`, or `plain`. |
| `smtp_host` | string | `""` | SMTP host for sending mail. |
| `smtp_port` | int | `587` | SMTP port. |
| `username` | string | `""` | Mail account or bridge username. |
| `from_address` | string | `""` | Sender address used for outbound SMTP. |
| `allowed_senders` | string[] | `[]` | Optional inbound sender allowlist. Empty allows all senders delivered to the configured mailbox. |
| `poll_interval_seconds` | int | `30` | Mail poll interval for daemon receive loops. |
| `oauth2_token_env` | string | `""` | Optional environment variable for an OAuth2 access token. Otherwise use `email_oauth2_token` in the keystore. |
| `use_oauth2` | bool | `false` | Use OAuth2 token authentication where supported. |
| `oauth2_token_url` | string | `""` | Provider token endpoint for access token refresh (with `use_oauth2`). Google: `https://oauth2.googleapis.com/token`. Microsoft: `https://login.microsoftonline.com/<tenant>/oauth2/v2.0/token`. Empty disables refresh. |
| `oauth2_client_id` | string | `""` | OAuth client ID for the refresh (with `oauth2_token_url`). |
| `imap_idle_enabled` | bool | `false` | Reserved for future IMAP IDLE receive loops. |

Store SMTP/IMAP/POP3 password-compatible credentials with:

```sh
roboticus keystore set email_password
```

For OAuth2 with refresh, store the refresh token, and the client secret when the
provider needs one (Google installed-app clients do):

```sh
roboticus keystore set email_oauth2_refresh_token
roboticus keystore set email_oauth2_client_secret
```

Roboticus refreshes the access token 60 seconds before it expires, and again after
the server rejects it. When the provider rotates the refresh token (Microsoft),
Roboticus writes the new one back to `email_oauth2_refresh_token`. IMAP and SMTP both
authenticate with XOAUTH2. Roboticus does not send a bearer token over SMTP without
TLS, except to localhost.

### More mail accounts

The mail tools (`search_mail`, `read_mail`, `list_mail_folders`, `move_mail`,
`archive_mail`, `email_inbox`, `draft_email`, `send_email`) can use more than one
account. Add one table for each account. The table holds the connection fields
only: `imap_*`, `pop3_*`, `smtp_*`, `username`, `from_address` and the OAuth2
fields.

```toml
[channels.email.accounts.work]
imap_host = "imap.gmail.com"
smtp_host = "smtp.gmail.com"
username = "bot@work.example"
from_address = "bot@work.example"
use_oauth2 = true
oauth2_token_url = "https://oauth2.googleapis.com/token"
oauth2_client_id = "<client id>"
```

1. Use a name of 1 to 32 characters: lower-case letters, digits, `-` and `_`. The
   first character must be a letter or a digit. The name `default` is reserved
   for the primary account.
2. Store the secrets of the account under `email_<name>_password`,
   `email_<name>_oauth2_token`, `email_<name>_oauth2_refresh_token` and
   `email_<name>_oauth2_client_secret`. The primary account keeps the names above.
3. The agent selects an account with the `account` tool argument. No argument,
   or `default`, selects the primary account.

The inbound email channel uses the primary account only. Mail that arrives in
another account does not reach the agent as a message.

Validate live mail access against an isolated config with:

```sh
roboticus channels mail-smoke --poll --protocol imap
roboticus channels mail-smoke --poll --protocol imap --imap-search all --subject-filter "Roboticus Test"
roboticus channels mail-smoke --poll --protocol pop3
roboticus channels mail-smoke --send-to test-recipient@example.com
```

When using `roboticus config set`, array and table values may be supplied as
TOML literals, for example:

```sh
roboticus config set channels.email.allowed_senders '[]'
roboticus config set channels.email.allowed_senders '["jon@example.com"]'
```

---

## `[browser]` - Native Web Actuation (v1.6.0)

The managed browser lets the agent read, navigate, and actuate on live web pages over the Chrome
DevTools Protocol (fill and submit forms). Opt-in and **shadow-by-default**: an unconfigured or
misconfigured instance never auto-actuates. The runtime connect-or-launches a dedicated-profile Chrome
on `cdp_port` (a persisted profile so a login survives a restart).

| Field | Type | Default | Description |
|-------|------|---------|-------------|
| `enabled` | bool | `false` | Opt into the managed browser and the native `browser_*` tools. |
| `mode` | string | `unset` (fail-closed to `shadow`) | Code-enforced actuation posture: `shadow` (plan-only; all actuation refused - the default and the hard guarantee) or `autonomous` (actuate, still subject to `[approvals]`). Empty/unknown/`assisted` fail-close to `shadow` with a loud startup warning. |
| `cdp_port` | int | `9222` | Chrome DevTools Protocol port to launch/adopt. |
| `backend` | string | `native_cdp` | Browser backend. |
| `headless` | bool | `true` | Run Chrome headless. Set `false` to watch the agent drive a visible window. |
| `require_observed_navigation` | bool | `true` | Read-first contract: `browser_navigate` refuses a URL the agent has not observed on a page it read (permits a site's first entry and any visible link; rejects a fabricated deep URL). |
| `receipt_retention_max_count` | int | `0` | Actuation-receipt screenshots kept under `<workspace>/receipts` before the oldest are pruned. `0` uses the default (300); a negative value keeps every receipt (the audit-evidence window is yours). |

## `[security]` - Security Settings

| Field | Type | Default | Description |
|-------|------|---------|-------------|
| `allowed_paths` | string[] | `[]` | Additional paths allowed for file operations (beyond workspace). |
| `interpreter_allow` | string[] | `[]` | Allowed script interpreters for the bash tool. |
| `script_allowed_paths` | string[] | `[]` | Paths allowed for script execution. Must be absolute paths. Auto-merged into `allowed_paths`. |
| `threat_caution_ceiling` | string | `unset` (External) | Authority a turn is capped at once injection is suspected (in the inbound message OR mid-turn in tool output). One of `External`, `Peer`, `SelfGenerated` - validation forbids `Operator`, so an injected turn can never reach operator authority. |
| `untrusted_taint` | bool | `true` | Limits a turn after it reads text that an outside author wrote: mail, calendar, web pages, Slack reads and MCP results. Workspace files and command output do not count. In such a turn a `RiskDangerous` tool is denied, and an outward tool (a send, an invite, a browser action) needs approval when an argument appears in that text. The approval quotes the value and names its source. Set `false` to turn it off for this agent; boot then logs a warning. |

---

## `[security.filesystem]` - Filesystem Security Settings

| Field | Type | Default | Description |
|-------|------|---------|-------------|
| `workspace_only` | bool | `true` | Restrict file operations to the workspace directory. |
| `deny_on_empty_allowlist` | bool | `true` | When `true` (default), deny all paths when the allowlist is empty (fail-closed). When `false`, fail-open: an empty allowlist does not deny everything. This is valid but unsafe enough that dashboard/API saves require explicit confirmation. |
| `tool_allowed_paths` | string[] | `[]` | Paths allowed for tool filesystem operations. |
| `script_allowed_paths` | string[] | `[]` | Paths allowed for script execution under filesystem security. |

---

## `[wallet]` - Crypto Wallet

| Field | Type | Default | Description |
|-------|------|---------|-------------|
| `path` | string | `~/.roboticus/wallet.enc` | Path to the encrypted wallet file. |

The wallet requires a passphrase set via `ROBOTICUS_WALLET_PASSPHRASE` environment variable. Plaintext wallet storage is rejected.

---

## `[skills]` - Skill Discovery

| Field | Type | Default | Description |
|-------|------|---------|-------------|
| `directory` | string | `""` | Directory to scan for skill files. Empty = no skill loading. |
| `watch_mode` | bool | `true` | Enable filesystem watching for skill hot-reload. |

---

## `[plugins]` - Plugin System

| Field | Type | Default | Description |
|-------|------|---------|-------------|
| `dir` | string | `~/.roboticus/plugins` | Plugin discovery directory. |

---

## `[backups]` - Database Integrity And Backups

| Field | Type | Default | Description |
|-------|------|---------|-------------|
| `enabled` | bool | `true` | Enable daemon-maintenance database integrity checks and verified snapshots. |
| `retention_days` | int | `30` | Remove verified database snapshots older than this many days. |
| `max_count` | int | `24` | Keep at most this many verified database snapshots. |
| `directory` | string | `""` | Optional backup directory. Empty uses `<database-dir>/backups/database`. |
| `database_snapshot_interval_minutes` | int | `360` | Minimum interval between verified SQLite-native database snapshots. |
| `integrity_check_interval_minutes` | int | `60` | Minimum interval between `PRAGMA quick_check` probes. |

Database snapshots are created through SQLite snapshot semantics, verified with
`PRAGMA quick_check`, and pruned only after verification succeeds. Raw
`state.db`/`state.db-wal` file copying is not a valid live backup mechanism.

```toml
[backups]
enabled = true
retention_days = 30
max_count = 24
database_snapshot_interval_minutes = 360
integrity_check_interval_minutes = 60
```

---

## `[mechanic]` - Repair And Quarantine

Mechanic repair is the operator-facing recovery surface for local install,
database-derived, and memory-lifecycle drift. It may disable or remove rows from
runtime influence only through auditable repair primitives.

| Field | Type | Default | Description |
|-------|------|---------|-------------|
| `quarantine_retention_days` | int | `30` | Days to retain mechanic-quarantined rows before they are eligible for permanent purge. |
| `disk_db_snapshot_retention_count` | int | `0` (auto: 3) | Verified database snapshots (`backups/database/*.db`) the `disk` domain keeps (newest-first); older ones are reclaimed. `0` = default. |
| `disk_corrupt_forensic_retention_count` | int | `0` (auto: 1) | Corruption-forensic event sets (`<db>.corrupt.<stamp>.bak`) kept as complete newest sets. `0` = default. |
| `disk_recovery_retention_count` | int | `0` (auto: 3) | Recovery snapshot directories (`recovery/<event>/`) kept newest-first. `0` = default. |
| `disk_adhoc_backup_retention_count` | int | `0` (auto: 7) | Unpruned config-file backup siblings + ad-hoc `backups/` entries kept newest-first. `0` = default. |
| `disk_orphan_profile_min_idle_hours` | int | `0` (auto: 24) | How long a managed browser profile must have gone untouched before it can be proposed for reclaim as orphaned. The LIVE profile is excluded by identity, never by age, so this only guards a browser still writing to a profile the config no longer names. `0` = default. |
| `disk_capture_stray_max_age_hours` | int | `0` (auto: 24) | How old a media-capture scratch directory in the SYSTEM temp area must be before it counts as stranded. An age floor, not a keep-count: every one is meant to be deleted by its creator, so a survivor is a crashed capture. `0` = default. |

Rows copied to mechanic quarantine are still removed from active runtime query
surfaces separately. Quarantine preserves the original row payload for review,
restore attempts, diffing, and lifecycle forensics; it is not a runtime memory
state by itself.

The propose-only `disk` domain reclaims the safety/undo artifacts the mechanic
and config-writer create but never prune: over-retention database snapshots,
corruption forensics, recovery snapshots, unpruned config-file/ad-hoc backups,
orphaned model weights, stranded media-capture scratch directories, and orphaned
managed browser profiles. Retention IS the reversibility - the newest N of each
class (the recovery window) are always retained, so only redundant/regenerable
copies beyond N are deleted; orphaned model weights are re-downloaded on demand.
It is propose-only: the maintenance heartbeat only surfaces the reclaimable
amount, and deletion happens only on an explicit `roboticus mechanic --repair`
confirmation. Every count above resolves `0 → the code default`, so the policy is
config-driven, never a hardcoded literal.

**Orphaned browser profiles.** The managed browser profile lives at
`<workspace>/browser-profile` unless `browser.profile_dir` names another path.
That default has MOVED once (it used to sit beside the config file), and moving
it left the old profile behind - a Chrome profile is hundreds of megabytes and
nothing reopens an abandoned one. The sweep finds them on disk rather than from a
list of previous defaults, so moving the default again cannot strand a profile it
does not know to look for. Three conditions gate a candidate, because deleting
the wrong profile destroys the agent's saved logins: it must carry Chrome's own
profile markers (identity, not name), it must not be the profile this instance
will use (resolved through the same code the daemon launches with), and it must
have been idle for `disk_orphan_profile_min_idle_hours`. A reclaimed profile is
NOT regenerable - any logins saved in it go with it, which the proposal says
plainly.

**Stranded media captures.** `camera`, `video` and `voice` each create a scratch
directory per capture through one shared helper, so every one carries the same
prefix and the sweep can find them by construction. These are the only artifacts
the disk domain reclaims from OUTSIDE the instance tree - which is exactly why
nothing had ever seen them - so the rule is narrow: only prefixed directories
directly in the system temp area, and only past
`disk_capture_stray_max_age_hours`, so a capture running right now is never a
candidate.

**Configured capabilities that cannot work.** The propose-only `capability`
domain answers one question per configured EXTERNAL capability: can it work right
now? It reports expired or missing MCP OAuth grants, MCP servers whose tools have
never been called on a mature instance, `/admit` grants left on a channel that is
no longer configured, a non-loopback `server.bind` (a posture notice, not a
defect), a configured LOCAL speech backend whose executable or model is not on
the box, and an email channel whose password or OAuth2 token is absent from the
keystore. Each of those otherwise surfaces only at the moment it costs something - the tool call fails, the operator speaks and nothing transcribes, the send
fails on a message already composed.

It also reports a **browser that outlived its daemon**. The PID is recorded into
the profile's own launch marker at the moment Chrome is spawned, so finding the
leftover is reading a file and asking the OS whether that process is alive - not
scanning ports, and never naming a process this framework did not start. A
running browser is not by itself a finding: connect-or-launch deliberately adopts
one on restart, and that is what preserves the agent's logged-in sessions. The
finding is a browser nothing will ever adopt - the browser is switched off in
config, or its profile is no longer the one this instance uses. The same recorded
PID is the interlock that stops the disk domain reclaiming a profile a live
browser still has open.

Two rules bound it. It makes **no network calls**: whether a cloud speech backend
or a mail server answers cannot be settled from local state, so it is not asked.
And a check that cannot see its evidence **declines rather than guesses** - with
a locked keystore the credential checks do not run at all, and the report counts
what was actually examined so "nothing found" is never read as "everything is
fine". The local-backend verdict comes from the voice runtime's own resolvers, so
the mechanic can never disagree with what happens when the backend really starts.

**Recurring work that runs but stops producing.** The propose-only `loops`
domain answers the question the `wiring` check passes forever. Wiring asks
whether a feature is on and has EVER run; a loop that ran for months and quietly
stopped leaves a non-empty evidence table, so nothing is reported and the
operator finds out by noticing a stale number. `loops` reports a scheduled job
whose delivery channel is no longer configured (it runs, succeeds, and its output
reaches nobody), an enabled job long past its next run, a job failing every time,
an agency loop that evaluates and proposes nothing across a full window, an
`active` session with no new message for a month (hygiene reaps only *dormant
expired* sessions, so one that never leaves `active` is never reaped), wallet
balances that have gone stale relative to the configured poll interval, and an
inventory of registered guards that have never fired.

That last one is deliberately an inventory rather than a defect: a guard that
never fires is either unreachable or correctly quiet because the shaping upstream
works, and recorded state cannot tell those apart. It is surfaced because a guard
that fires means shaping already failed, so a guard that never fires is the
shortlist worth reading.

**Disposable-scratch convention.** The propose-only `workspace` domain sweeps
files that opt in to the disposable-scratch naming convention - a base name ending
in `.scratch.md` or `.scratch.txt` (e.g. `session-cost-2026-07-09.scratch.md`).
The signal is the author-declared suffix, so an ordinary `.md`/`.txt` working file
is never matched; only files deliberately named as scratch are reclaimed. Like all
workspace-domain actions this is reversible (apply moves the file to the workspace
quarantine, never a hard delete). Name agent-written throwaway notes and
cost-report artifacts with a `.scratch.md`/`.scratch.txt` suffix so the mechanic
can reclaim them.

```toml
[mechanic]
quarantine_retention_days = 30
disk_db_snapshot_retention_count = 3
disk_corrupt_forensic_retention_count = 1
disk_recovery_retention_count = 3
disk_adhoc_backup_retention_count = 7
disk_capture_stray_max_age_hours = 24
disk_orphan_profile_min_idle_hours = 24
```

---

## `[[mcp.servers]]` - MCP Server Entries

Each `[[mcp.servers]]` entry registers a Model Context Protocol server whose tools the
agent can use. Connect and authorize servers with `roboticus mcp auth <NAME>` /
`mcp list` / `mcp test <NAME>` (see the wiki: Skills, Plugins, And MCP).

| Field | Type | Default | Meaning |
| --- | --- | --- | --- |
| `name` | string | `""` | Unique server name (used by the `mcp` subcommands). |
| `transport` | string | `""` | `"stdio"` (spawn `command`) or `"sse"` / streamable-HTTP (connect to `url`). |
| `command` | string | `""` | Executable for a stdio server. |
| `args` | []string | `[]` | Arguments for the stdio `command`. |
| `url` | string | `""` | Endpoint for an SSE / HTTP server. |
| `env` | map | `{}` | Extra environment for a stdio server. |
| `enabled` | bool | `false` | Whether the daemon connects this server on startup. |
| `auth_token_env` | string | `""` | Env var holding a static bearer token (the pre-OAuth path). |
| `tool_allowlist` | []string | `[]` | If set, only these tool names from the server are exposed. |
| `parallel_tool_calls` | bool | `false` | If true, the agent may run this server's tool calls concurrently when one model response contains several. Leave it off unless the server tolerates concurrent calls. |
| `oauth` | bool | `false` | Set by `mcp auth`: the server is authorized via the turnkey OAuth flow; the daemon applies + auto-refreshes the keystore token on connect. |
| `oauth_client_id` | string | `""` | Non-secret dynamically-registered client id (RFC 7591), recorded by `mcp auth` for token refresh. |
| `oauth_token_url` | string | `""` | Non-secret token endpoint (RFC 8414), recorded by `mcp auth` for token refresh. |

The OAuth access/refresh tokens themselves live in the machine keystore, never in the
config file. `mcp auth` performs RFC 9728 → 8414 → 7591 discovery + a PKCE
authorization-code flow; the discovery/registration/token calls are egress-guarded
(private/reserved/metadata addresses are refused).

---

## Additional configuration sections

Beyond the sections detailed above, the `Config` struct (`internal/core/config*.go`)
defines further sections that follow the same validated pattern. They are not yet
documented field-by-field here; the **Settings page** in the dashboard is the
authoritative, always-current surface for every field (it is generated from the struct,
so it cannot drift), and `roboticus config validate` checks any file against it. These
include:

`[approvals]`, `[abuse]`, `[rate_limit]`, `[matrix]`,
`[classifier]`, `[planner]`, `[themes]`, `[dkim]`, `[cors]`, `[revenue]`, `[heartbeat]`,
`[circuit_breaker]`, `[a2a]`, `[context]`, `[context_budget]`,
`[browser]`, `[daemon]`, `[update]`, `[tier_adapt]`, `[personality]`, `[digest]`,
`[compaction]`, `[learning]`, `[multimodal]`, `[voice]`, `[camera]`, `[knowledge]`,
`[workspace]`, `[devices]`, `[discovery]`, `[obsidian]`, `[tool_search]`, `[apps]`.

---

## Agent Self-Service Configuration (`set_config`)

The agent can update its own configuration **at the operator's request**, using the
`set_config` tool - the agent-side equivalent of `roboticus config set`. This exists so
the operator can ask the assistant, in chat, to change a runtime setting (e.g. "raise the
slow-route context budget", "switch the primary model", "lower the tool_search top_k")
without opening a terminal. It is authority-gated and deliberately narrow.

**How it works.** The agent passes a dotted key and a value (e.g.
`context_budget.slow_route_budget = 4000`). The change is validated against the config
schema before it is written, an audit record is kept, and **some keys take effect only
after the next daemon restart** (the agent should say so). The write is serialized against
every other config writer, so a concurrent dashboard/CLI change cannot be lost.

**What it will NOT change (refused by design - the operator must use the CLI/dashboard):**

- **Fund-config** - `[wallet]`, `[treasury]`.
  Fund-moving and spend-cap settings stay operator-CLI-only. This is the same
  *absence-of-capability* guarantee that keeps fund-moving tools off the agent surface:
  the agent cannot redirect funds or raise its own spend caps even if asked.
- **Authority / trust / secrets** - `[security]`, `[server]`, `[a2a]`, `[approvals]`, and
  any `[agency]` authority/autonomy change. The agent cannot escalate its own authority or
  disable a safety control.
- **Keyed / map-typed sections** - e.g. `[providers.<name>]`. Setting one field through the
  tool would replace the whole map and drop the other entries; edit these via the dashboard
  (which sends the full object) or `roboticus config`.
- **Fail-open security toggles** and **unknown sections**. An unknown or misspelled section
  reports an honest **"no change"** rather than a false success.

When a change is refused, the agent reports the refusal reason and points the operator at
the CLI. Two read-only companions round out the self-service surface: **`mcp_status`**
(which configured MCP servers still need authorizing) and **`provider balance`** (remaining
account credit for a provider).

---

## Validation Rules

The configuration is validated on load. Validation errors prevent startup.

1. `models.primary` must be non-empty
2. `database.path` must be non-empty
3. `server.port` must be 1-65535
4. `server.bind` must be a valid IP or `"localhost"`
5. `server.cron_max_concurrency` must be 1-16
6. `agent.autonomy_max_react_turns` must be >= 0 (`0` = auto)
7. `agent.autonomy_max_turn_duration_seconds` must be > 0
8. `session.scope_mode` must be `"agent"`, `"peer"`, or `"group"`
9. Memory budgets must sum to 100.0 (± 0.01)
10. `treasury.per_payment_cap` must be > 0
11. `treasury.minimum_reserve` must be >= 0
12. If `security.filesystem.deny_on_empty_allowlist` is `false` (fail-open), validation still passes, a warning is logged, and dashboard/API saves require explicit unsafe-action confirmation
13. All `security.script_allowed_paths` must be absolute paths
14. `models.routing.mode` must be `"primary"`, `"fallback"`, `"auto"`, `"routed"`, or `"metascore"`
15. `models.routing.confidence_threshold` must be [0.0, 1.0]
16. `models.routing.accuracy_floor` must be [0.0, 1.0]
17. `models.routing.canary_fraction` must be [0.0, 1.0]
18. `canary_model` required when `canary_fraction > 0` (and vice versa)
19. `canary_model` must not appear in `blocked_models`
20. `per_provider_timeout_seconds` must be >= 5

## Tilde Expansion

All path-valued fields support `~` prefix expansion to the user's home directory. Expansion is applied during config loading, before validation.
