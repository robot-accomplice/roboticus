# Roboticus â Architectural Principles

This document defines the non-negotiable architectural principles for the
Roboticus codebase. Every contributor â human or AI â must follow these
principles. Deviations are bugs and must be corrected before merge.

The shared product and architecture vocabulary lives in
[`docs/ubiquitous-language.md`](docs/ubiquitous-language.md). New docs, logs,
CLI help, UI labels, and comments should use those terms unless a legacy API or
symbol name is being preserved for compatibility.

## 0. No canned user- or operator-facing prose

Roboticus **must not** append, substitute, or inject fixed template text into
agent answers, guard-chain output, tool surfaces shown to operators, or HTTP/API
bodies **unless** there is literally no alternative (for example, a response
shape mandated verbatim by an external protocol).

Explanations **must** be grounded in model-generated content, tool results,
structured errors, logs, or telemetryânot boilerplate blocks appended after
inference. This is permanent product policy; see also `AGENTS.md` /
`CLAUDE.md` (**Product rules**).

---

## 1. Connector-Factory Pattern

The system is divided into **connectors** and **factories**.

### Factories (business logic)

A factory is a self-contained unit that transforms input into output through
a deterministic pipeline. The factory has **no knowledge** of where its input
came from or where its output will go.

The primary factory is the **Unified Pipeline** (`internal/pipeline/pipeline.go`).
It owns the entire request lifecycle. The numbered stage list in
`internal/pipeline/pipeline_run.go` is the authoritative order; this is a summary:

```
Input â Injection Defense â Session Resolution â Message Storage â
Turn Creation â Decomposition Gate â Delegation Execution â
Shortcut Dispatch â Cache Check â Inference (Standard or Streaming) â
Guard Chain â Post-Turn Ingest â Nickname Refinement â Output
```

**Every stage** is controlled by `pipeline.Config` flags. No stage is
implemented outside the pipeline. No stage is duplicated.

### Connectors (I/O adapters)

A connector translates between an external protocol and the factory interface.
Connectors do exactly three things:

1. **Parse** â Extract `Content`, channel context, and authentication metadata
   from the channel-specific request format.
2. **Call** â Invoke `pipeline.RunPipeline()` with a `pipeline.Config` preset and a
   `ChannelContext` struct.
3. **Format** â Transform the `pipeline.Outcome` into the channel-specific
   response format (JSON, SSE stream, Telegram message, etc.).

Connectors contain **zero business logic**. If you find yourself writing an
`if` statement in a connector that isn't about parsing or formatting, the
logic belongs in the factory.

Streaming delivery is still a connector. A streaming connector may emit
transport lifecycle events such as `stream_start`, `stream_end`, or typed
`error`, but it must not expose model-generated assistant text to the user until
the central stream finalization path has accepted that text through the same
guard, storage, diagnostics, and post-turn obligations as the non-streaming
path. Liveness is not permission to leak unverified prompt scaffolding, hidden
history, or system text.

The same rule applies to non-streamed answers. Final user-visible content must
not contain reflection/finalization labels, synthetic assistant-content
wrappers, internal prompt-boundary wording, retry instructions, or raw tool-call
protocol text. Tool success is not a reason to downgrade those leaks to
cosmetic defects; the central pipeline must retry, project from typed evidence,
or return a framework-originated terminal failure.

### API vs dashboard webchannels

`/api/**` routes are externally addressable control and data surfaces. Even
when they are served from the same daemon as the dashboard, they must be treated
as independently permission-controlled interfaces for remote management,
automation, debugging, bootstrap, and integration clients.

Dashboard webchannels are not API aliases. They are dashboard-internal delivery
channels for state snapshots and UI event streams. The dashboard may consume
shared producers through websocket/webchannel topics, but it must not drive its
normal interface state by direct API polling or by reconstructing state from
API route-specific payloads. If the dashboard and an API route expose the same
domain truth, both must call the same producer/composition seam; neither surface
owns separate business logic.

### Local first-party surfaces

The CLI and TUI are local first-party process surfaces. They are allowed, and
expected, to call shared application services, local repositories, and the
unified pipeline directly. They MUST NOT route normal product behavior through
Roboticus `/api/**` loopback calls or through browser-only webchannel seams.

This is not an exemption from the connector-factory rule. It is the shortest
approved path to the same factory. Local surfaces still must not duplicate
business logic, fork session/message semantics, select models outside the
pipeline, or implement connector-specific behavior that should be inherited by
all entry points.

Browser dashboard code is different: it cannot import local Go internals, so it
uses dashboard websocket/webchannel topics and confirmed control commands backed
by the same shared services. External clients use `/api/**`.

### Evidence chain for all agent-involved activity

