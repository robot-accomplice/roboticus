# Local Models And Hosting

Roboticus is local-first about models. It can run a bundled local inference host,
route to external local backends as first-class peers, and recommend models per
use-case from recorded benchmark evidence. Model management lives in the CLI and,
as of v1.3.0, in a dedicated **Models page** in the Web UI (decomposed out of
Settings) with Catalog, Providers, Routing, and Comparison views plus local-host
management; the CLI remains a first-class surface for the same operations.

## Bundled Local Hosts

Roboticus manages two loopback `llama-server` sidecars, both serving SHA-pinned
GGUF models over an OpenAI-compatible API. They are loopback only and never
exposed.

The embedding sidecar serves the local embedding model so behavioral-correction
guards can run at semantic strength. Pull it with:

```bash
roboticus models provision-embedder
```

This resolves the configured local embedding provider (the bundled llama.cpp embedder sidecar, serving a nomic GGUF, by default; Ollama was decommissioned in v1.2.0) and
ensures its embedding model is present. When a local embedder is reachable with
its model, the guards run at semantic strength; otherwise they fall back to the
deterministic n-gram floor. Cloud embedders need no pull and are rejected by this
command. To check the embedder as a release gate:

```bash
roboticus models embedder-check
```

The chat host extends the same sidecar substrate to also serve generation: a
roboticus-managed `llama-server` process serving a SHA-pinned chat GGUF, registered
as a local provider (`bundled-llama.cpp`, the same name the embedding sidecar uses)
the router can route to. It runs with no Ollama and no API key. The model downloads
and is SHA-verified on first start.

The mechanic owns the chat host's invocation tuning so it adapts to the machine
rather than using fixed flags. The `llama-server` context window (`--ctx-size`) is
derived from available RAM and clamped to a safe ceiling, because an oversized KV
cache OOM-kills the sidecar on a small host; flash attention is enabled only on a
backend that supports it (Metal) and is fail-safe off elsewhere, because the flag
can fail the launch outright on an unsupported backend. `roboticus mechanic` reports
both, marking each `auto` (host-derived) or `override` (operator-pinned), so you can
see what the host chose versus what you fixed.

`roboticus setup` offers to install an always-runnable FLOOR model (~1GB, runs on
any machine) as a local bootstrap, writing `[models.local_chat_host]` when you
accept. Once roboticus is running, the agent helps you choose a model suited to your
hardware, GROUNDED in real facts rather than guesswork. While it is still on the
floor bootstrap and your machine can run something better, it will proactively offer
the upgrade once on a normal turn (not nagging every turn); you can also just ask. It
uses two tools:

- `recommend_local_model` (read-only) reports detected RAM and CPU plus the curated
  catalog (each model's size, the RAM it needs, and whether it fits this machine)
  and the deterministic best fit. The best fit is **speed-aware**, not just
  RAM-aware: the pick is discounted by how fast this machine's inference backend
  actually runs, so a model is only recommended if the box can run it at interactive
  speed. A discrete NVIDIA/AMD GPU gets the larger tier (RAM is the constraint); an
  Apple/integrated (Metal/Vulkan) or CPU backend is capped to a smaller model it can
  actually run, so a 16 GB laptop with a slow backend is never handed a 7B it holds
  in memory but runs at tens of seconds per turn. The model uses this to advise; it
  does not invent model names or sizes.
- `set_local_model` switches the bundled chat host to a catalog model and enables it,
  only when you ask. It writes through the validated config path and is constrained
  to catalog entries, so the agent cannot pin an arbitrary or unverified download.

The catalog spans clean-license (Apache-2.0 / MIT) Q4_K_M instruct models, from the
~1GB floor up through larger models for workstations. The host is off until enabled,
so existing installs are unaffected until you opt in. A switch takes effect on the
next restart (the router and host are built once at boot); the chosen model downloads
and is SHA-verified on first start. You can still pin any model directly via the
config GGUF spec, which takes precedence; if the host is enabled without a configured
model it falls back to the floor, and if no model is resolvable it honestly resolves
to disabled rather than inventing a route.

### Deterministic local tool-calling (LittleLamb)

Small local models are unreliable at emitting well-formed tool calls, so when the
bundled chat host is enabled Roboticus runs a grammar-constrained tool-caller
(LittleLamb) as the default tool-decision path. On a turn where the model produced
no native tool call, LittleLamb asks the same bundled sidecar - under a strict JSON
grammar - whether the turn needs one of the on-surface tools, and if so forces a
single valid call. Local tool-calling no longer depends on each model emitting
perfect tool syntax.

It only steps in when the model actually punted: an empty, placeholder, promissory
("let me check…"), or false-capability-denial ("I can't access that") draft. A
substantive direct answer is trusted and kept as-is - LittleLamb never second-guesses
a good answer into an unneeded tool call, so a correct reply is never degraded. It is
fail-open (a sidecar hiccup just leaves the turn on the normal path) and every
decision is recorded in turn diagnostics. It is on by default with the chat host; set
`enable_constrained_caller = false` under `[models.local_chat_host]` to opt out.

## External Backends Are First-Class Peers

Ollama and external OpenAI-compatible local servers (llama.cpp, sglang, vllm,
docker-model-runner) are first-class providers, not fallbacks. They ship as
bundled provider defaults, and your own config always takes precedence. To see
what is reachable:

```bash
roboticus models scan            # scan all providers for available models
roboticus models scan <provider> # scan one provider
```

Local OpenAI-compatible servers do not reliably honor `tool_choice=required`, so
Roboticus downgrades required to auto on the wire for them and lets the
truthfulness guards judge the answer rather than hard-failing the turn.

### Declarative Model Profiles, Context Probing, And Sidecar Escalation

Model-family behavior is declared in profiles rather than scattered through
conditionals. For example, the Gemma 4 profile enables `silent_tool_calls`
progress support so tool-calling turns narrate progress cleanly. For
`llama-server` backends (including GGUF aliases), Roboticus probes `/props` to read
the true active `n_ctx` window instead of guessing.

Every turn tracks prompt token budgets through a live `ContextLedger` and
classifies `context_pressure` strictly relative to the active model window
(`high` and `critical` reflect real window occupancy, not raw tool counts).
Roboticus also supports an optional auxiliary controller sidecar slot with a shadow
escalation evaluator for measuring local-to-cloud escalation policy without
disrupting live turns.

## Choosing A Model

One command - `roboticus models recommend` - is the unified "what should I run on
this box?" advisor, across three horizons (the former `models suggest` and `models
whichllm` commands are folded in as flags):

```bash
roboticus models recommend              # default: rank recorded evidence into per-use-case picks
roboticus models recommend --scan       # probe configured providers, rank + interactively apply a chain
roboticus models recommend --discover   # rank installable HuggingFace models for this host's RAM (external whichllm; needs uv)
```

The default mode ranks the recorded per-(model, intent) benchmark aggregates into
up to three LOCAL and three CLOUD recommendations per use-case: coding,
general-purpose assistant, and chat bot. It is deterministic over existing
evidence: no model is asked, no benchmark is run, and the dynamic router is not
changed. Models without enough recorded observations on a use-case's key intents
are omitted rather than guessed, so the coding pick is grounded in the recorded
coding signal rather than a generic average.

`--scan` probes the configured providers, ranks the available models by quality
baseline, locality, and cost, and offers to apply the chain to your config.
`--discover` reaches beyond the curated catalog to the broad benchmark-ranked
HuggingFace universe, budgeted to this host's measured available RAM.

`suggest` probes all configured providers for available models, scores them using
quality baselines, locality, and cost, then presents an interactive
recommendation with rationale. You can apply the suggestion to your config, merge
it with existing fallbacks, or copy a TOML snippet.

## Building The Evidence

The recommendations are only as good as the recorded benchmarks. Establish them
with:

```bash
roboticus models exercise            # exercise every configured model
roboticus models exercise <model>    # re-baseline a specific model
```

`exercise` runs models through the 35-prompt matrix across seven intent classes
(Execution, Delegation, Introspection, Conversation, Memory Recall, Tool Use,
Coding) and produces per-intent quality and latency scorecards. The cross-model
comparison table is always shown because absolute scores are meaningless without
peer context; exercised models are starred so you can see a fresh run against the
full baselined landscape. Useful flags include `-n N` for repeated runs,
`--intent NAME` or `--prompt ROW` for a focused slice, `--new-only` to resume
missing rows, and `--flush` to clear prior observations first. Run exercises on
your dev/test instance with the host quiesced, not against production state.


### What Counts As A Pass

An evaluable benchmark row is scored for quality between 0 and 1, and it counts
as **passed when its quality is at or above the default pass floor of `0.50`**.
Anything below that is recorded as a failure: the runtime default must not call
sub-`0.50` output successful. The floor is currently fixed rather than
configurable, so every model is judged against the same bar and scorecards stay
comparable across runs and across machines.

The floor applies to rows the harness could actually evaluate. A row that failed
for a framework reason -- a refused tool, a malformed request, a provider fault --
is attributed to the framework rather than scored against the model, so a broken
harness cannot quietly depress a model's score. `roboticus models rescore`
re-applies the current rubric and this same floor to already-persisted rows, which
is how a scoring fix is applied to history without re-running every model.

Related commands: `roboticus models list` (scorecards and routing strategy),
`roboticus models diagnostics` (routing diagnostics), `roboticus models rescore`
(rescore persisted rows with the current rubric), and `roboticus models reset`
(clear persisted exercise evidence for a model or all models).

## Pruning And Lifecycle

As the scorecard accumulates and the routing chain changes, three commands keep
the model set and its disk footprint honest:

```bash
roboticus models list --include-inactive   # reveal scorecard rows outside the active chain
roboticus models remove <model>             # drop a model from routing + clear its settings
roboticus models gc                          # reclaim disk from orphaned GGUF weights (dry run)
```

By default `models list` shows only active models: entries in the configured
primary/fallback chain whose provider is present in config. `--include-inactive`
adds the historical scorecard rows for removed models or providers no longer in
config, with a `ROUTE` column so you can tell routed models (prune them with
`models remove`) from history-only rows (clear them with `models reset`).

`models remove <model>` (alias `delete`) drops a model from the primary/fallback
chain and clears its per-model settings (policy, role eligibility, overrides,
timeouts). If the removed model was the primary, the first fallback is promoted;
at least one model must remain configured. It is alias-aware, so `ollama/x:latest`
matches a configured `ollama/x`. The change takes effect on the next daemon start.

`models gc` reclaims disk from downloaded GGUF weights in the instance embedder
directory that are no longer in active use. It never touches the bundled embedder
or the enabled chat-host model, and a reclaimed weight is re-downloaded
automatically if its model is re-enabled. It is a dry run by default; pass `--yes`
to actually delete.

## Troubleshooting

- If `recommend` omits a model on a use-case, it lacks enough recorded
  observations on that use-case's key intents. Run `exercise` for that model.
- If behavioral-correction guards seem weak, confirm the embedder is provisioned
  with `roboticus models embedder-check`; the n-gram floor is the fallback, not
  the intended strength.
- If the bundled chat host is not routing, confirm it is enabled in config
  (`[models.local_chat_host] enable = true`). The default model downloads on first
  start, so a new install may still be fetching or verifying it; check the logs.
  If disabled, it resolves to no route by design rather than inventing one.
- A model that is unconfigured, unreachable, token-exhausted, or auth-blocked
  should not be labeled healthy. Check `roboticus models diagnostics`.
