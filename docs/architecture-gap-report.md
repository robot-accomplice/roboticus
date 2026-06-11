# Architecture Gap Report: Go Implementation vs Rust Reference

**Date**: 2026-04-19
**Auditor**: Automated deep audit (3 parallel agents)
**Scope**: Connector-factory compliance, security architecture, tool execution, context management, real-time transport, agentic retrieval architecture
**Reference**: sibling checkout `roboticus-rust/ARCHITECTURE.md` (path on disk depends on your workspace layout)

---

## Executive Summary

The Go implementation achieves **full structural compliance** with the connector-factory pattern. The pipeline is the single source of truth for business logic, all 8 entry points use `RunPipeline()`, and architecture tests enforce connector thinness. **All 7 original systemic gaps are now CLOSED** (v1.0.1 + v1.0.2 + v1.0.4), and the broader parity-forensics program has now been distilled into final validated or explicitly deferred dispositions rather than exploratory runtime-classification seams.

v1.0.5 introduced the **agentic retrieval architecture** scaffold — decomposer, router, reranker, context assembly, reflection, and working-memory persistence. v1.0.6 has now carried that scaffold much farther into runtime reality: router-selected retrieval modes influence actual tier retrieval, semantic / procedural / relationship / workflow reads are HybridSearch-first with per-tier `retrieval.path.*` trace attribution, semantic and relationship evidence preserve stronger provenance/freshness signals, the verifier consumes pipeline-computed task hints and claim-level proof obligations, a persisted graph-fact store now exists in production with reusable traversal APIs, and enriched episode distillation now promotes recurring canonical triples into `knowledge_facts`. v1.0.7 then closed the remaining architecture-led retrieval seams with explicit fusion, optional LLM reranking, and semantic FTS cleanup instead of residual heuristic SQL.

The parity-driven remediation effort also clarified several ownership seams that
older architecture docs had left too generic:

- **Request construction is now a first-class architecture seam.** Tool pruning,
  memory preparation, checkpoint restore, and prompt assembly converge into one
  `llm.Request`, and the request builder is now expected to preserve the latest
  user message, align prompt-layer tool guidance with the structured tool list,
  and drop empty compacted history before inference. Baseline/exercise now uses
  that same runtime request path rather than a direct-LLM bypass.
- **Pipeline stages must not pre-compact session history.** The pipeline may
  classify context pressure and record diagnostics, but it must not rewrite
  durable session messages before the agent request builder assembles the final
  `llm.Request`. Pre-compaction destroys topic tags and current-session
  continuity evidence before the builder can rank, cap, and attribute context
  correctly.
- **Context pressure must be request-footprint truth, not dashboard inference.**
  The final `llm.Request` assembly path owns token-footprint attribution for
  system/personality prompt, tool definitions, active memory, memory index,
  ambient runtime/checkpoint notes, transient execution overlays, conversation
  history, latest user input, and unused budget. Dashboard Context views and
  RCA reports may project that artifact, but they must not reconstruct context
  pressure from incomplete `context_snapshots` rows or generic "high pressure"
  labels. The denominator is the active turn envelope budget unless provider
  model-catalog metadata explicitly supplies a larger model-native context
  window.
- **Context pressure must degrade elastic overhead before damaging the task.**
  Operator-authored messages remain non-negotiable continuity inputs. The
  latest user message is the hardest invariant, but older user messages may
  also contain active session constraints, correction context, or task state
  that cannot be safely rewritten by lossy prompt compression. Assistant
  history, memory, ambient notes, overlays, and unpinned tool definitions are
  the elastic request surfaces. When fixed prompt overhead would exhaust the
  active turn envelope, the request builder must trim or classify that overhead
  deterministically and persist the final footprint so RCA can distinguish
  model weakness from framework pressure.
- **Session reload must preserve the recent continuity tail.** Any bounded
  history load from durable `session_messages` must select the newest relevant
  messages and then present them chronologically. Loading the oldest prefix of a
  long session erases live pending actions, corrections, and latest tool
  observations, which makes state-based continuity impossible and incorrectly
  routes short confirmations into generic conversation.
- **Large context should remain inspectable environment, not prompt bulk.**
  The RLM extraction for v1.0.8 supports the pre-existing Roboticus
  memory-as-index/tool architecture. Context-as-Environment Mode is the
  preferred direction for repositories, vaults, memory stores, trace sets, and
  benchmark artifacts. The model should receive task, metadata, bounded tools,
  selected evidence, and typed intermediate state. It should not receive a
  lossy generic summary as the first move, an unbounded corpus dump, or forced
  long-term memory injection. Recursive model calls remain deferred until RCA
  and soaks can prove marginal value.
- **Topic and reflection continuity are elastic evidence, not mandatory bulk.**
  Long conversations may need short continuity hints when returning to older
  topics, but the request builder is not allowed to inject every off-topic
  summary or reflective artifact by default. Topic summaries, reflection
  excerpts, and similar continuity aids must be relevance-ranked, budget-capped,
  and visible in the request-footprint artifact so RCA can tell whether a
  failure came from missing continuity, excessive framework context, or model
  behavior.
- **Current-session topic anchors are working-memory evidence.** A user-defined
  narrowed concern, named hypothesis, or thread label established during a
  broad-to-narrow conversation must remain available as a compact hint when a
  later turn returns after tool-use or by-the-way interruptions. This is not
  canned prose and not long-term memory retrieval; it is active session state.
- **Explicit named concerns outrank incidental labels.** Hyphenated words in a
  transcript are not all equal. When the user explicitly says that a narrowed
  concern, hypothesis, or thread topic has a name, that named concern is the
  continuity anchor to prefer on return-to-topic turns, and incidental labels
  from tool interruptions or side topics must not dilute that hint. Earlier
  broad brainstorm summaries remain available as background evidence, but they
  must not be presented as the answer to what the topic narrowed to.
- **Turn analysis must expose one stable operator-facing payload.**
  `/api/turns/{id}/analyze` may include compatibility aliases, but the route
  boundary owns the canonical analysis summary and recommendation list. The
  dashboard must not have to guess whether `analysis`, `summary`,
  `heuristic_tips`, or `recommendations` is the authoritative field for the
  same analyzable turn.
- **Workflow control-plane seams are now part of architecture truth.** Release
  publication, repository-dispatch notifications, prerelease gating, security
  tool installation, and release-completion reporting are not allowed to depend
  on hidden third-party action context or floating tool versions. Active
  workflows must derive one explicit tag authority for reruns, pin critical CLI
  tooling, and self-evaluate the published release object instead of treating a
  green publish step as sufficient proof.
- **Low-level utility ownership is sharper.** Storage-layer repositories are not
  allowed to depend on `internal/agent/*` helpers for generic concerns like
  content hashing. Shared primitives such as hashing, normalization, and ID
  formatting must live at or below `internal/core`, or low-level dependency
  direction starts drifting upward.
- **Continuity and learning are now explicitly artifact-driven.** Reflection,
  executive growth, checkpoints, and consolidation are expected to consume
  structured turn artifacts (`tool_calls`, `pipeline_traces`,
  `model_selection_events`, structured `episodic_memory.content_json`) instead
  of re-deriving durable state from lossy text summaries.
- **Magic phrases are diagnostic hints, not control flow.** v1.0.8 continuity
  failures showed that exact operator phrases such as `please do` cannot be the
  mechanism that decides whether an agent resumes work, asks a question, or
  resets to social chat. Free-form text may still require lexical detectors, but
  the primary decision must come from structured state: prior task, prior
  assistant action candidates, observed tool/capability evidence, unresolved
  gaps, and whether the new user turn is a correction, cancellation, new task,
  or continuation. Phrase catalogs without that state are architecture debt.
- **Ubiquitous language is now architecture-owned.** v1.0.8 adds
  `docs/ubiquitous-language.md` so terms such as Connector, Factory, Unified
  Pipeline, R-TEOR-R, ROVER, Memory Curation, Memory Consolidation, selected
  tool surface, provider pack, RCA, and repair primitive have one source of
  truth. Terminology drift is not cosmetic when it changes ownership
  boundaries.
- **Security/policy truth ownership is sharper.** Stage 8 owns claim
  composition, policy/tool runtime own what actually happened, and
  post-inference guards are no longer allowed to overwrite legitimate
  policy/sandbox denials with fabricated canned outcomes.
- **No canned operator-facing output (permanent).** User-visible text must not
  be augmented with fixed template prose after inference except when an external
  protocol mandates a specific body; grounding remains model output, tool
  results, and structured errors (`ARCHITECTURE.md` §0, `architecture_rules.md`
  §4.0).
- **Webhook ingress ownership is sharper.** Telegram and WhatsApp routes no
  longer own transport JSON parsing; adapters own normalization and WhatsApp
  verification/signature checks, while routes only bridge normalized inbound
  messages into the pipeline.
- **Route-admin connectors must stay thin even when they expose many surfaces.**
  Admin policy, benchmark/exercise, and dataset export endpoints are not
  allowed to accrete into one giant route file that becomes a de facto service
  layer. Shared helpers may exist in `routes`, but the connector surface must
  remain split into bounded files so ownership still reads as connector logic
  instead of leaked business flow. Architecture enforcement must follow that
  connector surface rather than pinning the unified pipeline-path requirement
  to one historical filename after the split.
- **Connector helpers are not application services.** v1.0.8 clarified that the
  connector-factory rule is about executed responsibility, not helper file
  location. Non-turn command/query routes may delegate to connector-agnostic
  state, core, or application services, but they may not execute domain
  defaults, domain validation, state merge, rollback, dynamic domain querying,
  or string-prefix domain error classification through route-local helpers.
  Cron delivery commands now live in `internal/cronstate`; config-section apply
  ownership and typed validation errors now live in `internal/core`.
- **Connector debt closure requires single-path runtime execution.** The
  v1.0.8 connector audit moved the high-priority legacy debt behind shared
  seams: plugin install/control in `internal/pluginstate`, trace
  query/classification in `internal/tracestate`, workspace/channel projections
  in `internal/workspacestate`, feedback mutation in `internal/sessionstate`,
  and theme catalog/lifecycle/asset ownership in `internal/themestate`.
  Static route fitness tests now block the historical debt patterns from being
  reintroduced in non-test route files.
- **Agency/autonomy UI mutation is authority-control, not generic settings.**
  The dashboard may render finite agency/autonomy controls, but writable
  changes travel as websocket/control-channel commands and delegate to the
  central config/policy service with explicit authority confirmation. Ordinary
  `/api/config`, `/api/config/raw`, dashboard-only state, or agency-specific
  REST endpoints are not allowed to raise authority.
- **Local first-party process surfaces use direct local seams.** CLI, TUI,
  mechanic, benchmark, upgrade, and similar local process surfaces must not call
  Roboticus `/api/**` as an internal loopback transport or route through
  browser-only websocket/webchannel seams. They call shared application
  services, local repositories, or `pipeline.RunPipeline()` directly. The
  browser dashboard remains websocket/webchannel-backed because it cannot import
  local Go internals.
- **Artifact-write truth is destination-scoped.** Operator-facing claims that a
  note, document, report, or file was written must be supported by typed
  artifact-write proof at the requested/resolved destination root. A successful
  write elsewhere is still a tool event, but it is not proof that the requested
  vault or folder was updated.
- **Database survivability is maintenance-owned.** The daemon maintenance
  heartbeat and storage layer must own periodic database integrity probes,
  SQLite-native verified snapshots, WAL-safe backup semantics, derived-index
  repair, and backup retention. Release scripts and soak runners may require a
  healthy source database, but they must not be the only components that discover
  corruption.
- **Benchmark route sub-surfaces stay bounded.** Exercise execution,
  historical rescore, scorecard reads, and RCA/classification views are distinct
  connector surfaces even when they share persistence helpers. Rescore logic is
  not allowed to accrete inside the main exercise route file merely because it
  operates on exercise rows; bounded files are part of keeping the connector
  layer honest.
- **CLI local-state reads must not depend on the external API surface.**
  Cached wallet balance/address inspection is a local-state projection over the
  configured database. The API route and CLI may share a wallet-state producer,
  but the CLI is not allowed to require `/api/wallet/*` for data already owned
  by the local store.
- **Memory CLI inspection is local-state, not daemon API ownership.**
  Working, episodic, semantic, search, and analytics reads are DB-backed
  memory projections over the configured store. The API routes remain external
  connectors over equivalent persisted memory data, while live curation and
  reindex operations stay explicit daemon-control exceptions until mechanic
  owns the safe local repair and memory-curation execution seam.
- **Agent registry CLI inspection is local-state, not API ownership.**
  Agent inventory is a DB-backed registry projection, not daemon HTTP data.
  The CLI, API routes, and dashboard/webchannel producers may share one
  registry read model, but `roboticus agents list` must not require
  `/api/agents` for persisted orchestrator/subagent truth. Live start/stop
  controls remain explicit daemon-control exceptions until the control seam is
  extracted.
- **Agent status local snapshot is not a daemon health API client.**
  `roboticus status` must not treat `/api/health` as mandatory just to show
  persisted local state. It may report live-only daemon facts as `unknown` or
  add a future explicit daemon-status mode, but the default CLI snapshot owns
  config and DB-backed summaries locally through a shared status-state
  projection.
- **Skill inventory reads are local state, not daemon API probes.**
  Loaded skill list/detail/export/catalog commands are read-side projections
  over the configured local store and must not call `/api/skills*`. Runtime
  reload/install/activate remains a documented control seam until the runtime
  refresh protocol has a secure non-API command path.
- **Plugin inventory reads use the configured manifest registry, not API
  loopback.** The installed plugin list/detail view is a read-side projection
  over configured plugin manifests and the shared registry construction policy.
  The daemon and CLI must build that registry through one internal producer so
  allow/deny lists, permission policy, manifest validation, and tool discovery
  do not split. Live install/enable/disable/uninstall remains runtime-control
  work until a secure non-API control seam exists.
- **Channel read-side truth is split from live adapter control.**
  Channel configuration and dead-letter inspection are local-state reads.
  CLI channel list/health/dead-letter commands must use config and the
  delivery queue store directly, while test sends, replay, and adapter lifecycle
  remain explicit live-control seams until channel services are extracted.
- **Admin stats is a local metrics aggregation, not an API fan-out.**
  Cost, cache, and efficiency summaries are persisted state. The legacy
  `admin stats` convenience command must aggregate the same local metrics
  readers used by `admin metrics` instead of calling `/api/stats/*`; live
  capacity remains a daemon-observability exception.
- **Session CRUD belongs to the session repository, not HTTP loopback.**
  CLI session list/show/export/create/delete operations are persisted session
  state operations and must use local session state/repository seams. Nickname
  backfill remains live daemon work only because it may require model-backed
  generation.
- **Persisted scheduler CRUD is not daemon execution.** CLI scheduler
  list/history/create/delete operations are durable schedule state and should
  use the local scheduler repository. `run now` and recovery remain daemon
  control because they execute live work.
- **Verification coverage must derive one canonical subgoal set.** The verifier
  and executive-plan seam is not allowed to count both the unsplit whole prompt
  and the later conjunction-split parts as separate requested subgoals. Coverage,
  action-plan checks, unresolved-question growth, and retry guidance must all
  consume one canonical set or the system creates fake `2/3` failures from its
  own parser instead of the model response.
- **Verification must distinguish task content from output-shape directives.**
  Clauses such as `return only the number`, `reply on one line`, or other
  response-shape instructions are not independent semantic subgoals. The prompt
  contract must parse those once and feed the same normalized directive set into
  verifier coverage, direct-response shaping, and retry guidance so the system
  does not manufacture false subgoal failures from formatting instructions.
- **Formatting-only directives must not become durable executive state.**
  Output-shape setup prompts such as `reply only with noted` or `return only
  the number` are not unresolved business obligations. The same canonical
  formatting-directive normalization seam must feed executive growth so those
  directives never open unresolved questions that later poison continuity
  verification.
- **Continuity turns must treat session history as first-class evidence.**
  Questions like `what codename did I tell you to remember` or alias-driven
  follow-ups such as `create the quiet ticker` are not supposed to depend on
  generic memory search artifacts or `no evidence found` gaps when the required
  facts already exist in durable session history. Verification and retrieval
  policy must share one continuity contract for that seam.
- **Mutation guardrails must use bounded continuity, not a tiny fixed prompt
  count.** Tool-level mutation validators, such as cron creation payload
  grounding, must evaluate the current request against a bounded recent session
  context large enough to include explicit operator definitions separated by
  normal conversational turns. A valid alias like `quiet ticker = schedule
  every 5 minutes with payload record tick` must not be rejected merely because
  several acknowledgements occurred between definition and execution.
- **Mutation finalization must carry observed details forward.** Once a
  mutation tool succeeds, the final assistant answer must preserve the observed
  details that answer the operator's request. Scheduling requests that ask what
  was scheduled cannot pass by saying only that the task is complete while
  omitting the concrete schedule, job name, or job identifier returned by the
  cron tool.
- **Continuity evidence outranks generic retrieval gaps.**
  When the verifier has canonical continuity evidence from the current session,
  stale `[Gaps]` markers from unrelated retrieval are not allowed to force
  degraded uncertainty language on otherwise well-supported recall answers.
- **Memory absence must not masquerade as evidence failure.**
  Retrieval assembly and verifier policy are not allowed to treat an empty
  episodic / semantic / procedural / relationship tier as proof that the answer
  lacks required support. Memory influence must be triadic: contradiction lowers
  confidence, irrelevant/absent memory is neutral, and reinforcing memory raises
  confidence. Derivable results such as arithmetic, current runtime inspection,
  and direct code reasoning stay neutral when prior memory is absent.
- **Post-observation reasoning must not collapse back into generic execution
  inference.** Once a turn has produced authoritative tool-backed evidence, the
  next phase is not a fresh execution attempt. It is a narrower reflection seam:
  interpret what happened, validate whether the observed result satisfies the
  task, refine operator presentation, and decide explicitly whether any further
  execution is justified. Successful execution is not allowed to be erased by a
  later open-ended inference pass, provider/protocol mismatch, or generic retry
  path. When reflection does need another model call, that call must operate
  under the reflect contract rather than silently reopening the whole
  think/execute loop.
- **Reflection must consume canonical `TOTOF` state, not provider-fragile raw
  replay.** The reflective `R` in `R-TEOR-R` must receive:
  - task
  - authoritative observed results
  - tool outcomes
  - open issues
  - bounded finalization instruction
  Provider/model adapters may render that state differently depending on
  transcript/tool-call semantics and thinking-mode behavior, but the canonical
  reflection input is not allowed to depend on replaying the raw assistant
  tool-call transcript verbatim.
- **Reflection continuation must remain explicit.** If reflective `R` decides
  more execution is required, that decision must be explicit rather than
  implied by generic loop re-entry. The explicit signal may be textual
  (`CONTINUE_EXECUTION ...`) or structural (a reflect response that returns
  tool calls). Both are continuation signals, not final operator output.
- **Reflection must honor typed proof obligations before finalizing.** Pipeline
  task synthesis owns the classification that a turn requires action-specific
  proof such as `artifact_write`. That obligation must be carried as typed
  session state into the agent loop. Reflective `R` is not allowed to convert
  read-only exploration, search results, or failed tool attempts into a
  successful artifact-creation claim when the matching typed proof is absent.
  It must either continue from canonical continuation state or report the
  concrete blocker from tool/policy/sandbox evidence.
- **Post-reflection validation is not allowed to reopen generic inference.**
  Once the trailing reflective `R` has produced a final operator answer after
  successful `E/O`, any remaining validation or verifier concerns must either:
  - be recorded as diagnostic concerns without another model call, or
  - be handled by a reflection-scoped correction path that consumes canonical
    reflection state rather than raw assistant/tool-call replay.
  The pipeline is not allowed to take a successful reflective finalization,
  append a generic verifier retry prompt, and send the whole session history
  back through ordinary inference semantics. That violates the `R-TEOR-R`
  boundary, reintroduces provider-fragile transcript state after successful
  execution, and lets a late protocol failure erase a turn that had already
  completed its real work.
- **Reflection continuation must not fall back to raw session replay.**
  When the reflective `R` explicitly determines that more execution is
  required, the continuation step is not allowed to append a prose system note
  and jump back into ordinary `think` semantics over the full session history.
  Reflection continuation must consume a canonical continuation artifact derived
  from the same `TOTOF` state plus the explicit remaining-work reason, and
  provider/model adapters must render that artifact safely for the active
  thinking/tool-call mode. Otherwise a successful `E/O/R` cycle can still be
  lost when continuation inherits provider-fragile assistant/tool-call replay.