Every activity that involves the agent, directly or indirectly, must preserve
structured diagnostic evidence from initiation to terminal outcome. This
includes, but is not limited to, user-initiated turns, cron/scheduler-initiated
work, agent-initiated proactive work, autonomous candidate evaluation,
recovery/follow-up work, media ingress/egress, tool work, model/tool-assisted
maintenance work, delivery/notification work, and any future runtime activity
that enters the agent pipeline, calls a model or tool on the agent's behalf, or
causes the agent to act.

For connector or first-party surface activity, the evidence chain starts when
the surface accepts input and ends when the response is delivered back out
through that surface. For scheduler, agency, maintenance, or background
activity, the chain starts at the durable trigger/candidate decision and ends at
completion, failure, deferral, notification, dead-letter state, or other durable
terminal state. This is part of the connector-factory contract: connectors may
translate transport shape, but they must not create evidence gaps around the
pipeline.

At minimum, the central runtime must be able to reconstruct:

- ingress surface, channel, session, turn, and normalized input identity
- initiator type, trigger identity, schedule/candidate/audit identity, and
  durable run identity when the activity is not directly user-initiated
- selected pipeline path, model route, tool surface, required action/proof
  obligations, and policy decisions
- tool, media, memory, guard, verifier, retry, fallback, and blocker outcomes
- egress surface, delivery state, terminal failure state, and user-visible
  response or framework-originated error

Structured fields are required when the facts are knowable. A free-form log line
or user-visible error string is not a substitute for diagnostic fields. New
connectors, UI surfaces, CLI/TUI commands, media paths, scheduler paths, guards,
verifiers, retries, and fallback paths are incomplete until their evidence chain
is visible through logs/traces/RCA surfaces and covered by tests where practical.

Model-visible tool observations are evidence, not raw debug dumps. The runtime
must preserve source facts the model needs to answer, while redacting hidden
tooling implementation artifacts such as temporary browser-console file paths or
internal sidecar scratch paths before those observations enter model context.
Raw or redaction-aware evidence must remain available to diagnostics so RCA can
explain what was removed without training the model to mention internal runtime
scaffolding to the user.

### Authority-bearing configuration

Agency and autonomy settings are **authority-bearing configuration**, not
ordinary preferences. Raising agency, raising autonomy, enabling autonomous
evaluation, expanding allowed scopes/action classes, increasing concurrent
autonomous work, shortening cadence, or reducing notification visibility can
materially change what the runtime is allowed to do without further prompting.

Externally addressable API routes MUST NOT be the normal mutation path for
authority-bearing configuration. Local CLI commands and dashboard
websocket/control-channel flows may request such changes only through the
central config/policy service, with explicit operator confirmation, audit
evidence, and operator-visible explanation. A generic config save endpoint,
route-specific helper, dashboard-only state mutation, or connector-local
shortcut MUST NOT silently raise agency or autonomy.

### How to verify compliance

Ask: "If I deleted this connector and wrote a new one for a hypothetical
channel, would the new channel get all the same behavior?" If the answer is
no, business logic has leaked into the connector.

### Off-pipeline exemptions

The approved off-pipeline API flows are:

**Configuration interview** â `/api/interview`:

- `/api/interview/start`
- `/api/interview/turn`
- `/api/interview/finish`

These routes implement a bounded configuration interview workflow rather than
agent inference. They may maintain local interview state and call
`llm.Service.Complete()` directly to generate the interview's conversational
prompts (each with a deterministic non-LLM fallback), but they must not become a
second agent runtime. The interview's LLM use is conversational config-gathering,
NOT an agent turn â it has no tools, memory, or delegation, and must never gain
them. If the interview flow ever needs tool execution, memory retrieval, or
delegation, that behavior must move behind `pipeline.RunPipeline()`.

**Diagnostic analysis** â post-hoc observability surfaces that call
`llm.Service.Complete()` directly for remediation analysis of historical
turns/sessions. These are NOT agent-turn behavior â they analyze completed data,
not execute turns. They still honor pipeline-aligned heuristics via
`pipeline.ContextAnalyzer` and always produce a heuristic result even with no
model available (the direct LLM call only upgrades it to prose):

- `AnalyzeSession` (`routes/sessions.go`; the LLM call is in
  `routes/sessions_analyze.go`) â LLM-enhanced session analysis
- `AnalyzeTurn` (`routes/turn_detail.go`) â LLM-enhanced turn analysis (REST)
- `pipeline.AnalyzeRecordedTurn` (`pipeline/turn_analysis.go`) â the shared
  turn-analysis core that owns the off-pipeline `llm.Complete` prose upgrade. It
  is reached via `turnanalysis.Analyze` (`turnanalysis/analyze.go`), which reads the
  recorded turn from the DB, builds the `pipeline.TurnData`, and delegates â the
  persistence layer performs no inference. Both the REST route above and the
  WebSocket `turn.analyze` control (`handleTurnAnalyzeControl` in
  `api/ws_control_cron_sessions.go`) reach it through `turnanalysis.Analyze`.