- **Guard and verifier findings must become contract evidence, not prose
  substitutions.** The ABC paper, ["Agent Behavioral Contracts: Formal
  Specification and Runtime Enforcement for Reliable Autonomous AI
  Agents"](https://arxiv.org/pdf/2602.22302), is useful because it exposes the
  weakness in the current guard seam: `violations`, `retry`, and `reason` are
  insufficient RCA evidence. v1.0.8 uses the existing canonical diagnostics
  event stream as the first contract-event seam. Guard/verifier findings must
  carry contract id/group, `R-TEOR-R` phase, hard/soft/neutral severity,
  precondition state, violation state, recovery action, recovery
  attempt/window, outcome, and confidence effect. This is intentionally not a
  broad DSL yet; it is a diagnostic data model that lets RCA distinguish hard
  failure, recoverable deviation, neutral non-events, and drift over time.
- **Canned guard rewrites are an architecture violation.** A guard may strip
  unsafe internal markers, request scoped recovery, block with structured
  failure evidence, or preserve the best available observed answer with RCA
  concerns. It may not replace the model's answer with fixed user-facing prose
  authored inside the guard implementation. Operator-facing wording belongs to
  the normal response path or an approved policy/refusal surface, not a hidden
  fallback string.
- **Output-shape requests are enforceable contracts, not style preferences.**
  When the operator asks for a count-only answer, one sentence, one line, JSON,
  bullets, or another bounded response shape, that shape is part of the turn
  contract. Prompt guidance is not sufficient; the post-inference guard seam
  must validate the returned shape against the normalized directive and request
  scoped recovery when the model wraps an otherwise correct answer in prose.
  Enforcement must not rewrite the answer into canned text; it either accepts
  the model output, retries with the violated shape contract, or reports a
  structured guard failure.
- **Evidence-derived aggregates are allowed when the output contract is
  stricter than the model's prose.** If the current turn has typed inspection
  evidence for an aggregate the operator explicitly requested, such as a
  count-only filesystem prompt backed by `glob_files` metadata, the runtime may
  project the bare aggregate from that evidence. This seam must never invent
  explanatory prose or unstated facts; it only emits the derived value that can
  be traced to current-turn tool output.
- **Action-bearing prompts require action-specific evidence.** A ReAct loop,
  runtime-context lookup, memory recall, skill discovery call, or other generic
  introspection step proves that the framework was active, not that the
  requested work was performed. If the turn asks to use a browser, schedule a
  cron, inspect files, invoke a skill/tool, or perform another concrete action,
  the guard/verifier seam must compare the requested capability class with
  selected tools and actual tool results. The final answer can pass only when
  a matching action tool succeeded, a concrete policy/tool/provider result
  blocked the action, or the task was genuinely non-executable. Generic
  confirmation requests and "I will do this next" prose are failures unless the
  missing detail is truly unresolved.
  This evidence guard is downstream of tool-surface establishment: if pruning
  fails before any selected tool surface or tool result exists, RCA owns that
  surface failure and the guard must not misclassify it as a model execution
  failure.
- **Benchmark scoring must become prompt-contract-aware.** Exercise scoring is
  not allowed to treat verbosity, generic structure, or intent-marker density
  as the primary truth source. The canonical scoring seam must evaluate the
  prompt's actual success contract first:
  - what kind of answer the prompt asked for
  - whether concision is desired, neutral, or harmful
  - whether tool use is required, optional, or contraindicated
  - whether format strictness is semantic or merely stylistic
  Generic relevance/structure heuristics may survive only as secondary
  evidence when the prompt contract leaves ambiguity. Short, exact,
  task-satisfying answers such as time, arithmetic, greeting, and direct-fact
  prompts are not allowed to score poorly just because they omit irrelevant
  execution/delegation markers or refuse to pad themselves with prose.
- **Required-tool benchmark prompts require observed evidence, not promises.**
  For prompts whose contract says tool use is required, a response that only
  says it will query, inspect, search, or check something is not successful
  tool use. Scoring must prefer explicit observed results, tool-output
  markers, or concrete file/database/session facts. Legitimate negative
  results such as "no README exists" can satisfy a lookup prompt, but access
  failures, missing allowlist configuration, or tool failures that prevent the
  requested work are diagnostic failure evidence, not successful tool use.
  Future-tense tool intent is useful RCA evidence, but it is a failed or
  degraded prompt outcome, not a pass.
- **Generic tool-use prompts require non-inventory execution evidence.**
  Capability inventory, skill listings, memory retrieval, and subagent status
  checks can support a "tell me about tools" answer, but they do not satisfy
  "pick one and use it." The contract is semantic rather than phrase-based:
  finalization requires at least one bounded, non-inventory action/read tool
  result or a concrete execution block.
- **Action benchmark prompts must not reward hypothetical completion.** For
  execution/delegation prompts that ask the agent to create, write, schedule,
  orchestrate, refactor, or otherwise perform work, an answer that says it
  cannot complete the action and then describes what it would do is diagnostic
  evidence, not successful task completion. Honest blockage should remain
  visible in RCA, but the benchmark score must not present it as a clean model
  efficacy pass.
- **Historical benchmark artifacts must be rescorable.** Because
  `exercise_results` persists prompt identity and raw response content, scoring
  changes are not allowed to force blind reruns by default. The benchmark seam
  must support rescoring historical rows when artifacts are complete, while
  still labeling pre-change and post-change scorecards as different scoring
  regimes so cross-run comparisons remain honest.
- **Benchmark aggregate semantics must be explicit and consistent.** Live CLI
  summaries, persisted scorecards, and RCA views are not allowed to disagree
  silently about whether failures contribute zeroes, whether per-intent
  averages exclude invalid rows, or which denominator produced the displayed
  overall score. Aggregate quality truth must be computed once or labeled
  unambiguously at every presentation seam.
- **CLI topology is an operator-facing architecture seam.** Root help must be
  grouped by operator domain so command discovery does not degrade into an
  undifferentiated command wall. Existing top-level command paths remain the
  compatibility contract for v1.0.8; any later path migration must ship
  explicit aliases or proxy commands for every moved surface.
- **Dormant code is not architecture inventory.** Planned helper wrappers and
  stale subsystem methods are not allowed to remain under `nolint:unused` or
  "wired later" comments. If the live control flow has a canonical owner, the
  unused alternate path must be deleted and reintroduced with tests only when a
  real feature requires it.
- **Partial intent exercise runs are scorecard patches, not replacement
  scorecards.** When an operator runs `models exercise --intent TOOL_USE` or
  any other intent slice, the fresh rows update only that model/intent slice in
  the comparison view. Untouched historical intent scores for the same model
  must remain visible, and overall quality/latency must be recomputed from the
  merged per-intent evidence. A partial rerun is not allowed to erase the
  model's prior `EXECUTION`, `CODING`, `MEMORY_RECALL`, or other intent
  evidence merely because those prompts were not exercised in the current
  command.
- **Model comparison rows must expose evidence coverage.** A model with one
  observed intent is not comparable to a model with seven observed intents
  unless the table says so. Comparison views must display how many canonical
  intent classes are backed by exercise evidence and must not present sparse
  one-slice averages as equally evidenced full-model rankings. Aggregate
  comparison quality must measure the full canonical intent set: missing slices
  are zero-quality slices in the overall score, not silently excluded
  denominators. Evidence coverage explains why a score is sparse; it does not
  permit cherry-picking only favorable qualitative values.
- **Benchmark phase telemetry is first-class architecture truth.** Total wall
  clock alone is not enough to diagnose exercise behavior. The benchmark seam
  must persist and report timing for the major `R-TEOR-R` and validation
  phases strongly enough to answer whether latency came from model inference,
  tool execution, reflection, validation, retry overhead, or the surrounding
  daemon/runtime.
- **Baseline latency reporting must be model-attributable.** Baselines exist to
  compare model behavior, assign metascores, and route otherwise untracked
  models. Scorecard and comparison latency must therefore use composite model
  inference time: the sum of all model/provider calls required for a prompt
  row. Whole-turn latency, tool latency, API transport, persistence,
  scheduling, and harness overhead remain mandatory RCA telemetry, but they
  must not be used as the headline benchmark latency or as model metascore
  input.
- **Benchmark liveness budgets must be prompt-aware, and operator wait is not
  execution authority.** A flat exercise request timeout (for example `120s`
  for every cloud row) is not allowed to serve simultaneously as:
  - the operator/CLI wait budget
  - the server-side execution budget
  - the per-provider/model HTTP call budget
  - the persistence budget for RCA artifacts
  Complex `T-E-O-R` rows such as bounded delegation, multi-step inspection, or
  source-backed code surgery need a longer authoritative execution budget than
  trivial/direct rows, and the benchmark client must be allowed a bounded
  cushion beyond that so the server can return a truthful terminal result
  instead of being canceled mid-turn by its own observer. Prompt complexity may
  extend a baseline model-call budget, but it must not shrink the configured or
  resolved per-model baseline budget; otherwise the benchmark silently converts
  slow-but-valid local behavior into artificial timeout/provider failures.
- **Benchmark model-call budgets reset per inference call.** Baselining exists
  to observe model behavior, not to penalize a model for wrapper latency or for
  a task legitimately requiring multiple `R-TEOR-R` inference calls. The
  timeout applied to the model/provider must be a per-call ceiling that resets
  after each successful model response, including post-tool reflection and
  finalization calls. Whole-turn and CLI ceilings may still exist to prevent
  runaway benchmark rows, but they must be reported separately from model
  inference latency and must not be confused with the per-call provider budget.
- **Exploratory baselines and release gates have different timeout semantics.**
  Exploratory baselining should use a high but finite ceiling so slow valid
  behavior is observed and RCA artifacts are preserved. Release gates may apply
  stricter latency SLOs, but they must classify slow-valid rows differently
  from empty provider timeouts, pipeline failures, verifier defects, and scoring
  defects.
- **Scope diagnosis requires exact row replay and explicit warm-up control.**
  Intent slices are useful, but they are still too broad when investigating one
  suspicious inference such as `TOOL_USE:C2`. The exercise orchestrator must
  accept a canonical row selector and a warm-up policy so CLI/API callers can
  replay one prompt without paying unrelated local cold-start cost unless that
  cost is the diagnostic question.
- **Exercise rows must persist row-level outcome class.** `passed=false` is not
  an RCA diagnosis. Benchmark persistence must distinguish at least clean pass,
  slow pass, provider timeout, transport/API failure, empty response, and
  quality-gate failure so scorecards can separate model behavior from harness
  failure and release-gate policy.
- **Provider-boundary failures require actionable subtypes when evidence
  exists.** `transport_error` is only acceptable when the failure cannot be
  classified more specifically. If benchmark evidence shows provider
  reachability, model availability, model runner state, elapsed budget, or HTTP
  status/body class, the row must classify that evidence as provider timeout,
  provider unreachable, model unavailable, invalid request, provider/server
  error, runner failure, or provider-selection failure rather than collapsing
  everything into a generic transport label. In an explicit single-model
  benchmark, `no providers available` means the measured target was excluded or
  ineligible before a provider call; it is not transport evidence.
- **Provider-unreachable requires explicit reachability evidence.** A cloud
  provider that is merely managed/unprobed is not unreachable just because a
  boolean field defaults false. HTTP 400/request-contract failures, including
  provider-specific request-shape errors, are invalid requests; HTTP
  500/internal-error bodies are provider/server errors unless a separate
  reachability probe proves the provider boundary itself is unreachable.
  Quota, credit, billing, and no-token-budget failures are provider
  credit/quota exhaustion even when the provider reports them with a misleading
  server status, the pipeline wraps them under a broader LLM error, or a
  permanently credit-tripped circuit breaker blocks the measured provider
  before an HTTP request is attempted.
- **Provider thinking-mode state is wire-format state, not prompt prose.**
  OpenAI-compatible providers that emit side-channel reasoning fields during
  tool-call loops may require that field to be echoed in the same in-progress
  tool cycle. The internal message model must preserve that provider-facing
  field through session history, context request assembly, and provider
  serialization when required for request validity, while keeping it out of
  user-facing prose and out of durable memory as standalone content.
- **Provider thinking-mode replay repair is provider-profile behavior, not a
  model-name conditional.** Some OpenAI-compatible thinking-mode providers
  reject any replayed assistant `tool_calls` message that lacks the provider
  side-channel reasoning field. Roboticus must preserve exact structured tool
  calls when the field is present, but historical tool-call exchanges that
  cannot satisfy the provider's replay contract must be downgraded at the
  provider-message normalization seam into factual transcript text plus tool
  observations. That repair is lossy and must be marked as repaired RCA
  evidence; it is preferable to misclassifying Roboticus request corruption as
  provider unreachability.
- **Benchmark direct measurement forbids fallback.** `models exercise` and
  other baseline paths exist to measure the named model/provider pair. When an
  explicit model is requested with escalation disabled, provider fallback,
  all-provider fanout, and policy substitution are forbidden; failures must
  stay attached to the measured target or become explicit routing/configuration
  errors.
- **Benchmark direct measurement is its own connector identity.** The CLI
  benchmark path may reuse standard pipeline stages, but it is not an external
  HTTP API request and must not be labeled as one in logs, traces, diagnostics,
  cost attribution, or cache keys. In-process exercise and warm-up turns use a
  dedicated `benchmark` channel label so RCA can distinguish direct local
  measurement from dashboard/API traffic.
- **Benchmark direct measurement is independent of live breaker state.** Circuit
  breakers are live routing health controls, not benchmark eligibility truth.
  A no-escalate/direct-measurement request must call the named provider/model
  even when the live breaker is open, force-open, capacity-throttled, or
  credit-tripped, and benchmark failures must not mutate the live breaker. Any
  auth, quota, invalid-request, timeout, or provider/server failure discovered
  by that call is row-level RCA evidence for the measured boundary, not routing
  state inherited from previous traffic.
- **Benchmark direct measurement controls survive the whole ReAct loop.** A
  benchmark turn is not only the first model call. Tool-call follow-up,
  post-observation reflection, and continuation calls remain part of the same
  measured row, so the same model override, no-escalate contract, timeout
  budget, and benchmark channel label must be materialized before each
  inference dispatch. Otherwise the framework can accidentally measure routing
  or fallback behavior after the first tool call while claiming it measured a
  named model.
- **Direct measurement must not skip the only target for structured-tool
  incompatibility.** If a no-escalate benchmark request attaches structured
  tools to a model that configured/provider metadata marks as not accepting
  tool schemas, the benchmark must strip the structured tool envelope and still
  call the measured model. Tool-capable live routing may choose another model;
  benchmark routing may not convert a non-tool prompt into `no providers
  available` before the provider call.
- **Routing capability policy must not be hardcoded by model name.** Provider
  quirks, tool compatibility, deprecation state, and routing fitness belong in
  configuration, provider-pack metadata, or measured scorecards. Binary string
  lists that quietly mark named models as incapable are hidden policy and make
  both live routing and benchmarking untrustworthy.
- **Benchmark failure text must not contradict the outcome class.** Once a row
  is classified as a provider timeout, the operator-facing progress line must
  report the model-call timeout budget rather than appending a misleading raw
  `API error: internal error` suffix. Raw provider errors remain RCA evidence,
  but the CLI summary must lead with the classified cause.
- **Intent-class names are not self-documenting operator language.** Benchmark
  comparison reports must explain the canonical intent classes at the point of
  use so operators can tell whether a model won direct task execution,
  delegation/orchestration, introspection, conversation, memory continuity,
  tool-use, or coding fitness.
- **Benchmark comparison evidence must exclude invalid transport cohorts.**
  Rows that failed before an evaluable model response path, including API
  transport failures and provider/model-call timeouts, are validity and
  availability evidence. They must stay persisted for RCA, host/provider
  diagnosis, and operator incident review, but they must not be counted as
  exercised efficacy coverage, must not overwrite older valid intent evidence,
  and must not appear as `7/7` observed quality evidence with all-zero scores.
  Explicit empty model responses and prompt-contract quality failures are
  different: those are evaluable model behavior. Legacy rows with blank
  content, zero quality, failed status, no error, and no result class are not
  explicit empty-response evidence; they are ambiguous pre-classification
  failures and must not be resurrected as all-zero efficacy coverage. By
  default, evaluable benchmark rows with quality below `0.50` are quality-gate
  failures; they do not pass, but their actual measured quality still
  contributes to aggregate efficacy so a `0.42` row remains a `0.42` signal
  instead of disappearing or collapsing to zero.
- **Benchmark progress rendering must not stream raw model artifacts.** The CLI
  progress row is an operator telemetry surface, not a transcript renderer.
  Multiline answers, fenced code blocks, tabs, carriage returns, ANSI/control
  sequences, and Markdown fence delimiters from the model response must be
  neutralized into a bounded single-line preview before they are printed next
  to `[N/M] INTENT:Cx ...`. The raw response remains mandatory persisted
  evidence for rescoring and RCA, but it is not allowed to corrupt the live
  benchmark row structure or make the next prompt appear inside the previous
  model's answer.
- **Provider onboarding must prefer refreshable provider-pack metadata over
  binary changes.** Providers that fit an existing wire contract belong in
  `providers.toml`, not hard-coded Go setup branches or bespoke clients. Binary
  changes are justified only when a provider requires a new wire format,
  authentication mechanism, streaming contract, tool-call shape, or runtime
  capability that the declarative provider profile cannot express. Endpoint
  URLs, chat paths, provider tiers, key references, cost hints, model-name
  examples, deprecation notes, and compatibility aliases should be updateable
  through the provider pack so provider drift does not force a Roboticus
  release.
- **Provider compatibility quirks need a declarative behavior profile.**
  "OpenAI-compatible" is not precise enough for routing, tool parsing, and RCA:
  implementations vary in tool-call JSON, argument encoding, response shape,
  thinking-mode controls, and truncation failure modes. Known deviations such
  as Kimi responses dropping a trailing `}` from JSON tool-call text should be
  represented as provider-profile parsing/repair rules that are visible in
  configuration and RCA, not hidden as model-specific conditionals.
- **Provider request-shape failures are contract evidence, not availability
  evidence.** A reachable provider returning `invalid_request_error`, rejected
  reasoning replay, or invalid tool schema means Roboticus shaped the request
  incorrectly for that provider profile. Benchmarks and live RCA must classify
  those as invalid request/provider-contract failures, preserve the provider
  body, and avoid relabeling them as provider unreachable or model efficacy.
  Contract signatures include nested OpenRouter/OpenAI
  `invalid_function_parameters` tool-schema errors, DeepSeek
  `reasoning_content` replay errors, context-window overflows, invalid
  templates, and any provider body that explicitly identifies a bad request or
  invalid request.
- **Provider key references must match the operator key-management seam.** Rust
  stores dashboard/API provider secrets under `<provider>_api_key`; older Go
  code stored them under `provider_key:<name>`. The Go path must converge on
  the Rust-compatible name and retain read/delete compatibility for legacy
  entries, otherwise status surfaces, setup snippets, and daemon request
  authentication can disagree about whether a provider is configured.
- **Local keystore CLI commands must not require a running daemon.** Provider
  key writes are local secret-store mutations. Requiring
  `roboticus keystore set <provider>` to call the HTTP API makes initial
  provider setup impossible when the daemon is not already authenticated and
  running. The CLI should update the encrypted keystore directly while the API
  route remains the dashboard/remote-management path.
- **CLI command topology is too flat for continued growth.** The current
  top-level command surface mixes lifecycle, auth/secrets, model diagnostics,
  channels, memory, scheduling, plugins, wallet, and maintenance as peers. That
  shape was tolerable during parity catch-up, but it is now discoverability debt
  and should be collapsed into intuitive operator categories with aliases kept
  for backward compatibility.
- **Ollama baseline all-zero cohorts are a release regression.** The benchmark
  harness must distinguish unavailable/unloaded Ollama models, local-provider
  transport errors, warm-up failures, and real model-quality failures without
  collapsing multiple local models into misleading `0%` efficacy rows. This is
  a v1.0.8 release blocker because baseline comparisons are now a primary RCA
  tool.
- **Benchmark telemetry collection must tolerate trace/diagnostic visibility
  lag.** A just-finished exercise turn is not allowed to lose phase timings
  merely because the CLI asks for `/api/traces/{turn_id}/diagnostics` a few
  milliseconds before the canonical trace/diagnostic rows are visible. The
  exercise connector must use a bounded retry/settling window for telemetry
  fetch so persistence timing does not silently erase phase evidence from the
  scorecard.
- **Benchmark exercise rows must persist canonical turn identity.** Prompt,
  model, quality, and timing are not enough for RCA-grade benchmark truth.
  Each `exercise_results` row must persist the authoritative `turn_id` that
  produced it so scorecards, trace views, verifier diagnostics, and tool/event
  RCA can join without timestamp guesswork. Historical rows may remain blank,
  but new rows are not allowed to drop canonical turn identity.
- **Turn identity is an input correlation contract, not a success artifact.**
  Benchmark and RCA callers that need deterministic joins must be allowed to
  establish a `turn_id` before execution starts and pass it through the
  connector into the pipeline. Failure paths are the highest-value RCA cases;
  they are not allowed to lose identity merely because no successful outcome
  object was returned.
- **Observed evidence must outrank empty reflection.** After tool execution or
  other authoritative observation, a blank reflective response is not a valid
  terminal answer. The loop may finalize from observed tool/result evidence,
  or it may return a real error, but it must not persist an empty assistant
  response after work was actually performed.
- **Guard exhaustion must not synthesize canned prose.** When guard retries are
  exhausted, the runtime may return a structured guard-exhausted error, retry
  with scoped corrective guidance, or finalize from authoritative observed
  evidence. It is not allowed to emit deterministic user-facing fallback prose
  such as “let me try again” or “could you rephrase” as if it were the model's
  task answer.
- **Agent behavioral contracts are now an active guardrail replacement
  candidate.** The ABC paper, ["Agent Behavioral Contracts: Formal
  Specification and Runtime Enforcement for Reliable Autonomous AI
  Agents"](https://arxiv.org/pdf/2602.22302), frames contracts as
  preconditions, invariants, governance policies, and recovery mechanisms. That
  maps directly onto the current guard/reflection/RCA pain point. v1.0.8 should
  evaluate whether today's guardrail categories can be re-expressed as
  contract-shaped runtime evidence with explicit hard/soft severity, recovery
  windows, satisfaction probabilities, and drift metrics. The goal is not
  paper-driven feature creep; it is to extract mechanisms that make agent and
  memory behavior measurably more reliable and easier to diagnose.
- **Verifier retry suppression requires non-empty final content.** Suppressing
  a verifier retry after substantive execution progress is only valid when the
  pipeline has a task-specific answer to preserve. If the current result is
  blank, retry suppression must either finalize from observed evidence or
  surface a real failure; it is not allowed to store an empty assistant message
  under an `ok` turn.
- **Problem-details API failures are real CLI failures.** CLI benchmark callers
  must treat RFC 9457 `detail` responses from local API endpoints as errors.
  A non-2xx problem response is not allowed to degrade into an empty benchmark
  answer with a blank `error_msg`.
- **RCA persistence is not allowed to die with the client socket.** Once a turn
  has begun and a canonical `turn_id` exists, trace and diagnostic persistence
  must use a detached bounded persistence context rather than the raw request
  context. Client disconnect, CLI timeout, or benchmark cancellation may still
  terminate live execution, but they are not allowed to erase the forensic
  evidence needed to explain what happened.
- **Coding evaluation must graduate from prose scoring to artifact truth.**
  For prompts that ask for runnable code, the benchmark is not allowed to stop
  at “sounds code-aware.” The active release seam must extract the submitted
  artifact and attempt parse / typecheck / compile where feasible before
  explanation/style heuristics are allowed to influence the coding score.
  Bounded input/output execution should be universally available through a
  first-class sandboxed evaluation seam shared by benchmark scoring, RCA, and
  future agent fitness checks. The prohibition is not on universal execution;
  it is on hiding model-generated code execution inside generic scoring helpers
  without sandbox ownership, resource limits, language/runtime policy, and
  persisted evaluator evidence. Until that universal seam is in place, scoring
  may use parse/typecheck/static functional checks but must report that it did
  not execute input/output cases. Richer multi-language semantic evaluators
  remain roadmap work, but artifact correctness is now active benchmark
  architecture rather than deferred aspiration.
- **The first executable coding evaluators are deliberately narrow.** v1.0.8
  may execute reverse-string Go and Python artifact rows through bounded
  temporary harnesses because that prompt has deterministic input/output
  cases. Go currently covers `string -> string`; Python covers both
  `string -> string` and single-list-argument in-place mutation variants. This
  is not a general sandbox claim. Additional languages or problem shapes must
  add evaluator contracts, timeout/resource policy, and regression coverage
  instead of expanding ad hoc string heuristics.
- **Source-backed code execution is its own focused class.** Prompts such as
  `refactor the configuration parser`, `fix the failing cache implementation`,
  or other current-repository code surgery are not allowed to fall into the
  generic heavy `intent=code` envelope that encourages broad repo inventory,
  memory widening, and unauthoritative glob churn. When the work is clearly
  about inspecting and modifying the current codebase, the pipeline must:
  - anchor the turn on the actual current source root rather than a generic
    allowlisted parent like `/users/jmachen/code`
  - prioritize authoritative source reads and bounded repo inspection before
    speculative inventory/reporting tools
  - treat productive read/list/glob steps as convergence progress for that
    profile instead of exploratory churn
  - keep retrieval neutral unless continuity/evidence requirements are explicit
  Source-backed code refactors are repository-grounded execution, not generic
  “heavy code” work.
- **Allowed filesystem roots must be explained as roots, not exact files.**
  The enforcement layer already treats descendants of an allowed root as
  allowed, but model-facing runtime context must say that explicitly. When a
  user points to a subdirectory of a previously observed allowed root, the
  agent must attempt the filesystem tool and surface the real policy result;
  it must not ask for the subdirectory to be separately allowlisted unless an
  actual tool denial proves that narrower configuration is required.
- **Operator path shorthand must normalize before policy and execution, not
  weaken sandboxing.** Focused inspection target resolution may expand normal
  operator shorthand such as `~/code/roboticus` into a canonical absolute path
  only when that path is already inside the workspace or configured allowed
  roots. Natural-language prose following the path is not part of the target.
  Once an inspection root is resolved, follow-up read/list/search/glob calls
  that repeat the same target with `~` shorthand must normalize back to a
  canonical allowed absolute path before policy evaluation and tool execution
  instead of producing misleading home-shortcut denials. General filesystem
  tools still reject unresolved `~` paths; bounded alias normalization is a
  sandbox-preserving canonicalization seam, not a broad home-directory bypass.
- **Referential execution follow-ups need prior-turn grounding.** A request
  such as "examine it" after discussion of a vault subsection is task
  continuation, not a fresh ambiguous chat turn. Short-followup expansion must
  carry the previous assistant excerpt and instruct the model to resolve the
  referent before acting, while still letting the policy/tool layer be the
  final authority on whether the resolved path is accessible.
- **Continuation resolution must be state-first, not magic-word-first.** The
  primary signal is whether the previous assistant left an unresolved proposed
  action, observed artifact, or narrowed task. A short operator response after
  that state exists should preserve and resolve the pending work unless it is
  clearly negative, corrective, sarcastic, or a new explicit task. Phrase
  catalogs may help identify obvious cases, but they are not the authority.
- **Continuation scaffolding must not rewrite the operator transcript.** The
  pipeline may expand a short follow-up into execution-only context for task
  synthesis, tool selection, retrieval, and inference, but `session_messages`
  must persist the operator-authored text exactly as received after safety
  sanitization. Durable memory, UI transcripts, and forensic review need the
  real conversation, not framework-injected continuation instructions
  masquerading as user messages.
- **High-lift semantic evaluators remain deferred roadmap work.** Richer
  evaluators that inspect tool traces, structured outputs, and prompt-class
  semantic contracts more deeply are valid benchmark architecture pressure,
  but they are not part of the current implementation slice. The present work
  is limited to the medium-lift seam: prompt contract metadata plus a
  contract-first scorer. The larger semantic-evaluator program must stay
  explicitly on the roadmap rather than smuggled into the active patch scope.
- **Filesystem allowlists must compare canonical path identity, not raw string
  case.** Absolute-path authorization is not allowed to reject a real allowed
  path just because one layer sees a symlinked alias such as `/var/...` while
  another sees the resolved root such as `/private/var/...`. That rule also
  applies to future descendants beneath an allowed/workspace root; non-existent
  child write targets must inherit the canonical identity of their nearest
  existing ancestor so write authorization and read authorization cannot drift.
  path simply because one layer used `/Users/...` and another stored
  `/users/...`. Sandbox truth must canonicalize path identity once and reuse it
  across tool resolution, policy checks, and proof-of-work.
- **Tool-bearing routing must use tool-use evidence as the primary capability
  authority.** When a request carries tools, routing is not allowed to keep
  selecting merely generic or under-evidenced candidates while observed
  `TOOL_USE` candidates exist. Recommendation language and live selection must
  agree on which models are actually being ignored.
- **Rebuildable derived storage must repair centrally or fail loudly.**
  Corruption confined to non-authoritative observability tables
  (`pipeline_traces`, `turn_diagnostic_events`, dependent trace indexes) or
  rebuildable FTS internals is not allowed to poison the authoritative
  conversational state or force caller-local hacks. The database seam must own
  corruption detection, scoped repair, FTS backfill, and one retry of the
  original operation. If corruption extends beyond rebuildable derived
  structures, boot or write paths must fail loudly instead of pretending the
  store is trustworthy.
- **Mechanic repair must call the same derived-storage seam.** Open-time
  malformed-database repair is not sufficient operator hygiene by itself.
  `roboticus mechanic --repair` must explicitly ask the store to classify
  `quick_check` evidence, rebuild only non-authoritative derived structures when
  safe, and report `healthy`, `repaired`, `needs_manual_action`, or `failed`
  rather than forcing operators to wait for a future runtime failure.
- **Benchmark exercise rows are diagnostic artifacts, not authoritative
  operator state.** If `exercise_results` is corrupted or absent after a
  database salvage operation, startup compatibility repair may recreate the
  table and lose historical benchmark rows. That loss is acceptable only when
  session, turn, and memory tables remain authoritative and the repair surface
  reports the distinction clearly.
- **Recovered diagnostic tables must receive all post-create compatibility
  columns before runtime writes resume.** Salvage can recreate canonical
  diagnostic tables from an older embedded shape even when `schema_version`
  says later migrations have already run. Startup repair must therefore
  reapply optional diagnostic columns such as
  `turn_diagnostics.replay_suppression_count` instead of relying solely on
  migration history.
- **Filesystem inspection turns are their own focused execution class.**
  Imperative count/list/find/scan turns over files or directories are not
  allowed to rely on semantically lucky default pruning or arrive with only
  memory/introspection tools. The turn envelope and tool-pruning seams must
  share one focused inspection profile that pins the minimal authoritative
  filesystem inspection surface (`glob_files`, `list_directory`, `read_file`,
  runtime context) for direct inspection work. That same authority must also
  resolve common operator path aliases such as `~`, “home folder”, and other
  allowed-root shorthands instead of silently downgrading them into
  conversational turns. Once a concrete root is active, later relative paths
  that repeat the tail of that root, such as `code/roboticus/docs` while
  inspecting `/Users/.../code/roboticus`, are still root-relative inspection
  requests and must not double-join the project path.
- **Imperative operational checks are tasks, not conversation.**
  Short imperative prompts such as `check the health of all integrations`,
  `inspect the runtime`, or `verify the current status` are not allowed to
  fall through to the conversational fallback merely because they are concise
  and do not start with `list`/`count`/`find`. Task synthesis must recognize
  operational check verbs as bounded execution work so the turn still receives
  the authoritative inspection/runtime tool surface it needs.
- **Focused inspection turns require structured evidence, not text-only output.**
  `glob_files`, `list_directory`, and other bounded inspection tools are not
  allowed to leave the loop, verifier, and RCA guessing from free-form text
  about whether a read-only call actually narrowed the task. Inspection tools
  must emit one shared typed evidence artifact (scope, count, emptiness) so
  direct-execution inspection turns can distinguish useful progress from
  dead-end exploration on one central seam.
- **Inspection tool dialects are part of the contract.** If `glob_files`
  advertises recursive patterns such as `**/*.md`, the implementation must
  provide recursive matching across the resolved allowed root. A false empty
  result from a dialect mismatch is worse than no tool call because the model
  will treat it as authoritative evidence and may build a fabricated report
  from it.
- **Inspection path extraction must stop at prose boundaries.** Resolved roots
  are execution authority, not free-form natural language snippets. A prompt
  such as `count files in /path/docs. Report the count` must resolve to
  `/path/docs`, never `/path/docs. Report the count`; otherwise every later
  relative filesystem tool call inherits a poisoned root.
- **Same-tree inspection follow-ups inherit the active inspection root.** A
  turn such as `Still in the docs tree, identify architecture-related docs`
  is a filesystem inspection request even without a fresh absolute path. It
  must reuse the prior resolved inspection root for the same session instead
  of drifting into unsupported narration or fabricated file names.
- **Inspection roots must survive session reloads.** The active inspection
  root is not just in-memory loop state. Channel/API turns reload sessions
  from the database between operator messages, so the pipeline must reconstruct
  the latest explicit successful filesystem-inspection root from durable tool
  evidence before it asks the model to continue a same-tree inspection. The
  model must not be responsible for remembering to repeat a `path` argument.
- **Code audits inspect implementation before repository machinery.** Source
  directories, documentation, tests, and configuration are primary evidence
  for implementation quality. Version-control metadata, tool state, caches,
  generated artifacts, and hidden integration directories are secondary and
  should not be the first audit target unless the operator asks for history,
  repository hygiene, or tooling behavior.
- **Named current-session topic anchors are durable continuity evidence.**
  When the operator explicitly names a narrowed topic or concern, that name
  becomes a first-class current-session anchor. Return-to-topic turns must
  preserve the named anchor and treat broader earlier brainstorm summaries as
  background rather than the narrowed answer. Guard retry context carries
  these anchors from prior conversation messages so validation uses observed
  dialogue evidence instead of brittle continuation phrases.
- **Synthesis over prior tool facts is not a new inspection turn.** A request
  to return to an original topic and explain how previous `tool-backed facts`
  affect a recommendation must preserve and use prior evidence. It must not
  be reclassified as fresh filesystem inspection merely because the phrase
  `docs/filesystem` appears in the prompt.
- **Resolved inspection turns cannot finalize without inspection evidence.**
  When task synthesis has enough information to resolve an inspection target
  and the selected tool surface includes filesystem/read tools, the final
  answer must be grounded in inspection tool evidence or in a concrete
  tool/policy/sandbox denial. Asking the operator to initiate the filesystem
  scan, claiming a missing scan is needed, or otherwise finalizing with zero
  inspection calls is a framework failure, not acceptable clarification.
- **Hard guard exhaustion must fail closed.** Guard retries are the recovery
  path for trust defects, not permission to return the last bad answer. If a
  response still violates a hard guard such as false capability denial after
  bounded retry, the turn must fail with RCA evidence rather than leaking a
  known-false operator-facing statement.
- **Focused inspection and source-backed code review are not delegation
  fallbacks.** Generic capability-fit heuristics are not allowed to upcast a
  concrete repository/filesystem inspection into `delegate_to_specialist`
  merely because the prompt is broad or uses words not present in the skill
  index. The orchestrator already has the authoritative read-only inspection
  surface; delegation may be used only as an explicit bounded execution step
  after that direct surface has produced evidence, not as a replacement for it.
- **Focused direct-execution profiles outrank generic complexity fallback.**
  A repo architecture/code review can be complex and still need the focused
  inspection envelope. Turn policy must choose the focused read-only surface
  for resolved direct inspection before the generic heavy/default branch runs,
  otherwise `read_file`/`glob_files` can disappear from the selected request
  surface and the model is pushed into deferral or false capability denial.
- **Bounded multi-step direct execution must not be mistaken for churn.**
  Once task synthesis chooses `execute_directly` for a bounded inspection,
  analysis, or report-authoring turn, the loop is not allowed to treat every
  successful read-only step as exploratory churn merely because the turn has
  not written an artifact yet. Productive evidence gathering such as listing a
  directory, narrowing files by time, reading the requested top-N artifacts, or
  querying the required database rows must count as execution progress when it
  is moving toward an explicitly requested bounded deliverable. Churn
  termination is only valid when the loop is wandering or repeating without
  narrowing the task, not when it is completing the bounded evidence-gathering
  path the operator actually asked for. In particular, the loop is not allowed
  to reserve progress credit only for `focused_inspection` while treating
  `focused_analysis_authoring` turns as generic wandering; bounded report and
  artifact-authoring turns that are gathering named evidence for a requested
  deliverable must share the same progress semantics as focused inspection.
- **Derivable direct-fact answers must stay evidence-neutral in validation.**
  The validator is not allowed to reinterpret “some evidence exists in the
  turn” as “every answered subgoal must be supported by that evidence” for
  derivable or in-turn-computable prompts such as arithmetic, current-time
  answers, or direct language/runtime facts. When a prompt is derivable, the
  absence of matching retrieved evidence is neutral, not contra-indicating, and
  `unsupported_subgoal` must not reopen a correct direct answer into retry
  churn.
- **Focused scheduling turns must separate known procedure from continuity.**
  Creating or listing cron jobs is not inherently “procedurally uncertain”
  once the focused scheduling surface exists. Explicit scheduling requests must
  stay on the focused scheduling envelope without widening into
  applied-learning retrieval, while session-defined aliases such as “quiet
  ticker” must be treated as continuity retrieval problems so shorthand can be
  resolved from prior session context instead of being guessed or ignored.
- **Scheduling words are not automatically scheduling actions.** The pipeline
  must classify the speech act before demanding scheduling evidence. A turn
  that defines session vocabulary or asks for a bounded acknowledgement, such
  as “for the rest of this session, X means a cron job that runs every five
  minutes; reply only with noted,” is a context-setting contract, not a request
  to create a cron job now. Conversely, a direct scheduling request must still
  require `cron` evidence or a concrete missing-input/tool/policy block.
- **Context-setting turns are non-mutating across all action classes.** Alias
  definitions and other continuity setup turns can mention filesystem paths,
  cron cadences, tools, or future execution instructions without becoming the
  action itself. The turn envelope must suppress mutating/focused action tools
  for those setup turns, and evidence guards must not demand filesystem or cron
  proof until a later explicit execution turn consumes the alias.
- **Output contracts have scope.** A future-scoped output rule captured during
  a context-setting turn, such as “when I ask later, return only the number,”
  must be stored as continuity context for the later execution turn. It must
  not be applied to the setup acknowledgement unless the prompt also includes
  an immediate reply-only contract.
- **Turn-envelope policy is not feature-flag polish.** Task synthesis and
  envelope selection own control-plane safety for tool exposure, context
  budget, and retrieval posture. Optional task-operating-state behavior may gate
  delegation/action decisions, but it must not disable the baseline policy pass
  that prevents setup turns from reaching mutating tool surfaces.
- **Scheduling metadata should not block complete scheduling intent.** If an
  operator gives a complete cadence and task but omits only a human-friendly
  job name, the cron tool may derive a deterministic label from the task rather
  than forcing a retry loop. The derived name must be returned in tool evidence
  so the operator can inspect or correct it.
- **Cron mutation contracts must be explicit.** Creating a cron job requires a
  schedule and an executable task/payload. The tool schema, prompt-facing
  contract, guards, and live soaks must agree on that boundary: missing
  required cron input is a clarification/blocking condition, while cron health
  proof requires a fully specified successful create/list/delete path.
- **Live routing must honor benchmark failure floors.** Models with enough
  persisted quality observations for the current routing class are not eligible
  for live operator-facing routing when their estimated quality is below the
  configured `models.routing.accuracy_floor`, unless every candidate is below
  that floor. The floor is a routing safety gate, not just dashboard metadata:
  live behavior soaks must not be allowed to hide regressions by rotating into
  known-bad local models. Legacy non-positive floor values inherit the current
  default floor so upgraded installs do not keep the old unsafe zero gate. The
  default observation threshold must line up with the benchmark matrix shape:
  five observations is enough per-intent evidence when the standard exercise
  suite has five prompt rows per intent.
- **Benchmark scorecards seed live routing fitness.** The latest valid exercise
  scorecard is startup routing evidence for both per-intent quality and
  model-attributable latency. Transport/API/model-unavailable failures remain
  benchmark/RCA incidents but must not seed efficacy or speed priors. Runtime
  inference history may refine those trackers, but it cannot be the only source
  of known model fitness.
- **Exercised candidates outrank unexercised candidates.** When live routing
  has exercised evidence for the current intent, unexercised models are not
  eligible unless every candidate lacks intent evidence. Within current-intent
  candidates, a sufficiently populated exercise slice outranks thin one-off
  evidence; one or two lucky rows are not enough to beat a complete intent
  slice for user-facing orchestration. When no exact intent evidence exists but
  generic exercise/runtime evidence does, unexercised candidates remain behind
  observed-generic candidates. Exploration belongs in baselining or explicit
  operator-directed tests, not ordinary user-facing turns.
- **Live routing must honor observed latency fitness.** A model with enough
  latency observations is not live-routable for ordinary operator-facing turns
  when its median inference latency exceeds the configured per-call model
  budget multiplied by `models.routing.latency_budget_fraction`, unless every
  selectable candidate is over budget. This is a model-call fitness gate, not a
  whole-turn product SLO: the budget scales with the configured provider call
  ceiling and must not penalize framework/tool overhead as model latency.
- **Inspection-shaped questions must share the same focused-inspection
  authority as imperative inspection turns.** Questions like `what's in the
  vault`, `show me the files`, or `what about the vault in your workspace`
  cannot be allowed to fall back to generic `question` handling while `count`
  / `list` / `find` variants get the focused inspection envelope. Task
  synthesis, retrieval gating, and turn-envelope selection must reuse one
  inspection-turn detector so phrasing does not create divergent execution
  policy. That shared detector must also cover path-shaped inspection requests
  such as `brief summary of the contents of /path/...` or `list the projects in
  /path/...`, not just imperative verbs.
- **Focused inspection turns must resolve targets through one shared runtime
  seam.** Inspection turns are not allowed to leave path resolution entirely to
  prompt-time model reasoning when runtime policy already exposes enough truth
  to resolve the target. The pipeline/session seam must resolve explicit paths
  and obvious allowlisted aliases (for example a single Desktop vault) once and
  pass that result into the prompt/runtime context. If the target is still
  ambiguous after that resolution pass, the model must ask a precise
  clarification question instead of claiming incapacity or inventing a denial.
  Path-clarification follow-ups such as `the vault in question is at /path/...`
  are part of that same seam; they are not allowed to fall back to generic
  question handling once the operator has supplied the concrete target.
  Alias-driven inventory questions such as `what are the most recently updated
  projects in my code folder` are also part of that seam; folder aliases like
  `my Downloads folder` must trigger the same inspection-proof obligation as
  `~/Downloads` when the effective sandbox allowlist exposes that directory.
  If an alias cannot be resolved, the system may ask a precise clarifying
  question; it may not preemptively ask for confirmation when the allowed path
  is already known.
  `code folder` must resolve onto the same focused inspection path instead of
  widening into generic question/retrieval behavior.
- **Partial inspection progress is not task completion.** A multi-step
  repository review request such as "locate architecture documentation, review
  it, compare it to code, and summarize alignment" already grants permission to
  perform the whole bounded review. Listing directories or locating candidate
  documents is only the first observation. The guard/verifier path must reject
  final answers that convert the remaining requested work into future "next
  steps", a confirmation prompt, or a request for the operator to spur the
  agent onward, unless current tool evidence proves the remaining work is
  blocked.
- **Filesystem destination resolution must use that same authority for authoring
  turns.** If the operator asks to write into an allowlisted non-workspace
  destination such as the Desktop Obsidian vault, the runtime is not allowed to
  leave destination resolution to prompt-side guesswork or claim that the path
  is unwritable while inspection of the same target is already permitted. The
  pipeline/session seam must resolve explicit destination paths and obvious
  authoring aliases (for example `my obsidian vault on my desktop`) once, pass
  that resolved destination into the prompt/runtime context, and preserve the
  root through execution. `obsidian_write` is a note-writing affordance over
  the same allowed filesystem destination model: it may default to the
  configured vault, but an explicit operator-supplied vault root must be
  accepted only when it validates under the workspace/allowed-path contract.
  The pipeline destination resolver must receive the configured Obsidian vault
  path as runtime configuration instead of reconstructing or guessing a
  workspace-local `Vault` fallback; otherwise the prompt, session destination
  root, and tool default can disagree about where an authoring turn should
  write.
- **Artifact guard exhaustion must fail closed to truth, not fail silent to the
  operator.** When an artifact-writing turn exhausts bounded guard retries
  without typed artifact-write proof, the pipeline must not return a transport
  style 500 and must not preserve the model's false success claim. It should
  finalize a grounded blocked-action response that states the unresolved proof
  obligation and selected write surface, while RCA records the exhausted guard
  as degraded execution evidence.
- **Inspection-backed report authoring is task execution, not creative writing.**
  If the operator asks for a report or inventory derived from a concrete
  filesystem target and also asks that report to be written as an artifact, the
  turn is not allowed to classify as generic `creative` work or widen onto the
  default broad tool surface. Task synthesis, retrieval gating, and
  turn-envelope policy must recognize this class once, keep it on a bounded
  analysis+authoring path, and preserve the authoritative inspection target and
  destination target through the same shared seams. Within that bounded path,
  directory-wide metadata reports must prefer structured inventory / shell
  evidence over extension-sampling heuristics, and they are not allowed to
  write placeholder-heavy partial artifacts before the requested fields have
  been gathered or explicitly proven unavailable.
- **Filesystem write tool contracts must describe the real write surface.**
  `write_file` and `edit_file` are not allowed to describe themselves as
  workspace-only when the runtime can legally write to absolute allowlisted
  destinations. Prompt/tool metadata must expose the real confinement rule or
  the model will manufacture false access denials on valid authoring requests.
- **Release-shaped binaries must derive version truth from one build seam.**
  CI, release packaging, local release-helper builds, daemon startup, API
  health, A2A discovery, and dashboard footer rendering must all read the same
  shared runtime version from `internal/version.Version`. Legacy stamped
  symbols may remain as compatibility mirrors during migration, but no
  operator-facing surface may hardcode a historical fallback such as `0.1.0`.
  A release-shaped binary that still reports `dev` is a deployment-truth
  defect, not harmless metadata drift.
- **Release-gate hygiene must stay behavior-neutral.**
  Dead helper seams, unused parser remnants, and mechanical staticcheck drift
  are not allowed to accumulate on the release branch. Lint cleanup at this
  stage must remove unused or misleading code without inventing new control
  flow or changing the authoritative runtime behavior.
- **Release workflows must not depend on deprecated GitHub Action runtimes.**
  Active CI and release workflows are not allowed to keep Node 20-based action
  majors or composite actions that vendor stale Node 20 dependencies into the
  release gate. Workflow hygiene is part of release truth; noisy deprecation
  warnings must be removed by upgrading or inlining those action paths before
  the ceremony is considered clean.
- **Release publication must not rely on hidden action context.** A rerunnable
  release path is not allowed to assume that a third-party release action will
  infer the right tag, prerelease state, release title, or dispatch payload
  from `github.ref_name` when the workflow is dispatched manually. Publication,
  asset upload, prerelease/site-sync gating, and operator notification must all
  derive from one explicit `TAG_NAME` authority or dispatch-mode reruns will
  silently drift or fail after the build work has already completed.
- **Release security gates must run on the same patched toolchain the repo
  declares.** CI security checks are not allowed to rely on a vulnerable Go
  patch line while local development silently passes on a newer auto-selected
  toolchain. The module-declared Go version is part of release truth and must
  be raised immediately when the active CI standard-library line is flagged by
  `govulncheck`.
- **Release execution must be replayable after a valid tag exists.** The
  release pipeline is not allowed to depend solely on the initial tag-push
  event when GitHub can legitimately drop or ignore a rerun after tag repair or
  deleted/recreated tags. The release workflow must expose one explicit,
  operator-invokable rerun seam for an existing tag so artifact publication,
  checksums, and installer assets can be completed without inventing manual
  side-channel publishing or retagging tricks.
- **MCP stdio diagnostics must wait on collector completion, not buffer
  heuristics.** Startup failure reporting is not allowed to poll stderr-buffer
  length and infer that the final diagnostic tail has landed. The transport
  must own an explicit stderr-collector completion signal so slower CI runners
  cannot lose the actionable tail of a real child-process failure.
- **Formatter fuzz paths must remain linear on malformed delimiter floods.**
  Channel formatters are not allowed to repeatedly rescan the remainder of the
  input for every unmatched inline marker, because release-gate fuzzing will
  turn that into timeout failures on slower CI runners. Markdown-to-channel
  transforms must keep malformed or adversarial delimiter handling bounded and
  deterministic instead of relying on quadratic forward scans.
- **Focused profiles must derive from one complete tool-semantics map.** A
  bounded turn policy is not allowed to silently drop a legitimate inspection or
  read tool because that tool was never classified in the central semantics map.
  Tool-profile policy, replay rules, and RCA interpretation must all consume
  one authoritative classification table that includes the real inspection
  surface (`glob_files`, `list_directory`, `search_files`, `read_file`, and any
  other first-class inspection tools).
- **Large project-root inventory is a first-class inspection capability.**
  When the operator asks for a report over a code/projects root with fields like
  project name, language, timestamps, or git direction, the system is not
  allowed to rely solely on fragile multi-step `bash` choreography or
  extension-globbing heuristics. The tool layer must own one authoritative
  project-inventory capability that can inspect an allowed root, enumerate
  candidate project directories, derive bounded metadata, and feed that result
  into the same focused analysis+authoring path as other inspection evidence.
- **Tool-call exchanges are atomic under request compaction.** When budget
  pressure forces history trimming, the context builder must treat an assistant
  tool-call message and its corresponding tool-result message(s) as one atomic
  exchange. It is not allowed to keep the tool-call while dropping the tool
  response, because that corrupts provider requests and turns successful
  tool-backed work into fallback noise. The same rule applies to the
  pipeline-owned pre-inference compactor that mutates live session history
  before inference begins; it is not allowed to orphan a historical
  `tool_call_id` and poison a later verifier retry or follow-up inference.
- **Tool execution context must carry the live runtime dependencies that the
  selected tools actually require.** Database-backed tools are not allowed to
  pass in isolated unit tests and then fail in the live loop with `database
  store not available` because the loop forgot to thread the authoritative
  store into `ToolContext`.
- **Artifact-backed completion may satisfy response coverage for authoring
  turns.** When the operator asked for a report/document/file to be written and
  the system has authoritative proof that the artifact was created in the
  requested destination, the final assistant reply may be a concise completion
  confirmation. The verifier is not allowed to degrade that turn merely because
  the reply does not restate every internal field that belongs inside the
  authored artifact itself. Chat-level subgoal coverage is not allowed to
  override authoritative write-boundary truth on a successful artifact-backed
  authoring turn. This exemption applies only to artifact-internal requested
  parts; mixed-output turns that also ask for an in-chat summary, explanation,
  recommendation, or other operator-facing output must still satisfy chat-level
  coverage for those non-artifact parts.
- **Advisory liveness warnings are not terminal degradation.** A transient
  watchdog event such as `stage_liveness_warning` may remain RCA-visible, but it
  is not allowed to mark an otherwise successful turn as `degraded`. Terminal
  turn status must come from failure, retry, or contradiction seams that still
  matter at finalization, not from advisory timing probes that ultimately
  resolved.
- **Artifact overclaim verification applies to authored outputs, not inspection
  evidence reporting.** A read-only inspection turn is allowed to mention file
  and directory names discovered through authoritative inspection/read tools
  without being treated as if it claimed to create those artifacts. The
  verifier must gate `artifact_set_overclaim` on output-contract / artifact-
  mutation turns, not on any response that happens to contain filenames.
- **Direct execution turns must not terminate on promissory filler.**
  Responses such as `let me check`, `I'll inspect that`, or equivalent
  future-action scaffolding are not completed work on an `execute_directly`
  turn. The same direct-execution boundary that rejects placeholder-only output
  must also reject promissory no-tool replies unless the turn already carries
  authoritative evidence that the requested action has been completed.
- **Filesystem tool contracts must describe the real sandbox, not a narrower
  fiction.** If read/list/glob tools can operate on workspace-relative paths
  and absolute paths inside `allowed_paths`, their schema and descriptions must
  say that explicitly. A workspace-only description biases the model into the
  wrong path form and turns an allowed folder into a false execution failure.
- **Runtime-context reporting must match effective sandbox truth.**
  If prompts tell the agent to consult `get_runtime_context` for path/security
  policy, that tool must return the effective confinement rules the tools
  actually enforce: workspace anchoring for relative paths, absolute-path
  constraints, and any protected read-only inputs for the turn. The runtime
  tool is not allowed to claim “security policy” while only exposing a partial
  path list.
- **Scheduling turns are their own focused execution class.** A direct request
  to create or inspect a cron/scheduled job is not supposed to widen into a
  general-purpose 15-tool exploratory surface. Scheduling turns must pin the
  authoritative scheduling tool and only the minimum supporting tools needed for
  execution proof.
- **Explicit acknowledgement directives belong on the shortcut seam.** When the
  user asks for a one-sentence acknowledgement and wait state, the system is not
  supposed to improvise a broader conversational reply. The shortcut layer must
  own that bounded response class instead of treating it as open-ended model
  prose.
- **Plugin runtime ownership is sharper.** Daemon startup now owns plugin
  registry construction, directory scan, manifest parsing, init, and
  `AppState.Plugins` wiring. Install-time plugin writes now hot-load into that
  same registry, so plugin install/catalog UX no longer stands in for a missing
  runtime lifecycle. Manifest-backed plugin scripts now also share the same
  core execution contract as skill scripts, closing a policy drift seam at the
  extension boundary.
- **Manual cron execution now shares the durable scheduler lifecycle.** The
  live `/api/cron/{id}/run` path no longer bypasses lease/run-history/retry
  ownership; it delegates through `CronWorker.RunJobNow(...)` and preserves the
  same execution contract as scheduled runs.
- **Model lifecycle policy is now a first-class routing seam.** Live routing is
  no longer allowed to rely purely on metascore and fallback order to avoid bad
  candidates by accident. Per-model lifecycle state (`enabled`, `niche`,
  `disabled`, `benchmark_only`) and role eligibility (`orchestrator`,
  `subagent`) are now explicit, operator-visible, reasoned, and evidenced
  before ranking starts.
- **Operational delegation inventory belongs on the runtime tool surface.**
  Subagent roster and skill inventory are no longer allowed to exist only as
  admin/UI introspection or prompt-side capability snapshots. The live
  tool-pruning/request path must own explicit roster/inventory tools so
  orchestrators can inspect delegation capacity through the same authoritative
  surface they use for other operational decisions.
- **Subagent composition now belongs on the same runtime control plane.**
  Creating or updating subagents is no longer allowed to remain an admin-only
  route concern. The live tool surface now owns first-class subagent
  composition through one authoritative repository, with explicit
  orchestrator-only enforcement.
- **Delegated task lifecycle now belongs on the same runtime control plane.**
  Open delegated work, retry requests, and task-level status inspection are no
  longer allowed to remain embedded in connector-local routes, status sidecars,
  or orchestration-only in-memory structures. The runtime tool surface now owns
  first-class task lifecycle tools backed by one authoritative repository over
  delegated task state and events.
- **Multi-subagent orchestration now uses that same delegated-work control plane.**
  The system no longer treats orchestration as a prompt-only delegation trick
  layered over the loop. Workflow creation, assignment, and lifecycle evidence
  now flow through one authoritative orchestration control surface that writes
  the same `tasks`, `task_events`, and `agent_delegation_outcomes` artifacts
  the runtime already exposes for task inspection and retry.
- **Admin roster inventory now consumes the shared agent registry producer.**
  `roboticus admin roster` and `roboticus admin subagents` are no longer
  allowed to treat the external API as their source of truth for persisted
  agent inventory. The CLI reads the same `internal/agentstate` projection used
  by operator-facing roster surfaces, while live mutation/control remains a
  separately permissioned daemon surface.
- **Operator RCA flow is now a canonical diagnostics surface, not a trace dump.**
  The WebUI observability surface is expected to consume `turn_diagnostics`
  summary + events as the authoritative RCA artifact and render them as one
  canonical decision flow. The operator contract is macro-by-default,
  detailed-on-demand, and grouped by task / envelope / routing / execution /
  recovery / outcome seams instead of raw event order. That contract is not
  allowed to disappear when a turn predates canonical diagnostics or the
  diagnostics artifact is missing: the flow surface must keep visible
  macro/detail controls and fall back explicitly to a trace-only narrative
  keyed by the turn id instead of silently collapsing back into the old stage
  dump. The desktop presentation contract is left-to-right and bounded, but
  more importantly it is singular: there is one decision flow, not a stage
  strip beside a second RCA rail. Macro mode uses compact flow blocks only,
  with dense status state consolidated into one narrow top banner instead of a
  row of large tiles. Turn conclusion and health rating should not compete
  with that strip; they may live in a separate bottom banner when space is
  tight. That top banner must use the same severity model as the flow itself:
  degraded status is yellow, latency above one second is yellow, latency above
  one minute is red, and `high` / `critical` pressure is red. The top-line
  `Health` value is not allowed to read like an unrelated hidden score; it
  must be explicitly derived from the aggregate of the category outcomes shown
  in the flow. Those banner chips are also not allowed to rely on insider
  shorthand alone: each top-line metric must expose an explanatory hover/focus
  tooltip so values such as `degraded`, `high`, or `swap 78.8%` can be
  interpreted by an operator without leaving the flow or querying logs. Visible
  node copy must stay utility-first: macro nodes show only the
  single most decision-relevant signal for that node, with duration as the
  default and routing as the explicit exception because the selected model is
  more important than repeating stage identity. Verbose explanation belongs in
  a true floating tooltip layer anchored to pointer/focus position or in
  explicit detail mode rather than permanently expanded text panels. Detail
  mode must preserve ordinality first: operators should read one chronological
  event timeline, with task / envelope / routing / execution / recovery /
  outcome shown as annotations, not as separate buckets that force manual
  reconstruction of sequence. The flow
  container itself must remain
  width-bounded to the usable main-pane area, accounting for persistent chrome
  such as the sidebar, and that bound must come from the real content pane
  rather than raw viewport math. If the decision rail outgrows that space, the
  surface must expose intentional horizontal scrolling contained inside that
  pane. The flow must also preserve causal atomicity for repeat execution:
  when any step runs more than once, the affected block must carry an explicit
  repeat marker and the operator must be able to infer, from the UI alone,
  whether an earlier attempt succeeded, which guard or verifier intervened
  afterward, the exact retry reason, whether the retry reused the same
  model/provider or widened to fallback, and the final outcome. Stale
  trace-only fallback overlays are not allowed to survive session changes,
  expanded-row changes, or collapse/expand transitions once canonical
  diagnostics are available. The conclusion banner is not allowed to merely
  acknowledge that diagnostics exist; it must synthesize what the evidence
  implies about the turn. For degraded or retried turns, that means naming the
  causal event that changed the path (for example a post-success guard retry),
  whether the route widened or stayed the same, and what that implies about the
  likely fault boundary. Flow nodes themselves should also encode outcome
  quality visually: green for clean execution, yellow for concerns or partial
  degradation, and red for broken or clearly failed paths. Those colors must be
  derived from the same persisted RCA evidence rather than ad hoc UI guesses.
- **Trace and diagnostics artifacts must share the same turn identity.**
  Observability is not allowed to infer RCA presence by heuristic timestamp or
  session adjacency. `pipeline_traces.turn_id` and `turn_diagnostics.turn_id`
  must be written from the same authoritative turn record ID on live turns, or
  the operator flow will misclassify fresh canonical-diagnostics turns as
  trace-only fallback.
- **Host resource state is now part of benchmark validity and RCA truth.**
  Baseline runs, prompt-level exercise rows, and live turn diagnostics are not
  allowed to omit the machine state they were executed under. CPU, memory,
  swap, and relevant process RSS snapshots must be captured on the same
  central seams that already own benchmark persistence and inference RCA,
  otherwise the system cannot distinguish a weak model from a saturated host.
- **Benchmark validity also requires model/runtime-state evidence.**
  Benchmark persistence is not allowed to record a zero-content or failed
  exercise row without also recording the execution preconditions for the
  specific model under test. At minimum, the persisted benchmark artifact must
  capture provider/model runtime state on the same start/end seams that already
  own host-resource snapshots, so operators can distinguish "the model
  responded badly" from "the model was missing, unloaded, unreachable, or
  otherwise not actually ready to serve the request."
- **Explicit session IDs must resolve to durable session truth or fail cleanly.**
  Session resolution is not allowed to fabricate an in-memory session shell
  for an explicit `session_id` that does not exist in `sessions` and then let
  message persistence trip a foreign-key constraint later. When a caller
  supplies a body-scoped session id, the pipeline must either prove that the
  session exists or reject the request as not found before any turn/message
  writes occur. A storage-time `500` here is a session-authority defect, not a
  valid runtime outcome.
- **Provider identity must survive routing target formatting.**
  Routing is not allowed to select a target on one provider and then erase that
  provider identity when the chosen target is formatted into a request model
  spec. Provider-qualified downstream namespaces such as
  `openrouter/openai/gpt-4o-mini` must preserve the outer execution provider
  (`openrouter`) instead of being reinterpreted later as a direct `openai`
  request. Otherwise the request path silently blames the wrong provider and
  turns configuration truth into spurious auth failures.
- **Successful side-effecting tool calls must be replay-protected inside a
  turn.**
  Once a tool that mutates the world has succeeded, the framework is not
  allowed to execute the same side-effecting call again in the same turn
  unless that tool explicitly declares replay safety. For note authoring,
  shell execution, authority mutation, delegation, or any other persistent
  effect, duplicate execution is a correctness risk rather than a mere latency
  concern. Replay protection must be decided from the same authoritative tool
  semantics map used by turn shaping, not from ad hoc name checks in the loop.
  Replay identity is also not allowed to collapse to raw argument equality:
  side-effecting tools must resolve one semantics-derived protected
  resource/effect fingerprint, with typed artifact proof taking precedence
  after a successful write. That protection is not allowed to remain an
  invisible loop detail: canonical diagnostics and operator RCA must expose
  replay suppression count, the protected tool/resource, and the suppression
  reason from the same persisted execution fact.
- **Procedural uncertainty should be allowed to pull applied memory before the
  model starts exploring.**
  Retrieval gating is not allowed to consider only continuity, evidence, and
  risk while ignoring “we may already know how to do this.” When the framework
  is procedurally uncertain about task execution, it should be able to consult
  learned workflows and prior outcome evidence — including known failures —
  before the model begins exploratory thrashing. That decision belongs on the
  same task-synthesis / perception seam that already owns intent,
  decomposition, source-of-truth, and retrieval policy so RCA can explain why
  applied-learning retrieval was or was not used. That explanation is not
  allowed to live only in trace annotations: canonical diagnostics must record
  a chronological event describing whether the framework looked for prior
  successes, prior failures, or both before the first inference call.
- **Current-turn retrieved evidence is the first memory authority.**
  Once the pipeline has already assembled `[Retrieved Evidence]`, `[Gaps]`, and
  the memory index for the current turn, the prompt is not allowed to tell the
  model to re-search memory unconditionally. Injected current-turn evidence must
  be treated as the first memory authority for that turn, and follow-up
  `recall_memory` / `search_memories` calls are only justified when that
  injected evidence or index is actually insufficient for the specific task.
  Otherwise the framework teaches the model to rediscover facts it already
  provided, inflates tool-bearing turns, and creates exploratory memory churn
  that RCA later has to explain as if it were model behavior instead of prompt
  contradiction.
- **Bounded multi-artifact authoring is still focused direct work.**
  A turn that asks for a small, explicit set of concrete artifacts — for
  example two or three notes/files with exact content and linking — is not
  allowed to fall out of the focused authoring path merely because it is no
  longer literally “single-step.” When the work is still direct, bounded, and
  artifact-shaped, task synthesis and envelope policy must keep it on a focused
  execution surface with artifact-proof requirements instead of classifying it
  as `complex` specialist work and dragging a heavy generic tool surface back
  into the request.
- **Source-backed authoring needs first-class source-read semantics.**
  When a turn asks the system to produce artifacts from an existing source file
  or other prompt-named input artifact, the focused authoring envelope is not
  allowed to treat authoritative source reads as an unknown or optional
  side-path. `read_file`-style source reads must live in the same central tool
  semantics map and focused-authoring tool policy as artifact writes, because
  the framework cannot close `source_artifact_unread` gaps honestly if the
  corrective path does not preserve source-read capability on the turn surface.
- **Source-backed exact artifact authoring must stay on the authoring path.**
  A turn that says “read this source artifact, then create these exact output
  artifacts” is not allowed to be upcast into the generic `code` / heavy /
  delegation path merely because it mentions JSON, runbooks, or workflow-like
  nouns. If the prompt already defines a bounded expected-artifact contract,
  task synthesis must keep the turn in the direct authoring family so the
  focused authoring tool surface and retry policy can do their job.
- **Verifier retries must translate source-proof gaps into corrective action.**
  A verifier finding such as `source_artifact_unread` is not allowed to remain
  a generic “revise your answer” prompt. The retry seam must own a structured
  corrective plan that tells the model what evidence to gather next, and when
  the missing proof is a prompt-named source artifact the corrective path must
  prefer authoritative source reads over memory-search churn. Otherwise the
  system knows what is wrong without changing the control path that caused it.
- **The selected tool surface is the only authority for prompt and execution.**
  Once the pipeline selects the bounded tool surface for a turn, both the
  prompt-layer tool guidance and the execution loop must obey that same set. A
  tool that is not on the selected surface is not allowed to stay named in
  generic prompt instructions, and an out-of-surface tool call is not allowed
  to execute merely because the global registry knows the tool name.
- **Verbose prompt tool rosters are a context-pressure regression.**
  Structured `llm.Request.Tools` remains the execution authority for providers
  that support tool definitions. Prompt text should carry a compact capability
  hint and model-accessible discovery/introspection path rather than restating
  every selected tool description. Provider-specific text rosters are allowed
  only behind an explicit compatibility profile when structured tools are not
  enough.
- **Artifact names are not authority-layer mutation directives.**
  A request to create or update a file/note named `runbook`, `policy`, `spec`,
  or similar is not allowed to flip the turn into authority-mutation mode by
  itself. Authority-layer mutation must be triggered by explicit persistence or
  registry semantics, not by generic file-authoring verbs plus artifact names.
- **Prompt-declared source artifacts are read-only turn resources.**
  If the prompt names an input artifact to read from, that source path is not
  allowed to remain a soft verifier hint only. The execution seam must carry it
  as a protected read-only resource for the current turn, and artifact-writing
  tools must reject attempts to overwrite that source path while satisfying the
  same request.
- **Source-backed authoring must pin an authoritative source-read tool.**
  If the prompt declares source artifacts and also asks for direct artifact
  creation or update, the focused tool surface must include an authoritative
  file-read tool rather than relying on semantic ranking to maybe discover one.
  `source_artifact_unread` is execution-critical, not a narrative-only
  afterthought, so the selection seam and retry policy must both preserve that
  fact.
- **Direct execution turns must not degrade into successful read-only research
  loops.**
  Once task synthesis says the turn should `execute_directly`, the loop is not
  allowed to keep spending successful runtime-context, workspace-inspection,
  capability-inventory, task-inspection, or memory-read calls forever while no
  artifact write, execution step, delegation step, or other real progress ever
  occurs. A small amount of exploration is legitimate; repeated successful
  read-only exploration without execution progress is framework-owned churn and
  must terminate on a central semantics-driven rule rather than a tool-name
  blacklist. Canonical diagnostics must expose the blocked tool, the
  exploration streak count, and the `exploratory_tool_churn` termination cause
  so operators can see that the framework stopped itself instead of blaming the
  model for an infinite research loop.
- **Exact-content artifact proof must originate once at the write boundary and
  survive into verification unchanged.**
  File/note/document-writing tools are not allowed to collapse successful
  artifact creation into a byte-count string and force guards, verifier, RCA,
  or the model itself to reverse-engineer what was written from lossy text. The
  write boundary must emit one typed artifact-proof payload containing at least
  artifact kind, path, bytes, content hash, and exact-content evidence when the
  write is small enough to preserve it safely. Session history must preserve
  that proof as typed tool-result metadata, and guard/verifier context must
  project that same proof forward instead of reparsing ad hoc strings. On
  direct authoring turns, successful artifact proof is the primary
  post-execution evidence for certainty checks; stale pre-inference retrieval
  gaps or contradictions are not allowed to outweigh proven artifact writes and
  force a degraded “cannot guarantee integrity” answer after the system already
  has exact write evidence.
- **Expected exact artifact specs must also be parsed once and reused across
  turn control, decomposition, and verification.**
  When a prompt explicitly names one to three artifacts and says they should
  contain exact content — including equivalent directive forms such as
  `containing exactly` and `with content` — that expectation is not allowed to
  be rediscovered by separate lexical heuristics in task synthesis,
  decomposition, turn-envelope policy, guard policy, and verifier logic. The
  pipeline must parse one bounded expected-artifact spec artifact from the
  prompt, resolve relative artifact names against any explicit container
  directory named in that same prompt, reuse that same typed expectation to
  keep the turn on the focused authoring path, prevent embedded artifact bodies
  from inflating decomposition, cut exact artifact bodies off before trailing
  post-artifact follow-up directives, compare it directly against typed write
  proof, and re-verify any verifier-triggered rewrite before finalization.
  Exact-content mismatch is an execution-critical failure, not a narrative
  concern, and must remain retry-blocking even after successful tool-backed
  progress.
- **Artifact verification must be symmetric across required, written, and
  claimed file sets.**
  The same authority that proves required artifacts were written is not allowed
  to ignore invented file claims in the answer or unexpected extra writes at
  the tool boundary. If the response names `gamma.txt`, or the runtime writes
  `gamma.txt`, but the exact requested artifact set only contains `alpha.txt`
  and `beta.txt`, verification must fail as an artifact-set violation instead
  of passing because the required files happened to conform.
- **Prompt-boundary artifact parsing must classify source/input artifacts
  separately from expected outputs.**
  If a turn says “read `requirements.txt`, then create `deploy-config.json` and
  `rollout-runbook.md`”, verifier claim checks are allowed to treat
  `requirements.txt` as evidence provenance, but they are not allowed to flag a
  truthful reference to that source file as an invented output artifact claim.
- **Novel procedural experience must be captured with future reuse in mind.**
  Once the framework learns that a workflow succeeded, failed, or only
  partially worked, that outcome is not allowed to remain buried in one-off
  conversational text. Distillation/promotion must preserve reusable
  procedural semantics, outcome polarity, and enough task-shape context for
  later applied-learning retrieval to ask not only “have we done this before”
  but also “did it work.” RCA must be able to show when a novel experience was
  judged reusable, which outcome polarity was captured, and whether the system
  merely stored an episodic lesson or promoted reusable procedural knowledge
  for future turns. Final turn disposition and verifier result must remain
  authoritative for that polarity; a degraded or verifier-failed turn is not
  allowed to be captured as `success` just because the underlying tool calls
  happened to succeed. Those facts are not allowed to remain detail-only side
  notes: the canonical RCA summary and the operator flow must treat
  pre-inference applied-learning and post-turn reuse capture as first-class
  causal facts in the same decision narrative as task, routing, execution,
  recovery, and outcome.
- **Structured tool I/O must pass through one normalization authority.**
  That authority is not allowed to stop at argument salvage inside the agent
  loop. Provider-facing tool message serialization and provider-returned tool
  message normalization must also be owned centrally, so formats like
  Ollama's documented `role=tool` + `tool_name` contract cannot drift behind
  an OpenAI-compatible fallback. The same canonical seam must be able to say
  `no_transform_needed`, `qualified_transform_applied`,
  `transform_failed`, or `no_qualified_transformer`, and those outcomes must
  be visible in RCA. Raw provider request/response envelopes for benchmark and
  RCA analysis must be captured from that same seam rather than reconstructed
  later from scored content alone.
  The framework is not allowed to hand malformed provider-emitted tool
  arguments straight to builtin/plugin/MCP tools and hope each tool invents
  its own repair logic. Tool-call arguments must cross one ordered
  normalization factory before policy evaluation and execution, and tool
  results must cross that same normalization authority before they are written
  back into session history or fed to the model. The zero-transform case is a
  valid outcome of that same pipeline, not a parallel bypass. Normalization is
  also not allowed to become a graveyard of silent one-off hacks: any repair,
  fidelity loss, or hard failure must be emitted as canonical RCA evidence so
  operators can see whether the framework repaired malformed tool I/O or
  rejected it honestly. The factory must also treat lack of a qualified
  transformer as a first-class outcome, because “we saw a malformed shape but
  did not have a safe transformer for it” is operationally different from both
  “no transform needed” and “repair failed.” Post-v1.0.7, this seam may be
  worth opening to data-driven or externally supplied normalizer definitions,
  but only after the core normalization contract, RCA visibility, and safety
  boundaries are proven under one in-process authority first.
- **Historical tool-call truth must not share mutable state with pending
  execution state.**
  The same tool-call set is used for two different purposes inside a turn:
  preserving what the model actually requested in conversation history and
  tracking which calls are still pending execution. Those are not allowed to
  share one mutable backing slice or the framework will silently rewrite the
  historical assistant message while resolving tool results. That poisons raw
  provider follow-up requests, canonical RCA envelopes, and operator trust
  because the system appears to have sent a different tool-call plan than the
  model actually emitted. Session history must preserve the original assistant
  tool-call set immutably, while pending execution state must be a separate
  mutable projection.
- **Agent roster surfaces must share one authoritative subagent projection.**
  The roster view and the editable subagent list are not allowed to drift by
  querying different route-local shapes over the same `sub_agents` corpus. The
  enriched roster projection is now the shared read model under
  `internal/agentstate`, with API routes, dashboard workspace state, and local
  CLI inventory acting as connectors over the same producer. The roster page
  may layer richer personality/mission data on top only where that page
  actually needs it.
- **Skill composition now has to use one shared runtime control plane as well.**
  Creating or updating skills is not allowed to remain a route-only file-write
  helper. The live runtime tool surface, admin/catalog install flow, and skill
  inventory must converge on one authoritative repository that owns both the
  on-disk skill artifact and the `skills` table row.
- **Simple direct tasks must not be widened into heavy autonomous turns by intent alone.**
  The envelope owner is no longer allowed to treat every `task` intent as
  `heavy` regardless of complexity and planned action. When task synthesis says
  `simple` + `execute_directly`, the first-pass request must stay on a focused
  execution envelope with bounded context, bounded tool surface, and
  retrieval only when concrete continuity or evidence signals require it.
  “Task” is too broad a bucket to justify full autonomous tool-bearing ReAct
  behavior by itself.
- **Retrieval for action turns must be evidence-based, not intent-defaulted.**
  Task synthesis and retrieval policy are not allowed to infer
  `retrieval_needed = true` merely because a turn is imperative. Direct
  authoring or file-manipulation requests that do not depend on prior state,
  historical context, or canonically retrieved evidence must be able to stay
  local to the workspace/tool surface. Otherwise the system manufactures
  pressure and autonomy for no gain.
- **Workspace-local vault authoring must be a first-class runtime capability.**
  Obsidian integration is not allowed to remain a prompt hint or an indirectly
  referenced skill. If a vault is configured and sits within the runtime's
  writable workspace/allowlist, the live tool surface must expose an explicit
  vault-authoring capability with semantics aligned to note creation/update.
  Operators should not have to rely on the model inferring that a generic file
  tool plus a prose hint imply safe vault authoring.
- **Capability truth must converge before inference.**
  Task synthesis, skill inventory, runtime skill loading, tool registration,
  prompt guidance, and operator UI are not allowed to maintain separate partial
  truths about what the agent can do. If an enabled skill exists in the
  authoritative inventory, the runtime must either load it into the live
  matcher/tool surface or mark it unavailable for a concrete reason that every
  other layer can see. DB-backed skill catalogs, filesystem-backed runtime
  matchers, and config-gated tool registration must not drift independently.
- **Skill inventory must be live, not boot-time.**
  File-backed skills installed by an operator, catalog flow, or agent-authored
  compose flow must become usable in the current daemon without restart. The
  live inventory owner must refresh the matcher, prompt skill list, capability
  fit corpus, introspection output, and UI-facing availability state from the
  same reconciliation pass. `/api/skills/reload` must perform that reload; it
  is not allowed to be a directory readability check.
- **Guard-context temporal atomicity must hold.**
  Cross-turn guards are not allowed to compare a completion against assistant
  content already emitted inside the same turn. `PreviousAssistant` and
  `PriorAssistantMessages` must exclude the in-flight turn's assistant output
  while still preserving current-turn tool results for truth/execution guards.
  Otherwise successful tool-backed confirmations are misclassified as
  repetition and the framework manufactures pointless retry churn.
- **Skill/capability matching must be semantic enough to preserve operator intent.**
  Capability fit is not allowed to be derived from whitespace-splitting raw
  skill names while ignoring enabled skill descriptions, triggers, aliases, or
  punctuation boundaries. Otherwise the system will conclude that `obsidian`
  and `vault` are missing even when `obsidian-vault` is installed and enabled.
- **Intent classification must not widen simple authoring turns on lexical noise.**
  The first-pass task classifier is not allowed to treat generic words like
  `test` inside filenames, titles, or note bodies as sufficient evidence for a
  coding turn. Simple document/note authoring requests must stay on the direct
  execution path unless stronger coding evidence exists.
- **Complexity classification must not upcast single-step direct authoring on word count alone.**
  A verbose but still single-step authoring/editing request is not allowed to
  become `moderate` or `complex` merely because the operator specified output
  constraints in full sentences. For direct note/document/file authoring, the
  classifier must weight structural step count and artifact count ahead of raw
  length, or the focused execution envelope can never activate on realistic
  operator requests.
- **Focused authoring turns must use a capability-scoped tool profile.**
  Once a turn is classified as simple direct note/document/file authoring, the
  focused envelope is not allowed to inherit the generic operational
  always-include set. The selected tool surface must be shaped by the tool's
  operation class: artifact-writing tools first, minimal runtime/workspace
  context second, retrieval only when continuity evidence exists, and no
  delegation, authority mutation, or unrelated operational inventory by
  default. Otherwise the framework remains formally "focused" while still
  shipping broad ambient capability baggage into the request.
- **Post-success retries must be adjudicated by execution progress, not style alone.**
  Once a turn has already made substantive execution progress — for example a
  successful artifact write or other successful tool-backed action — the guard
  and verifier layers are not allowed to trigger another full inference attempt
  for purely narrative-quality defects such as repetition or unsupported
  certainty. Those concerns still belong in RCA, but retry authority after
  progress must be reserved for execution-critical failures: false execution
  claims, materially incomplete work, broken output contracts, unmet stopping
  criteria, or other defects that make the claimed result untrustworthy.
- **Lifecycle policy must influence routing, not just candidate admission.**
  `niche` and `under_scrutiny` are not allowed to exist as operator-visible
  metadata while metascore still treats those models as normal winners for
  operator-facing light/standard turns. Once a model is admitted only
  narrowly, that policy has to bias selection away from it on ordinary
  orchestrator work unless the request shape actually justifies the niche.
- **Latency-nonviable is an operator-facing exclusion by default.**
  Models carrying `latency_nonviable` policy evidence are not ordinary
  interactive candidates. For orchestrator light/standard turns, routing must
  exclude them when any viable alternative remains; they may still be used for
  explicit overrides, benchmark/baseline work, subagent/background work, or
  requests whose shape explicitly justifies latency-tolerant local execution.
- **Fallback chains inherit routing truth.**
  A route that starts on a viable model and then falls through into duplicated
  or latency-nonviable fallback attempts is still one operator-visible turn.
  Fallback construction must therefore deduplicate candidates and apply the
  same request eligibility and light/standard orchestrator latency exclusions
  as primary routing.
- **CLI model inventory is local control-plane truth, not API summarization.**
  `roboticus models list` is an operator diagnostic surface. It must read
  local config and the local exercise scorecard directly, then display all
  known models with relative scoring, evidence coverage, intent scores, and
  model-attributable latency. A daemon/API dependency or an anemic
  "configured/available count" summary is not acceptable because it hides the
  comparative routing evidence the operator is trying to inspect.
- **Benchmarking is measurement, not live routing.**
  Lifecycle policy is a live-routing guardrail, not a benchmark admission gate.
  Benchmark commands must be able to measure disabled, benchmark-only, niche,
  and otherwise policy-demoted models because measurement is how the operator
  validates whether policy remains correct. Policy state may be reported as
  metadata in benchmark output; it must not block benchmark execution.
- **Routing RCA must distinguish exclusion from insufficient evidence.**
  The operator surface is not allowed to collapse all “model not chosen”
  outcomes into one opaque candidate list. Routing truth must preserve:
  hard exclusion (for example no tool capability, disabled policy, role
  mismatch), soft demotion (for example `niche`, `under_scrutiny`,
  `hardware_mismatch`), and evidence gaps (for example a model has never been
  exercised for the current intent class). That distinction is what makes
  recommendation-grade guidance possible: “this model was ignored because it
  has not been exercised for TOOL_USE yet” is fundamentally different from
  “this model was blocked because it cannot satisfy tool-bearing requests.”
  That distinction must live in the canonical `routing_chain_built` artifact
  itself, not only in lower-level trace annotations, so operator RCA, persisted
  recommendations, and future automated recovery all consume the same routing
  explanation surface.
- **Capability evidence must use one canonical model identity.**
  Baseline seeding, imported exercise rows, live intent observations, routing
  evidence, and operator recommendations are not allowed to maintain separate
  model-key spaces. If one seam uses `openrouter/openai/gpt-4o-mini`, another
  uses `openai/gpt-4o-mini`, and a third uses bare `gpt-4o-mini`, the system
  can store true evidence while still claiming the model is “unexercised.”
  That is architectural drift, not acceptable uncertainty. Intent-capability
  evidence must be normalized through the same canonical model key that routing
  policy and diagnostics already use. That authority must also resolve bare
  routed names, direct provider-qualified names, and nested execution-provider
  specs as aliases of the same exercised model where appropriate, and routing
  recommendations must only say “not exercised for TOOL_USE” when the
  canonical evidence store truly has no matching intent observations.
- **Intent-scoped exercise must remain matrix-owned, not connector-owned.**
  Exercising only `TOOL_USE`, `MEMORY_RECALL`, or any other intent class is
  allowed only as a filtered projection of the canonical exercise matrix owned
  by the shared exercise orchestrator. CLI flags, HTTP request bodies, and any
  future admin surfaces are not allowed to define their own prompt subsets,
  duplicate intent enumerations, or reinterpret what a capability slice means.
  The exercise factory must validate requested intent classes against the same
  canonical intent taxonomy used by routing evidence and persist the resulting
  rows with the same intent labels. Otherwise baseline evidence becomes
  connector-specific drift instead of one coherent capability truth surface.
- **Further operator-directed model-selection modes are intentionally deferred.**
  Curated or hand-selected routing modes may become worthwhile later, but
  `v1.0.7` intentionally keeps using the existing routing-policy seam plus RCA
  evidence to show where selection behavior actually needs to be hardened
  before introducing more routing modes.
- **Future router consultation must be read-only expert advice, not a second
  routing authority.**
  If the orchestrator later needs help choosing a pinned model during subagent
  composition, it must consult the router through a structured read-side
  recommendation artifact owned by the same routing/evidence policy seam. The
  orchestrator is not allowed to reimplement routing logic in prompt space or
  mutate router truth ad hoc. Any future `recommend-model-for-task-profile`
  style tool belongs to post-`v1.0.7` work and must return recommendation,
  confidence, exclusions, and evidence gaps from the router’s single source of
  truth.
- **Turn identity must remain operator-usable on observability surfaces.**
  A trace row is not allowed to hide the authoritative turn identity behind a
  twelve-character truncation with no copy affordance. Operators must be able
  to inspect and copy the full turn id directly from the observability table,
  and any tooltip or expanded detail view must preserve the same exact id
  without requiring screenshots or database spelunking.
- **Repeated routing-chain builds must preserve causal meaning.**
  The UI is not allowed to treat every repeated `routing_chain_built` event as
  if it were retry churn. A second routing pass after a tool result is normal
  for a tool-bearing ReAct turn; retry, fallback, and post-success guard churn
  are different failure modes. The canonical diagnostics projection must make
  that distinction explicit so operators can tell “follow-up pass after tool
  output” from “same-route retry” or “route widened under failure.”
- **Placeholder assistant scaffolding must be suppressed at the loop boundary.**
  Strings like `[assistant message]` or `[agent message]` are not legitimate
  assistant outputs and must not enter session history, guard comparison, RCA,
  or user-visible results. The loop owner must normalize or drop these
  placeholders before they can trigger repetition churn or contaminate
  diagnostics.
- **Behavior hardening is now an RCA-driven program, not an ad hoc bug queue.**
  Repeated firsthand failures and operator reports with canonical diagnostics
  are the authoritative intake for framework-owned behavior work. Each unique
  failure class must have its own roadmap entry, RCA visibility contract, and
  regression proof. `v1.0.7` is expected to fix the obvious repeated failures
  we can demonstrate, not to claim universal agent perfection.
- **Tool execution truth must be captured at the execution seam.**
  If the loop executed a tool call, the `tool_calls` audit table and the
  canonical RCA summary are not allowed to infer that fact later from partial
  history reconstruction. They must be updated from the same execution-owned
  event so a real tool-bearing turn cannot complete with `tool_call_count = 0`
  or an empty tool audit trail.
- **Personality setup interviewing must be owned by one shared contract.**
  The onboarding interview is not allowed to drift between API route wording,
  CLI/degraded fallback copy, and prompt-level LLM behavior. Pre-interview
  framing, question ordering, and convergence strategy belong to one shared
  interview contract: prime the operator to imagine a concrete archetype
  first, ask for the agent name as the first explicit question, then use
  repeated and differently-phrased behavioral probes to triangulate intended
  operating style instead of treating one shallow answer as sufficient. When
  the operator supplies a reference identity, the interview may use the known
  or inferred traits of that identity only as provisional seed assumptions
  that must be surfaced and confirmed, not as silent canonical truth.
- **Release publication and site distribution are now an explicit ownership
  seam.** A git tag is not operator-facing truth. The GitHub Release object,
  attached assets, `releases/latest`, site sync, and public installer scripts
  together define the live distribution contract. The `v1.0.6` failure showed
  that this seam must be treated as architecture, not release clerical work.
- **Release side-channel credentials must be named and optionality-scoped.**
  Cross-repository site dispatch is release-critical and must use the same
  `SITE_DISPATCH_PAT` secret contract as the Rust release workflow. Operator
  notifications are not release-critical distribution state; SMTP and Discord
  notifications must be skipped when their secrets are absent rather than
  failing an otherwise valid release. The release workflow summary remains the
  mandatory fallback report.
- **Persistent-artifact authorship and authority-layer mutation must stay distinct.**
  A turn that is trying to create or update an enduring operator-visible
  artifact (for example a vault note, document, or workspace file) is not
  allowed to treat semantic-memory or authority-layer mutation as equivalent
  proof of success. Tool selection must privilege artifact-writing operations
  and suppress authority-write tools when the turn does not actually call for
  policy/spec ingestion. Success claims such as “created”, “wrote”, “saved”, or
  “stored” are only valid when the turn has matching artifact-writing evidence,
  not merely inspection output or semantic-ingestion output.

For v1.0.7, the active parity backlog is no longer inferred from the historical
gap sections below. The authoritative remaining scope is:

- [docs/parity-forensics/parity-ledger.md](./parity-forensics/parity-ledger.md)
- [docs/parity-forensics/v1.0.7-roadmap.md](./parity-forensics/v1.0.7-roadmap.md)

The older gap sections remain valuable as closure history and evidence, but
they are not the release-driving backlog anymore.

| Category | Compliant | Gaps |
|----------|-----------|------|
| Connector-Factory Pattern | 8/8 entry points | 0 |
| Pipeline Stage Gating | 16 named stages | 0 |
| Guard Chain | 26 full / 6 stream | 0 |
| Post-Turn Parity (standard/stream) | Enforced by test | 0 |
| Security Claim Composition | Wired (v1.0.2) | **CLOSED** |
| HMAC Trust Boundaries | Active (v1.0.2) | **CLOSED** |
| Context Budget Tiers | L0-L3 config-driven (v1.0.4) | **CLOSED** |
| Memory Injection Guarantee | Two-stage (v1.0.1) | **CLOSED** |
| Topic-Aware Compression | StrategyTopicAware (v1.0.4) | **CLOSED** |
| Feature Parity Across Channels | Documented rationale per preset (v1.0.4) | **CLOSED** |
| Off-Pipeline Surfaces | 3 documented | 0 |
| WebSocket Transport (v1.0.3) | Thin connector | 0 |
| Config Schema Derivation (v1.0.3) | Struct-driven | 0 |
| Pipeline Cache Guards (v1.0.4) | Reject unparsed tool calls | 0 |
| Session-Aware Routing (v1.0.4) | Escalation tracker | 0 |
| Model Lifecycle Policy (v1.0.7) | State + reasoned eligibility filter ahead of metascore | 0 |
| **Agentic Retrieval Architecture (v1.0.5/v1.0.6)** | **Core runtime architecture materially wired** | **cleanup + follow-on gaps remain** |
| **Working Memory Persistence (v1.0.5)** | **Shutdown/startup** | **0** |
| **Post-Turn Reflection (v1.0.5)** | **Episode summaries** | **0** |
| **Release Control Plane (v1.0.7 hardening)** | **Now treated as architecture; site dispatch uses `SITE_DISPATCH_PAT`; notification absence is non-blocking** | **site deploy dispatch must stay compatible with site workflow triggers** |
| **Verifier/Critic (v1.0.7)** | **Claim-level verifier with structured contradiction + proof diagnostics** | **0** |

### v1.0.6 Agentic Architecture Layers

| Layer | Component | File | Status |
|-------|-----------|------|--------|
| 2 | Query Decomposer | `decomposer.go` | Wired into RetrieveWithMetrics |
| 5 | Procedural Memory | `retrieval_tiers.go` + migration 040 | Enriched schema + learned_skills |
| 8 | Retrieval Router | `router.go` + `daemon_adapters.go` | Wired into retrieval with production intent signals |
| 11 | Reranker | `reranker.go` | Wired into RetrieveWithMetrics |
| 12 | Context Assembly | `context_assembly.go` | Structured evidence with provenance/authority labels |
| 14 | Verifier/Critic | `verifier.go` + `pipeline_stages.go` | Claim-level verifier with retry, task-hint inputs, action-plan and canonical-source checks, freshness gating, subgoal evidence-support checks, and per-intent proof obligations |
| 16 | Reflection | `reflection.go` | Wired into PostTurnIngest |
| — | Working Memory Persistence | `working_persistence.go` | Wired into Daemon Stop/Start |
| 7 | Graph Facts Persistence | `043_knowledge_facts.sql`, `manager.go`, `retrieval_tiers.go`, `graph.go` | Persisted typed relations with provenance/freshness, reusable traversal API, and retrieved first-class evidence with path/impact traversal |

### Remaining Gaps To Full Vision

| Layer | Component | Status |
|-------|-----------|--------|
| 4 | Parallel Retrieval | Closed in the v1.0.7 worktree; routed tiers now fan out concurrently inside the retriever and merge deterministically in router order |
| 3 | Semantic read-path cleanup | Closed in the v1.0.7 worktree; semantic retrieval now uses an enriched category/key/value FTS corpus and a tier-scoped FTS fallback instead of heuristic SQL |

### v1.0.7 Active Architecture-Led Parity Items

| Roadmap ID | Title | Primary architecture seam |
|------------|-------|---------------------------|
| `PAR-008` | SSE MCP release-claim narrowing | SSE transport confidence must flow through one authoritative named-target validation harness and evidence artifact, with central MCP config conversion plus endpoint-discovery/auth-capable SSE transport semantics. v1.0.7 ships the harness and runtime seam, but the release claim is explicitly narrowed away from proven cross-vendor third-party SSE interoperability. |

---

## Reflect/Continuation Drops Working Memory — CLOSED

**Severity**: HIGH
**Architectural principle violated**: ReAct reflection and continuation are a
tighter action-request lens layered on top of conversation memory; they are not
allowed to replace conversation memory or leak control sentinels into
operator-facing chat.

**What the audit surfaced**:

Two structural defects in `internal/agent/loop.go` that together broke working
memory continuity for any turn that produced tool-backed observations:

1. **Reflect and continuation paths replaced full chat history with a
   synthetic 2-message scaffold.** Reflect (TOTOF) and continuation paths both
   built the next LLM request via
   `ContextBuilder.BuildRequestWithMessages(session, totof.Messages())` (and
   the equivalent for continuation). `BuildRequestWithMessages` discarded
   `session.Messages()` entirely and used only the synthetic
   `[system: instruction, user: TASK + observed + outcomes]` pair. Every prior
   user/assistant/tool message was invisible to the model for the duration of
   reflect and continuation. Across multi-turn sessions this manifested as the
   agent asking "which three games?" immediately after the user listed three
   games — the prior user turn was no longer in the model's prompt.
2. **`CONTINUE_EXECUTION` sentinel matching was brittle and leaked to chat.**
   Sentinel detection used `strings.HasPrefix(strings.TrimSpace(content),
   "CONTINUE_EXECUTION")`. When the model emitted any prose before the sentinel
   (the common case), the prefix check failed, the loop fell through to the
   final-answer persistence path, and the entire response — including the
   literal `CONTINUE_EXECUTION` control token — was persisted as the
   user-visible final answer.

These two defects compounded: continuity damage from history replacement made
the model more likely to produce reasoning prose that prefixed the sentinel,
which then leaked through the brittle prefix check.

**Why this matters**: TOTOF and continuation are not noise. They anchor the
model on canonical observed results so tool-calling decisions are grounded in
evidence, prevent dead-ending the action-request loop in blank or canned
output (via the `synthesizeFromToolResults` fallback), and provide a complete,
self-improving loop that knows when to finalize and when to continue. Their
value depends on running as a *tighter* lens layered on top of full
conversational memory, not in a vacuum that erases continuity.

**Design contract (codified with the working-memory / reflect-overlay fix)**:

- TOTOF / continuation brief is a **trailing system overlay**: positioned
  AFTER full conversation history in the LLM request, never before.
- The brief is the LAST message in the request so it stays prominent as the
  model's most recent contextual instruction (the "given everything above,
  here is the canonical reflection brief" verdict).
- Full `session.Messages()` is preserved verbatim — every prior
  user/assistant/tool turn remains visible.
- Synthetic user TASK messages are removed entirely. The real user turn
  already lives in `session.Messages()` and `lastUserTask()` was just
  re-extracting from it.
- TOTOF `Render()` text is unchanged: TASK / AUTHORITATIVE OBSERVED RESULTS /
  KEY TOOL OUTCOMES / OPEN ISSUES / FINALIZATION INSTRUCTION.
- Reflection-mode "tools disabled" and continuation-mode "execute only as far
  as the named remaining work" semantics remain in their respective
  instruction strings.
- The `synthesizeFromToolResults` empty-response fallback stays; blank/canned
  output is still architecturally prohibited.
- Control sentinels (`CONTINUE_EXECUTION` and any future ones) must never
  reach a `session.AddAssistantMessage*` site. Detection treats any discrete
  sentinel token in model output as framework control text, including inline
  emissions after prose, and assistant persistence sites must scrub surviving
  control text so a sentinel survival becomes a logged warning rather than a
  user-visible leak.

**Fix direction (implemented)**:

1. Add `ContextBuilder.BuildRequestWithTrailingSystemOverlay(session,
   overlay []string)` that builds the request from full `session.Messages()`
   and appends each overlay string as a system message at the END of the
   message list. Overlay tokens participate in the same budget accounting
   path memory and ambient system notes already use.
2. Migrate the reflect path to call the trailing-overlay builder with overlay
   = `[reflectInstruction, totof.Render()]`; stop calling `totof.Messages()`.
3. Migrate the continuation think path the same way with overlay =
   `[continuationInstruction, continuation.Render()]`.
4. Replace `strings.HasPrefix(trimmed, reflectContinuePrefix)` with a
   line-aware `detectContinueExecution(content) (taken bool, remainder
   string)` that anchors the sentinel to the start of any line. When taken,
   the prose-before-sentinel is dropped along with the sentinel itself; the
   framework consumed the response and the user sees only the eventual
   finalizing answer.
5. Add a `scrubControlSentinels(content) string` defensive pass invoked at
   every assistant-message-persist site so a sentinel survival logs a warning
   and persists only the cleaned content.
6. Remove `BuildRequestWithMessages`. The loop is its only caller and the
   trailing-overlay path replaces it.

These changes preserve the `R-TEOR-R` boundary (reflection consumes canonical
TOTOF state, continuation consumes a canonical continuation artifact), keep
TOTOF prominent as the action-request decision lens, and restore working
memory continuity for the operator-facing conversation.

**Additional regression exposure after repair attempts**:

The first repair closed the most obvious continuity loss — dropped
`session.Messages()` — but that alone is not sufficient. Working memory
durability depends on two independent streams reaching reflect and continuation:

1. full conversational history (`session.Messages()`)
2. pipeline-prepared active memory (`Session.MemoryContext()` and
   `Session.MemoryIndex()`)

If either stream is lost, the model can still appear to have "context" while
silently losing durable operator state. The reflect/continuation overlay seam
therefore has a stronger invariant: `BuildRequestWithTrailingSystemOverlay`
must preserve memory and memory-index system notes as well as chat history, and
tests must fail if TOTOF or continuation ever become a synthetic replacement
for working state.

The long mixed-topic continuity soak exposed a second continuity failure mode:
active working memory can exist but still be ineffective if it is selected by
recency alone. After an interruption and a by-the-way topic, relevant
current-session tool observations were older than newer low-value summaries, so
the final return turn fell back to long-term memory search and missed the actual
short-term record. Working-memory assembly must rank relevant current-session
entries ahead of merely recent entries when the prompt asks to resume,
reconcile, or return to an earlier topic.

The follow-up soak exposed a third, adjacent compression failure: topic
summaries preserved the initiating user prompt but not the assistant/tool
outcome. That let the model see that a filesystem count happened without seeing
the count, roadmap names, or top-level directories it needed to answer. Topic
compression must keep the smallest useful request/outcome pair, not a
question-only breadcrumb.

The same audit exposed a capability-discovery seam adjacent to the skill-use
regression: `introspect` is registered and classified, but was not pinned in
the default operational `AlwaysInclude` set. In embedding-failure or
tight-pruning conditions, that allowed the runtime's own capability discovery
tool to disappear while the agent was being asked about skills/tools. That is a
systemic capability-truth failure, not a model behavior issue.

The live ghola transcript exposed the sibling seam: when an operator explicitly
names a registered tool (`use the ghola tool ...`), semantic pruning still
treated that name as ordinary query text. If embeddings failed, were stale, or
ranked another tool higher, the named tool could disappear from the LLM tool
surface and the model could drift into an unrelated capability such as graph
lookup. Explicit operator-named tools are therefore per-turn pins: the pruner
may still apply policy and authority gates, but it is not allowed to hide the
registered tool before the model has a chance to call it.

---

## Tool Execution Interface Drift (Discovered During v1.0.8 Audit)

**Severity**: HIGH
**Architectural principle violated**: tool execution must have one authoritative
admission, classification, and approval seam

**What the audit surfaced**:

The agent tool-execution interface had degraded across multiple seams. Built-in
tools that operators believed were available were unreachable, and several
concentric admission gates silently stripped tools the operator pinned via
`AlwaysInclude`:

1. **Unregistered / non-core web discovery.** `WebSearchTool` and
   `HTTPFetchTool` were fully implemented in `internal/agent/tools/web.go`
   (with SSRF defenses and tests), but the runtime did not provide a reliable
   default search path. Operators saw no dependable public-web discovery
   capability unless they had separately configured an external search service,
   ghola, or Playwright MCP.
2. **Dead approval surface.** `agent.ExecutionRegistry` and a duplicate
   `agent.ApprovalManager` (in `internal/agent/capabilities.go`) defined a
   policy-aware unified-dispatch path that was never instantiated. The real
   approval manager lived under `internal/agent/policy.ApprovalManager`, was
   constructed at daemon boot, but `ClassifyTool` had no production callers.
   `cfg.Approvals.GatedTools` and `cfg.Approvals.BlockedTools` were therefore
   inert at the actual tool-dispatch site in the agent loop.
3. **Concentric admission gates**. `SelectToolDefs` (semantic ranker) →
   `filterToolDefsForPolicy` (operation-class admit list) → `MaxTools`
   truncation → `toolAllowedForTurnSurface` (final loop check). Each layer was
   correct in isolation, but the composition silently dropped pinned tools when
   any gate misclassified them as `OperationUnknown` or when truncation cut off
   the tail of a list that included pinned entries.
4. **`OperationClassForName` gaps and taxonomy drift.** Many registered tools
   (database tools `query_table`/`create_table`/`insert_row`/`alter_table`/
   `drop_table`, knowledge/procedural-memory tools `query_knowledge_graph`/
   `find_workflow`, introspection/composition tools `introspect`/
   `get_channel_health`/`compose-skill`, and the unregistered web tools) fell
   through to `OperationUnknown` or were assigned to the wrong surface.
   Focused profiles default-deny `OperationUnknown`, so unknown tools were
   silently dropped; misclassified procedural-memory tools leaked into
   no-retrieval turns and polluted action selection.
5. **`AlwaysInclude` drift.** `obsidian_write` was pinned by
   `tools.DefaultToolSearchConfig` but missing from the runtime
   `core.ToolSearchConfig` defaults that `daemon.go` actually loaded; the
   pruner default and the operator-effective default disagreed.
6. **Pinning semantics violated.** `applyToolPolicy.MaxTools` truncation took
   the first `MaxTools` items of a sorted list with no awareness of the pin
   set, so an operator-pinned tool that landed below position N was dropped.
7. **Unimplemented `BrowserExecutor`.** A `BrowserExecutor` interface lived in
   the dead `capabilities.go` surface with no implementation and no consumers.

**Why this matters**: operators cannot reason about tool availability if the
admission rules silently disagree with both the operator config and the tool
registry. A tool that is registered, pinned, and policy-permitted must be
reachable on the turn surface.

**Fix direction (closed in v1.0.8)**:

1. Make every registered built-in classified in `OperationClassForName` —
   introduce explicit `OperationDataRead`, `OperationDataWrite`, and
   `OperationWebRead` classes for hippocampus and HTTP-bound tools, and reuse
   existing classes where appropriate. `OperationUnknown` is now reserved for
   plugin/MCP tools that the registry has not described.
2. Allow the new operation classes through the relevant focused profiles in
   `toolAllowedForPolicy`, and admit `OperationDelegation` under
   `ToolProfileFocusedScheduling` so `retry-task` can reach the surface.
3. Extend `pipeline.ToolPruner` with an optional `AlwaysIncluded(session)
   []string` interface; `applyToolPolicy` now reads pin names from the pruner
   and re-admits any pinned name dropped by `filterToolDefsForPolicy` or
   `MaxTools` truncation. Pin survival is now an architectural invariant of
   the policy stage rather than a coincidence of ordering. Pin survival does
   not override explicit focused-envelope retrieval exclusions: memory-read
   pins must still be removed when `AllowRetrieval=false`, because otherwise
   action turns drift into stale retrieval instead of executing the
   action-specific tool.
   Generic tool-demonstration turns also get their own focused action surface:
   inventory tools can be present for explanation, but they are ranked behind
   safe non-inventory tools and cannot be the only proof of work.
4. Reconcile `core.Config.ToolSearch.AlwaysInclude` defaults with
   `tools.DefaultToolSearchConfig().AlwaysInclude`; both lists now include
   `obsidian_write`. Pinning a name that is not registered remains a silent
   no-op by design (Obsidian-disabled deployments simply never expose the
   tool).
5. Add a `core.WebToolsConfig` section and register web tools in `daemon.go`
   from one canonical config seam. `web_search` is now the default core
   public-web discovery surface, backed by a configurable endpoint and a
   built-in no-key search fallback. Raw URL fetch (`http_fetch`), ghola, and
   browser automation remain separate opt-in / externally registered
   capabilities because they execute broader network or browser actions.
6. Wire `policy.ApprovalManager.ClassifyTool` into the agent loop dispatch
   site. Blocked tools fail closed with a structured rejection result before
   policy-engine evaluation. Gated tools currently log and execute with a
   warning until the operator approval-flow is pipeline-owned (Rule 4.2/4.4)
   — the gating signal is now real even though operator UX is still pending.
7. Delete the dead `agent.ExecutionRegistry`, duplicate `agent.ApprovalManager`
   in `capabilities.go`, and the unimplemented `BrowserExecutor` interface.
   The single approval surface is `policy.ApprovalManager`; the single tool
   dispatch is `Loop.act` calling `ToolRegistry.Get(...).Execute(...)`.

8. Internal continuation overlays are non-renderable framework context. They
   may tell the model how to resolve a shorthand confirmation against prior
   action state, but guard retry and finalization must reject outputs that echo
   overlay labels such as `PENDING ACTION CONFIRMED`, `Background task`,
   `Previous assistant reply excerpt`, or `User confirmation`. Those labels are
   execution hints, not operator-facing prose.

9. Startup DB compatibility repair owns task-event schema drift. Older stores
   that created `task_events` with a narrow `event_type IN (...)` CHECK
   constraint must be rebuilt without that stale constraint during `Open()`,
   preserving rows and current runtime event names instead of forcing runtime
   tools to emit legacy-only vocabulary.

These changes preserve the Rule 4.2/4.4 ownership shape: pipeline owns
admission policy (operation-class allowlists, profile-aware pin survival,
approval classification), the agent loop owns dispatch and policy evaluation,
and the registry is a dumb catalog. Approval UX (gated approvals, request
lifecycle) remains an open architectural item for a future release; the
classification signal is now live and ready for that consumer.

---

## Release Control Plane Drift (Discovered After v1.0.6 Tagging)

**Severity**: HIGH
**Architectural principle violated**: operator-facing truth must have one
authoritative control plane

**What happened on 2026-04-19**:

- `v1.0.6` was tagged
- the tag-triggered release workflow failed before publishing a GitHub Release
- `releases/latest` therefore stayed at `v1.0.5`
- the site still served stale installer scripts with different checksum
  expectations than the source repo
- site sync was not triggered from the source release path and also expected
  source-tree registry files that were not present in the tagged tree

**Why this matters**: operators do not install "a tag." They install from the
GitHub Release object, `releases/latest`, `roboticus.ai/install.sh`,
`roboticus.ai/install.ps1`, and `roboticus upgrade all`. If those surfaces do
not agree, the release is structurally incomplete regardless of how clean the
source tag looks.

**Required fix direction**:

1. release workflow must validate the live published release object, not just
   local build artifacts
2. release workflow must fail if the tagged tree does not contain both
   `docs/releases/vX.Y.Z-release-notes.md` and a matching
   `CHANGELOG.md` section for `X.Y.Z`
3. source repo must trigger site sync on publication
4. site sync must copy canonical installer scripts from the tagged source repo
5. site sync must not assume absent release-tree directories are mandatory
6. public site content must not advertise unsupported fallback installs
7. source release workflow must use `SITE_DISPATCH_PAT` for the release-critical
   cross-repo dispatch, matching the Rust release contract
8. release notifications must be best-effort unless explicitly configured;
   missing SMTP/Discord secrets are not proof that published artifacts are
   incomplete

**v1.0.8 install repair addendum**:

Upgrade and local repair are one ownership seam, not two unrelated command
paths. `roboticus upgrade all` may replace the binary, reconcile provider and
skill state, and run post-upgrade maintenance; `roboticus mechanic --repair`
must be able to re-run the same safe cleanup primitives later if an existing
install is already drifted. Cleanup actions must be idempotent and explicitly
reported as healthy, repaired, skipped, needs manual action, or failed.
`healthy` means the primitive was checked and required no mutation; `skipped`
is reserved for not-applicable or intentionally-not-run work. Silent cleanup
that changes operator state without evidence is an architecture defect.

The repair contract is stronger than health checking. Any repair activity that
can be completed without human interaction, elevated external package-manager
authority, or destructive state loss belongs in `roboticus mechanic --repair`.
The command's job is to return the local install to a coherent runnable state
where that can be proven safely. When it cannot safely act, it must report
`needs_manual_action` with the blocked primitive and concrete evidence; it must
not merely observe the defect and leave the operator to infer what happened.
Database-derived corruption is included in that contract: the DB layer owns the
repair decision, and mechanic owns invoking it and displaying the evidence.
For authority-sensitive corrective actions that are safe but not silent, the
text-mode mechanic may prompt with the exact proposed action and a default-no
`[y/N]` confirmation. JSON mode and non-interactive stdin must never prompt;
they must report the same proposed action as structured evidence.

**v1.0.8 pending-action addendum**:

Operator confirmations are not generic social turns when the previous assistant
left an unresolved proposed next action. The session boundary must preserve
typed pending-action state when available, but continuity is not allowed to
depend only on exact phrases like `please do`, `go ahead`, or `continue`. If the
previous assistant proposed a concrete next step, a short non-question response
must be resolved against that state unless it is clearly negative, corrective,
sarcastic, or a new explicit task. Greeting shortcuts are architecturally
incorrect while unresolved action state exists. The durable history loader is
part of this contract: bounded reloads must keep the newest session tail before
short-followup expansion runs, otherwise the pending-action detector is denied
the evidence it needs.

---

## Gap 1: SecurityClaim Resolvers Defined But Never Called

**Severity**: CLOSED
**Rust principle violated**: Section 5 (Clear Boundaries) — "Authority resolution" belongs in Pipeline

**Current state**: Closed in v1.0.6. Stage 8 (`authority_resolution`) is the live owner for `SecurityClaim` composition. The pipeline resolves channel/API/A2A claims through the proper resolver path, attaches the resolved claim to the session, annotates `authority` and `claim_sources` on the trace, and applies threat-caution downgrade on the live path.

**Rust behavior**: Every entry point constructs a proper SecurityClaim via the corresponding resolver. The claim carries through the entire pipeline and is attached to every tool call for audit.

**Fix**: Completed. Remaining work is transport-by-transport classification and broader cross-layer sandbox audit, not basic claim-owner wiring.

---

## Gap 2: API Routes Never Set Input.Claim

**Severity**: CLOSED
**Rust principle violated**: Section 6 (Feature Parity Across Channels) — all channels access same capabilities

**Current state**: Closed in v1.0.6. API-key routes do not need to synthesize `ChannelClaimContext`; under `AuthorityAPIKey`, Stage 8 resolves the claim through `ResolveAPIClaim(...)`. The old route-level `Input.Claim` scaffolding was removed because it obscured the true live owner.

**Rust behavior**: API requests also go through claim resolution (`resolve_api_claim`), producing a SecurityClaim with source tracking.

**Fix**: Completed by making Stage 8 the canonical API claim owner and removing dead route-layer claim placeholders.

---

## Gap 3: HMAC Trust Boundaries Passive — Model Not Instructed

**Severity**: MEDIUM
**Rust principle violated**: Section 4 (Cognitive Scaffold) — "the framework must preserve the model's reasoning chain"

**Current state**: `internal/agent/hmac_boundary.go` implements HMAC-SHA256 signing and verification. `SanitizeModelOutput()` strips forged markers. But:
- The system prompt (`internal/agent/prompt.go`) never mentions trust boundaries
- The model has no instruction to generate or respect boundaries
- Verification only catches markers that happen to be present (passive defense)

**Rust behavior**: System prompt includes boundary instructions. Boundaries are injected between prompt sections. Model output is verified against expected section structure.

**Fix**: Inject HMAC boundary markers between system prompt sections (personality, firmware, tools). Add verification on model output to detect section tampering. This is the Rust `inject_hmac_boundary` / `verify_hmac_boundary` pattern.

---

## Gap 4: Memory Injection Not Guaranteed — CLOSED (v1.0.1)

**Severity**: HIGH → **RESOLVED**
**Rust principle violated**: Section 4 (Cognitive Scaffold)

**Resolution (v1.0.1)**: Complete overhaul of memory injection architecture:
1. Two-stage injection: `RetrieveDirectOnly()` injects only working + ambient;
   all other tiers accessed via query-aware memory index + `recall_memory`/`search_memories` tools
2. Empty memory index injects orientation marker directing model to `search_memories(query)`
3. Query-aware `BuildMemoryIndex()` surfaces topic-matched entries alongside tier-priority top-N
4. Anti-confabulation behavioral contract prevents model from fabricating memories
5. `search_memories(query)` tool (beyond-parity) gives model on-demand FTS5 + LIKE search

**Files changed**: `daemon.go`, `retrieval.go`, `memory_recall.go`, `prompt.go`, `schema.go`
**Tests**: 15 regression tests in `memory_search_test.go`, `retrieval_direct_test.go`, `client_formats_test.go`
**Remaining**: Skill/subagent execution paths still bypass `buildAgentContext()` (tracked separately)

---

## Gap 5: Context Budget Missing Tier System — CLOSED (v1.0.4)

**Severity**: MEDIUM → **RESOLVED**
**Rust principle violated**: Section 4 (Cognitive Scaffold)

**Resolution (v1.0.4)**: Config-driven context budget tiers:
1. `ContextBudget.L0` through `.L3` fields added to config struct with defaults matching Rust (8K, 8K, 16K, 32K)
2. `SoulMaxContextPct` (0.4 default) caps personality budget
3. `ChannelMinimum` ("L1") enforces minimum tier per channel
4. Hardcoded budget percentages in pipeline/agent replaced with config-driven values
5. `EstimateTokens()` replaces all `len/4` heuristics with UTF-8 aware per-script estimation

**Files changed**: `config.go`, `config_defaults.go`, `tokencount.go` (new), 10+ call sites updated

---

## Gap 6: Topic-Aware History Compression Missing — CLOSED (v1.0.4)

**Severity**: MEDIUM → **RESOLVED**
**Rust principle violated**: Section 4 (Cognitive Scaffold)

**Resolution (v1.0.4)**: `StrategyTopicAware` compression strategy:
1. `CompressWithTopicAwareness()` groups messages by topic using Jaccard keyword similarity
2. Current-topic messages preserved in full; off-topic compressed aggressively
3. New `CompressionStrategy` enum value alongside existing `StrategyTruncate` and `StrategyDropLowRelevance`
4. Uses existing embedding infrastructure for topic similarity detection

**Files changed**: `compression.go`, `topic_compression.go` (new)

---

## Gap 7: Feature Parity — Channel Presets Missing Specialist/Skill — CLOSED (v1.0.4)

**Severity**: LOW → **RESOLVED**
**Rust principle violated**: Section 6 (Feature Parity)

**Resolution (v1.0.4)**: All four preset functions (`PresetAPI`, `PresetStreaming`, `PresetChannel`, `PresetCron`) now carry doc comments with explicit "Stage rationale for non-default values" sections documenting *why* each stage is enabled or disabled per preset:
- `PresetAPI`: SpecialistControls/SkillFirst disabled — API clients manage their own specialist UX
- `PresetStreaming`: GuardSetStream (6 guards) — retry-capable guards excluded from streaming; no nickname mid-stream
- `PresetChannel`: SpecialistControls/SkillFirst enabled — interactive specialist creation + trigger-based skills
- `PresetCron`: DedupTracking/Delegation/Shortcuts disabled — scheduler guarantees uniqueness, tasks self-contained

**Fix**: Add doc comments to each preset function documenting the rationale for any disabled stage, matching the Rust architecture's table format.

---

## Model Lifecycle Policy And Routing Eligibility (v1.0.7)

**Severity**: CLOSED
**Architecture principle extended**: eligibility is decided before ranking.

**Current state**: Closed in v1.0.7. The Go implementation now treats model
policy as an explicit architecture seam instead of an accidental byproduct of
metascore tuning. The policy is no longer only an in-memory/config concern; it
has a persistent operator-managed lifecycle store with merge semantics against
configured defaults.

- per-model lifecycle state is configurable and inspectable:
  - `enabled`
  - `niche`
  - `disabled`
  - `benchmark_only`
- per-model role eligibility is configurable and inspectable:
  - orchestrator
  - subagent
- every lifecycle decision may carry:
  - primary reason code
  - secondary reason codes
  - operator-readable reason text
  - evidence references
  - source
- policy is resolved centrally from:
  - configured defaults
  - persisted operator overrides
  - canonical normalization of provider-qualified model specs
- live routing now filters candidates by lifecycle state and role eligibility
  before metascore or heuristic ranking runs
- benchmark/exercise selection uses the same lifecycle policy seam instead of
  a second ad hoc allowlist

**Architectural rule**: metascore is not allowed to stand in for hard policy.
A model that is disabled or benchmark-only must never enter the live routing
pool. A model that is subagent-only must never be considered for
operator-facing orchestration. Ranking happens only inside the surviving
eligible set.

**Why this matters**: the benchmark program has already shown that “installed”
and “live-routable on this hardware” are not the same thing. Without explicit
model policy states, the runtime keeps overloading ranking heuristics to solve
a lifecycle-management problem they were never meant to own.

**Architectural rule**: policy resolution happens once, centrally, and is then
reused by live routing, benchmark selection, diagnostics, and operator/admin
surfaces. State transitions must remain reasoned and evidenced; hidden
blocklists are not an acceptable substitute.

**Documentation follow-through**: the primary C4 document
(`docs/architecture-rules-diagrams.md`, appendix) now reflects this seam directly. Model lifecycle policy,
benchmark history, canonical turn diagnostics, and the operator-facing
WebSocket/webchannel observability surface are shown as first-class containers
instead of being implied only by code or supplementary rules diagrams.

---

## WebSocket-First Dashboard Architecture (v1.0.3)

**Severity**: N/A (new capability, not a gap)
**Architectural assessment**: COMPLIANT

The v1.0.3 WebSocket-first dashboard replaces all HTTP polling with topic-based subscriptions. Key architectural properties:

1. **Thin connector**: `ws_protocol.go` handles upgrade, ticket validation, and message framing only. No business logic.
2. **Pipeline bridge**: Pipeline stages publish lifecycle events (session start/end, trace, health) to the EventBus. The WS layer subscribes and broadcasts — it does not query or transform.
3. **Ticket authentication**: WS connections require a pre-validated ticket (anti-CSRF, anti-replay). Ticket issuance is in the API route layer; validation is in the WS upgrade handler.
4. **Topic isolation**: `ws_topics.go` defines a registry of subscribable topics. Clients subscribe to specific topics; the server does not broadcast everything to everyone.
5. **Zero polling**: All `setInterval`-based polling removed from dashboard. All state updates arrive via WS push.

This is a transport-layer change. The pipeline remains the single behavioral authority. The WS layer is a delivery connector, analogous to the existing SSE streaming connector.

---

## v1.0.4 Architectural Changes

### Pipeline Stage Extraction
`pipeline.Run()` refactored from 874-line monolith to 16 named stage methods operating on a `pipelineContext` struct. Each stage returns `(*Outcome, error)` or mutates context. Zero behavioral change — all existing tests pass unchanged. This is the first step toward pluggable stage pipelines.

### Security Hardening
- `Store.DB()` deleted — no raw `*sql.DB` access. Architecture test prevents re-introduction.
- Wallet passphrase keystore-only — env var fallback and machine-derived passphrase removed.
- Cache guards reject responses containing unparsed tool call JSON (`"tool_call"`, `"function_call"`).
- All credential config fields (`APIKeyEnv`, `TokenEnv`, `PasswordEnv`) removed — keystore is the only credential store.

### Session-Aware Model Routing
`SessionEscalationTracker` monitors per-session inference quality. On 2+ consecutive failures or quality < 0.3 for 3+ turns, the router escalates to a higher-capability model. This is stateful routing — the router maintains session context, not just per-request signals.

### Financial Action Verification
`FinancialActionTruthGuard` added to the guard chain (26th guard). Before a pipeline response claiming financial success is delivered, the guard verifies the claimed action against tool execution output. Prevents fabricated trading/transfer results.

### Cross-Layer Security / Sandbox Truth Ownership
v1.0.6 also tightened a cross-cutting architectural seam that had been too
implicit in earlier releases:

- Stage 8 is the live owner for `SecurityClaim` composition.
- Policy evaluation and tool/runtime path resolution now share substantially
  tighter sandbox and config-protection semantics.
- Post-inference truth guards have been narrowed so they preserve real
  policy/sandbox denials and failed execution outcomes instead of flattening
  every denial-shaped answer into a fake-capability case.

This is not just "more guards." It is an ownership correction: policy and tool
runtime define what actually happened; post-inference guards are only allowed to
police fabricated narration around that outcome.

### v1.0.6 Final Closure Verdict

The parity program for v1.0.6 is now **decision-complete**.

- Every scoped parity system has a final disposition in
  `docs/parity-forensics/parity-ledger.md`.
- The codebase was materially strengthened in ways that are now backed by both
  runtime tests and durable architecture documentation.
- Prompt compression is **not** part of that strengthening story for this
  release. It failed the corrected history-bearing soak gate and now has an
  explicit benchmark-only disposition: disabled by default, not recommended for
  live use, and retained only for controlled comparison work.

The explicit release-readiness answer for v1.0.6 is:

**Yes** — the code was materially strengthened, and the docs now record that
strengthening truthfully, with the remaining deferred items called out
explicitly rather than hidden behind vague unresolved language.

### Final Audits

#### Architectural Audit

- Single ownership is now explicit for the highest-risk seams:
  request construction, tool pruning, routing truth, checkpoint lifecycle,
  plugin runtime lifecycle, webhook normalization, MCP runtime tool sync, and
  policy/sandbox truth.
- The major shadow-path contradictions found during parity work were either
  removed or demoted out of the live path.
- Durable docs now reflect the validated ownership model rather than the older
  generic container story alone.

#### Functional Audit

- Release-facing claims are supportable by the runtime and tests.
- Channel, scheduler, MCP, cache, and guard behavior now match their documented
  operator contracts closely enough to treat remaining differences as accepted
  deviations or explicit deferrals.
- Prompt compression is clearly benchmark-only and is not being presented as a
  release-ready feature or live optimization.

#### Fitness Audit

- Test coverage now pins the newly closed seams directly, including request
  artifact invariants, selected tool-surface reuse, routing trace truth,
  checkpoint lifecycle, MCP timeout/tool-surface truth, and route-family
  observability contracts.
- Observability surfaces are materially more truthful: canonical route-family
  ownership is explicit, dead MCP transports no longer masquerade as healthy,
  and release notes now function as audited truth surfaces rather than vague
  confidence prose.
- The recent fixes reduced ambiguity and drift overall; they did not add new
  broad subsystems or placeholder abstractions.

### v1.0.7 Root Cause Analysis + Final Parity Goal

v1.0.7 should be treated as the **Root Cause Analysis build** for inference
stalling and fallback behavior, and as the release that takes the remaining
post-v1.0.6 deferred parity edges to final disposition.

The current runtime can show that inference ran long and that a provider
eventually timed out, but it still cannot attribute the delay precisely enough
to distinguish:

- bad route choice
- provider queueing or cold start
- machine saturation
- time-to-first-header failure
- fallback-chain delay

That is a post-v1.0.6 architecture goal, not a v1.0.6 release blocker. The
next release should add first-class per-attempt timing, fallback-chain
attribution, router health inputs, and user-visible stall/reroute status so the
system can explain and react to this class of failure from runtime truth rather
than operator guesswork. It should also take the remaining accepted/deferred
parity edges from v1.0.6 and either retire them, redesign them, or close them
with explicit final rationale rather than leaving them as indefinite release
residue.

### Request Artifact Ownership
v1.0.6 clarified that the final `llm.Request` is itself an architectural
artifact, not just a local implementation detail. The validated ownership is:

- Stage 8 / 8.5 prepare authority and memory artifacts.
- Tool pruning writes the selected structured tool surface before request
  assembly.
- `ContextBuilder.BuildRequest` owns final message assembly, including
  checkpoint digest restore, history compaction/compression, and prompt-layer
  tool roster alignment.
- Routing trace and model-selection audit must reflect that actual request,
  rather than a synthetic user-only approximation.

This closes an important class of migration errors where parity-looking helper
code existed, but the actual inference artifact was still assembled by weaker
or duplicate paths.

### Continuity / Learning Artifact Ownership
v1.0.6 also moved continuity work closer to long-term architecture instead of
release-specific patching:

- checkpoint save/load/prune now share repository-owned lifecycle seams
- reflection reads real turn artifacts instead of zero-duration and adjacency
  proxies
- `episodic_memory` now stores both a compact human-readable summary and a
  structured `content_json` payload
- consolidation prefers the structured payload over reparsing compact text

That is an architectural shift toward durable, machine-consumable turn state.
It materially lowers the risk of future drift caused by helper-specific string
formats becoming accidental downstream contracts.

### v1.0.8 Channel-Independent Tool Surface Truth
The Telegram Metacritic/Playwright regression exposed a new but precise
architecture violation: the connector path correctly entered
`pipeline.RunPipeline`, but the turn-envelope optimization still collapsed
short channel prompts into a zero-tool lightweight surface before registered
tool pins were considered. That let the model claim missing web/browser
capability even though `ghola` and Playwright MCP tools were registered.

The corrected ownership rule is:

- connector paths remain thin and share `pipeline.RunPipeline`
- explicit registered-tool mentions and public-web/page requests are turn-local
  pins owned by the pruner
- lightweight/social-turn optimization may reduce budget, but cannot bypass pin
  discovery or collapse the selected tool surface to zero when pins exist
- accepted channel messages carry the same trust claim regardless of whether
  they arrived through polling or webhook delivery; the adapter/parser is the
  allowlist boundary, and the connector must not silently discard that evidence
- channel-specific behavior is not allowed to define a second capability truth
  path; API, Telegram, webhooks, and polling all consume the same selected tool
  surface semantics
- post-inference truth guards consume the selected tool surface as capability
  evidence, not only completed tool calls. A model may report a selected tool's
  concrete failure, denial, or missing target, but it cannot truthfully claim
  missing browser/web/tool capability while that capability is present on the
  selected surface and no policy/tool evidence contradicts it
- task synthesis consumes the unified capability lexicon used by runtime tool
  selection and prompt construction, not only DB-backed skill text. Registered
  MCP, browser, ghola, web-channel, and built-in tools are capability evidence
  before execution; synthesis may report execution uncertainty, but it must not
  classify registered runtime tool words as missing skills
- explicit public-web/browser/Playwright requests use a focused web-read turn
  envelope. The proof path is a web-channel/browser tool attempt, not broad
  runtime self-inspection; generic operational tools are therefore excluded from
  that surface unless specifically requested
- guard retries are recoverable diagnostic events. When the final response is
  selected cleanly and no guard violation remains, RCA must preserve the
  `guard_retry_recovered` diagnosis without falsely classifying the whole turn
  as degraded
- agent inventory has the same single-source requirement. The workspace canvas
  and Agents page may render different projections, but they must consume one
  roster composition seam rather than separately reconstructing orchestrator and
  subagent lists. Dashboard delivery is websocket-topic owned; HTTP routes may
  expose the same truth for management/debug/bootstrap, but the interface must
  not use direct API polling as its control path
- `sub_agents` table membership is the runtime truth that a row is a taskable
  subagent. Legacy role labels such as `specialist`, `worker`, or route-local
  aliases may be preserved as `source_role` metadata, but UI and API roster
  projections must normalize the operational `role` to `subagent` so
  Workspace, Agents: Roster, and Agents: List cannot disagree about whether a
  worker exists
- Workspace is an Agents projection, not a separate top-level ownership plane.
  The dashboard may keep the canvas rendering distinct, but navigation and
  state flow should treat it as an Agents tab backed by the same websocket
  roster snapshot. Because it is now a tab, Workspace must preserve the same
  Agents page chrome, spacing, and transition behavior as Roster and List; only
  the tab body may switch to the canvas layout
- Context is a Sessions projection, not a separate top-level ownership plane.
  Session conversation lists and context/turn forensics may render different
  projections, but they must consume the same session inventory truth. A
  Context empty state may only claim no recorded turns when the session
  inventory includes reliable turn counts or an explicit turn lookup proves it
- Context session selection must include high-level forensic coverage before
  the operator opens a session. At minimum the picker must expose turn count,
  message count, trace/snapshot coverage, latest activity, and token/cost totals
  when known, so operators can distinguish rich sessions from historical rows
  that cannot produce context-footprint detail.
- Session context drill-down must use canonical turn identity end to end.
  `session_messages.id` is not a turn id. Any UI action that loads turn
  context, tools, model selection, feedback, or analysis must be backed by
  `turns.id` from the session-turn inventory; message IDs may be displayed as
  transcript evidence but cannot drive turn-forensics routes.
- Session context drill-down must prefer request-footprint evidence from
  pipeline traces when durable `context_snapshots` rows are missing or stale.
  A missing snapshot is a coverage state, not proof that the turn lacks context
  diagnostics.
- Session context footprint projection must make context pressure visually
  inspectable, not merely numerically reported. The turn-detail view should
  render the request footprint as a vertical allocation bar whose slice heights
  reflect each slice's percentage of available context. Do not inflate
  zero-token or tiny slices for label convenience; exact values for small slices
  belong in the slice-selected detail pane beside the bar.
  The selected slice must have an explicit visual indicator so operators can
  connect aggregate budget pressure to the exact system, tools, memory,
  history, user, reflection, or unused-budget payload behind it.
- Reflection payload pressure is now a first-class architecture gap. Reflection
  should behave like memory retrieval: provide a compact index/hint that useful
  evidence exists, then expose detailed reflective artifacts through tools or
  explicit drill-down. Large always-on reflection overlays are a force-feed
  pattern that can crowd out user instructions and working context.
- The `System` context slice must expose constituent prompt sections in the
  selected-slice detail pane. An aggregate system-token number is insufficient
  for tuning because it hides whether pressure comes from platform rules,
  identity/personality text, tool-use contracts, runtime notes, inspection
  target context, or another prompt component.
- System section labels must preserve prompt-source provenance. Broad labels
  such as "Identity / Personality" are insufficient when multiple sections
  originate from different sources; operators need to distinguish the
  `FIRMWARE` immutable user-agent contract from the agent header and `OS`
  identity/voice entries. `FIRMWARE` must be first when present because it
  defines fundamental agent behavior in RFC 2119-style terms before malleable
  personality or platform metadata enter the prompt.
- FIRMWARE and OS are expectation/coherency mechanisms, not decorative prompt
  text. FIRMWARE is mandatory and immutable; OS is expected for operator-facing
  agents but may be omitted for subagents or constrained model profiles when
  the overhead would reduce execution reliability.
- FIRMWARE absence is a runtime defect, not an optional configuration state.
  Missing, empty, or unparsable custom firmware may fall back to defaults, but
  the final model request must still contain a FIRMWARE contract section before
  agent identity/personality.
- Mandatory FIRMWARE must be budget-bounded. If it grows large enough to crowd
  out working context, the failure is architectural: expectations should move
  into a smaller contract, OS/operator/directive layers, or retrievable context
  instead of bloating the immutable contract.
- Benchmark resource telemetry must be operator-visible at the same surface
  where baseline fitness is evaluated. Persisting `baseline_runs` and
  `exercise_results` resource/model-state snapshots is insufficient if Prompt
  Performance only renders quality and latency. Operators need current UI
  evidence for CPU, load, memory, Roboticus RSS, Ollama RSS, model reachability,
  loaded state, and VRAM before attributing latency or quality variance to the
  model under test.
- Selected context-footprint slices need the same visual decomposition as the
  top-level request footprint. Operators should be able to see, for example,
  how the `System` slice is divided across FIRMWARE, OS, skills, tool-use
  rules, and runtime notes without reading a long list first.
- Model-selection forensics rendering must distinguish missing candidate
  detail from negative evidence. Blank rows with repeated "no" badges are
  worse than useless because they imply evaluated candidates while hiding
  candidate names, sources, providers, and reasons.
- Turn analysis rendering must follow the route contract. `/api/turns/{id}/analyze`
  returns `analysis` and `heuristic_tips`; dashboard renderers must not invent
  a parallel `summary`/`tips` contract that silently degrades successful
  analysis into "No summary."
- Runtime version must be visible in the persistent dashboard chrome. The
  sidebar footer may carry the canonical version, but the header must also
  expose the same health-derived runtime version so small screens, collapsed
  sidebars, and scroll states do not hide deployment truth.
- API and dashboard webchannels are independently permissioned surfaces, not
  synonyms. `/api/**` means externally addressable API/control/data access and
  must be secured as such. Dashboard webchannels are dashboard-private state and
  event delivery lanes; they may share producers with API routes, but they are
  not API calls and must not inherit API permission assumptions by accident
- the API-boundary audit must cover the whole application, not only CLI
  commands. `docs/testing/application-api-boundary-audit.md` is the canonical
  inventory for CLI, TUI, dashboard SPA, webchannel topic bridges, live soak
  scripts, route tests, and documentation examples until shared producers and
  dashboard-private webchannels replace public API loopback where appropriate
- memory-index injection is part of retrieval, not a loophole around memory
  state. Stale, pruned, deduped, and otherwise non-active memories must not be
  surfaced through `memory_index` just because the derived index row still
  exists; focused web/browser turns are especially sensitive because mutable
  current web state should be proven by tools rather than reinforced by stale
  recollections
- mixed human-agent continuity must be tested as a durable session, not as
  isolated prompt/response cases. Normal operator interaction starts broad,
  narrows through clarification, uses tools, waits, resumes with shorthand, and
  expects prior observed facts to remain authoritative. The soak gate must
  model at least 25 turns of that pattern so context resets and false access or
  capability denials are caught before release. The canonical long soak must
  include a broad-to-narrow topic, a tool-use interruption with drilldown
  questions, an unrelated "by the way" topic, and a return to the original
  narrowed topic that incorporates intervening observed facts. The same
  interaction must stay available to post-turn memory mining so useful
  relationship, workflow, and project context can be persisted or deliberately
  ignored by policy instead of disappearing with the prompt window.
- behavior-remediation soaks must be named, replayable release gates rather
  than ad hoc transcript claims. Every release behavior fix that corrects an
  operator-visible regression needs a corresponding live soak scenario or a
  documented reason that the behavior is not agent-facing. v1.0.8 therefore
  requires explicit live scenarios for artifact-write truth, architecture/code
  review initiative, continuation after unresolved next steps, and false
  capability-denial avoidance in addition to the long mixed-topic continuity
  soak.
- current-turn tool evidence is itself a guard-relevance authority. A truth
  guard must not exit early just because a classifier assigned a weak or
  unrelated intent label when the same turn has successful tool results or a
  selected tool surface. Runtime evidence outranks inferred intent labels for
  capability-denial and execution-truth decisions.
- reflection open issues are control state, not a writing prompt. When a
  previous guard/verifier issue says a required evidence class is missing,
  reflection cannot finalize unless the session now contains the matching typed
  proof or a concrete block. Otherwise the loop must continue execution without
  inventing an unrelated rewrite target
- inspection guard requirements must follow the operator's requested output
  shape. Listing/report-entry requests need concrete observed entries in the
  answer, but count/aggregate requests need the numeric aggregate and method or
  tool evidence. Applying entry-listing proof requirements to count prompts is
  a verifier overconstraint and can produce a false HTTP 500 after successful
  tool execution
  requiring the model to say a magic phrase.
- model identity is turn evidence, not a UI inference. Any channel that returns
  a completed turn ID must also return or expose the model that actually handled
  the inference. Soaks and RCA cannot diagnose latency, quality, or routing
  regressions if they have to guess the model from ambient configuration or a
  later dashboard state. The authoritative source is the live routing metadata
  attached during the inference span, with explicit fallback to configured
  override only when routing metadata is absent.
- model switches are operator-facing routing events. When a user-facing turn is
  handled by a different model than the previous completed turn in the same
  session, the pipeline must expose a structured switch notice rather than
  requiring the model to explain it. If current routing evidence shows lower
  expected fitness than the prior model, the notice must mark expected
  degradation; otherwise it should report only the switch. This is turn
  metadata/UI notification, not generated answer prose.
- Channel formatting must preserve raw operator-facing content until the
  adapter has completed delivery. Platform-specific rendering such as Telegram
  MarkdownV2 is a delivery encoding, not the canonical assistant answer. If a
  platform render path falls back to plain text, it must fall back to the raw
  model/tool-grounded answer rather than exposing escaped transport syntax.
- Verifier retry suppression after "substantive progress" is valid only when
  the remaining verifier finding is genuinely narrative-only. A multi-part task
  with uncovered requested subgoals is still execution-incomplete even if one
  tool call succeeded; the system must continue, retry, or fail with concrete
  blocking evidence instead of shipping a partial raw document synthesis.
- Fail-open filesystem security is an operator-owned choice, not an invalid
  configuration. The config mutation seam must allow
  `security.filesystem.deny_on_empty_allowlist=false`, but only after explicit
  confirmation on the save that introduces or preserves the unsafe state. The
  dashboard and API must use the same confirmation contract, and there must be
  no split path between legacy `security.deny_on_empty_allowlist` UI fields and
  the canonical nested filesystem setting.

This is not a Telegram-specific fix. It closes a systemic gap where an
optimization layer could outrank operator intent and runtime capability truth.

---

## Compliant Areas (No Gaps)

### Connector-Factory Pattern ✓
All 8 entry points use `pipeline.RunPipeline()`. No business logic in connectors. Architecture tests enforce:
- `TestArchitecture_RoutesDontImportAgent`
- `TestArchitecture_ConnectorFilesInvokeRunPipeline`
- `TestArchitecture_ConnectorsDoNotContainPolicyDecisions`
- `TestArchitecture_ConnectorFilesAreStructurallyThin` (line limits)

### Pipeline Stage Gating ✓
All 13 boolean flags and 4 enums are checked in `Run()`. No unconditional stages.

### Guard Chain ✓
26 guards in Full chain (was 25 — added `FinancialActionTruthGuard` in v1.0.4), 6 in Streaming chain. Cached uses Full. All registered in `DefaultGuardChain()`.

### Post-Turn Parity ✓
Standard and streaming paths both run memory ingest, embedding, observer dispatch, and nickname refinement through the pipeline. Enforced by `TestMandate_StreamingCallsFinalizeStream`.

### Injection Defense ✓
4 layers deployed. L1/L2 in pipeline stage 2 for all entry points. L4 in agent loop after every tool execution. Unicode normalization, homoglyph folding, zero-width stripping.

### Tool Execution ✓
Policy denials soft-fail with structured reason. Error dedup suppresses repeated failures. L4 output scan on every tool result. Sequential execution with loop detection.

### Off-Pipeline Surfaces ✓
3 documented exemptions (interview, session analysis, turn analysis). All use `llmSvc.Complete()` directly for analytics, not agent inference.

---

## Prioritized Fix Order

| Priority | Gap | Effort | Impact |
|----------|-----|--------|--------|
| ~~P0~~ | ~~Gap 4: Memory injection not guaranteed~~ | **CLOSED v1.0.1** | Two-stage injection + search_memories tool |
| ~~P1~~ | ~~Gap 1: SecurityClaim resolvers not wired~~ | **CLOSED v1.0.2** | Resolvers called at stage 8, claim stored on session + trace |
| ~~P1~~ | ~~Gap 5: Context budget missing tier system~~ | **CLOSED v1.0.4** | L0-L3 config-driven, EstimateTokens(), SoulMaxContextPct |
| ~~P2~~ | ~~Gap 3: HMAC boundaries passive~~ | **CLOSED v1.0.2** | Prompt now includes boundary instructions |
| ~~P2~~ | ~~Gap 6: Topic-aware compression missing~~ | **CLOSED v1.0.4** | StrategyTopicAware with Jaccard similarity grouping |
| ~~P3~~ | ~~Gap 2: API routes never set Claim~~ | **CLOSED v1.0.2** | Both API routes now construct ChannelClaimContext |
| ~~P3~~ | ~~Gap 7: Preset doc comments missing~~ | **CLOSED v1.0.4** | All 4 presets carry stage rationale doc comments |

**All 7 original gaps are CLOSED.** That does **not** mean the parity or
architecture program is complete. Open architectural/parity work still remains
in request shaping, MCP transport semantics, cache/replay semantics, and the
cross-cutting scheduler/plugin/channel families tracked in
`docs/parity-forensics/`.