**Cosmetic decoration** â non-API, daemon-side direct LLM callers that produce
display-only text with no behavioral effect:

- `nicknameAdapter.Refine` (`daemon/daemon_adapters_recording.go`) â generates a short
  session title from the first user message. It is registered as a
  `pipeline.NicknameRefiner`, but its LLM call bypasses the guarded inference
  path, so it is listed here as an approved exemption.
- `Pipeline.summarizeWorkOutputTask` (`pipeline/task_board_capture.go`) â writes
  the task board card's `{understood,done,product,location}` summary for a
  work-output task that is already recorded. It runs on the background worker,
  off the response path, and fails soft to `""` so the card falls back to the
  raw title/description.

**Memory maintenance & retrieval** â consolidation and retrieval-quality stages
over already-recorded data, off the behavioral guard chain:

- `ServiceDistiller.Distill` (`agent/memory/distiller.go`) â distills a group of
  related episodic memories into a single semantic fact. Maintenance over
  captured history, not an agent turn.
- `LLMReranker.Rerank` (`agent/memory/llm_reranker.go`) â an optional,
  config-gated stage that reranks already-retrieved evidence candidates by
  relevance. It refines what context the agent sees but emits no agent output.
- `Retriever.expandQuery` (`agent/memory/query_expansion.go`): memory search bake-off
  candidate C7, selected only by `RetrievalConfig.Search`. It rewrites the question into search
  terms for the keyword leg and emits no agent output.

**Mechanic adjudication** â background classifiers that call the LLM outside the
guarded inference path. The per-turn grounding judge that used to head this list
was deleted: it cost one model round trip per turn and, over 337 recorded
consultations, changed the outcome twice.

- `mechanicWorkspaceJudge.ClassifyFile` (`daemon/mechanic_workspace_judge.go`) â
  a bounded, propose-only file classifier for the mechanic workspace domain's
  AMBIGUOUS classes (abandoned test fixtures, orphaned vault notes). It uses a
  narrow LLM seam (one call, strict-JSON verdict, bounded
  timeout) over a small file evidence snippet, never feeds agent output, and can
  only ADD a propose-only candidate â the move to quarantine still requires the
  operator's confirm through the mechanic shell. It fails safe to a working-file
  verdict on any error/timeout, so a file is never proposed on a failed judgment.
- `mechanicScratchpadDistiller.DistillScratchpad`
  (`daemon/mechanic_scratchpad_distiller.go`) â a bounded, propose-only
  maintenance classifier of the same class. Its verdict only selects which
  durable store a finding goes to; deterministic code does the routing.
- `configAnswerer.Answer`, `configGradeJudge.Grade` and
  `configGradeJudge.checkContradiction` (`daemon/selfknowledge_grader.go`) â a
  read-only self-knowledge probe and its strict-JSON graders. They execute no
  tools, and their verdicts are reported, never applied.

**Operator CLI probe** â a command the operator runs by hand, outside the
daemon:

- `verifyProviderAccess` (`cmd/updatecmd/keystore_verify.go`) â sends one fixed
  4-token prompt to check that a keystore entry can reach its provider. It has
  no tools, memory or delegation, and its only output is pass or fail.

The one direct `llm.Complete` caller that is NOT an exemption is the agent
executor itself (`agent/loop_think.go`, `agent/loop_reflect.go`) â that IS the guarded inference path the
pipeline drives, so it carries no marker.

Every direct off-pipeline `llm.Complete` caller above carries an
`APPROVED OFF-PIPELINE LLM CALLER` marker comment at its call site, greppable as
the registry's source-side counterpart. None of these surfaces may evolve into
agent-turn execution paths. If any ever needs tool execution, memory retrieval,
or delegation, that behavior must move behind `pipeline.RunPipeline()`.

**Background callers yield to the user's turn on a local model.** A local model
serves one request at a time, so a background call on it delays the turn. Every
background caller tags its context with `core.WithLLMCaller` and a name other
than `core.LLMCallerPipeline`. The llm service (`turnPriority`,
`internal/llm/service_turn_priority.go`) refuses such a call on a local route
while a turn call runs, and cancels it in flight when a turn call starts. A
background caller must expect `llm.ErrYieldedToTurn` and must not retry it in a
loop. Remote routes are not gated.

---

## 2. DRY at the Architectural Level

Code duplication within a function is a style issue. Code duplication across
system boundaries is an **architectural defect**.

Rules:

- If the same logic appears in two or more connectors, it **must** be moved
  into the factory.
- If a pipeline stage is conditional, gate it with a `pipeline.Config` flag â
  do not implement it in some connectors and skip it in others.
- If a new feature only works on some channels, that is a bug â not a feature.
  The pipeline must handle it uniformly; the connector just decides whether
  to enable it via config.

---

## 3. Concurrency: Or-Done Pattern

All goroutines must respect context cancellation via the **or-done pattern**.

- Every long-running goroutine takes `ctx context.Context` or a `done <-chan struct{}`.
- Channel reads are wrapped with `core.OrDone(done, ch)` to prevent leaks.
- The daemon creates a root context cancelled on SIGTERM; all subsystem
  goroutines derive from this context.
- Graceful shutdown proceeds in reverse startup order.

```go
// Correct: goroutine exits when done closes
for msg := range core.OrDone(ctx.Done(), inboundCh) {
    process(msg)
}

// Wrong: blocks forever if inboundCh never closes
for msg := range inboundCh {
    process(msg)
}
```

---

## 4. Loose Coupling

### Between packages

Packages communicate through interfaces and data structs, never concrete
implementations. A package should be replaceable without modifying its
dependents.

### Between pipeline stages

Each pipeline stage receives its input from the previous stage's output and
the shared per-run `pipelineContext` (`internal/pipeline/pipeline_context.go`). Stages do not call each other directly and do
not share mutable state except through the context.

### Between channels and sessions

Sessions are scoped by `(agent_id, scope)`. A session belongs to exactly one
channel scope. **Cross-channel session continuity requires explicit user
consent** â the user must authorize session sharing from the originating
channel before it can be accessed from another. This is a security control,
not a convenience feature, and must never be bypassed or made implicit.

---

## 5. Dependency DAG

Primary import flow (see **Supplementary: Go package import graph** in `docs/architecture-rules-diagrams.md` (appendix) â that graph is not a C4 diagram; C4 Code views in the appendix use a UML-style class sketch where noted):

```
cmd/ ââ> daemon/ ââ> api/ ââ> pipeline/ ââ> agent/ ââ> llm/ ââ> core/
                       â                       â
                       â                       âââ> db/ ââ> core/ , evidence snapshots
                       â                       â
                       â                       âââ> session/ ââ> llm/ , db/ , core/
                       â
                       âââ> channel/ ââ> db/ , core/
                       â
                       âââ> schedule/ ââ> db/
                       â
                       âââ> mcp/ ââ> core/
                       â
                       âââ> plugin/ ââ> core/
                       â
                       âââ> browser/ ââ> httpx/ , netguard/   (no core/ import)

daemon/ ââ> agent/ , channel/ , schedule/ , session/ , mcp/   (composition root wires subsystems)
```

_Note: `pipeline/` imports `agent/`, `session/`, `db/`, `llm/` and `core/`; it does not import `schedule/`, `mcp/`, `plugin/` or `channel/`. `llm/ ââ> db/` exists today and is listed as a known violation in `internal/archfitness/importgraph_test.go` (KOP-453)._

_Note: `internal/wallet/` holds the on-chain helpers. The daemon (`daemon/wallet_poller.go`, `daemon/x402_activation.go`) and the api websocket config control (`api/ws_control_config.go`) import it. HTTP `/api/wallet/*` routes read wallet-related fields via `db/`._

**Rule: No circular imports.** `core` imports only leaf utility packages
(`osutil`, `proc`, `redact`, `security`, `textutil`, `events`). `db`
depends only on `core` and low-level packages such as
`hostresources`/`modelstate`/`vecmath`; it must not import behavior layers such as
`agent`, `agency`, `pipeline`, `api`, or `llm`. Everything else forms a DAG.

---

## 6. Error Handling

- All errors use `core.GobError` with a category sentinel (`core.ErrDatabase`,
  `core.ErrLLM`, etc.) for programmatic matching via `errors.Is()`.
- Wrap errors with context: `core.WrapError(core.ErrDatabase, "failed to ...", err)`.
- Never swallow errors silently. Log at minimum warn level if an error is
  intentionally not propagated.
- Return errors rather than panicking. Reserve panic for truly unrecoverable
  programmer errors (e.g., nil interface assertion in init).

---

## 7. Feature Parity Across Channels

Every channel must have access to the same capabilities. The `pipeline.Config`
presets control which stages are active, but the **default** should be full
feature parity. Disabling a stage for a channel requires a documented
rationale in the preset constructor's doc comment.

---

## 8. No Symptom Fixes

When a feature works on one channel but fails on another:

1. **Trace the working path** end-to-end.
2. **Trace the broken path** end-to-end.
3. **The divergence is the bug.** Fix the divergence.

Never strip capabilities from the working path to "fix" the broken one.
Never copy-paste the working path's logic into the broken handler.
