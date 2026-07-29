# AGENTS.md — Roboticus

This file is a **stable entry path** for tools that expect `AGENTS.md` at the repository root.

**Canonical developer guide:** [docs/contributing.md](docs/contributing.md) — build/test commands, operating principles, product rules, architecture summary, lessons learned, key paths, and mandatory release checklist plus links to the release procedure and ceremony.

**Documentation index:** [docs/README.md](docs/README.md)

**Architecture:** [ARCHITECTURE.md](ARCHITECTURE.md) · [architecture_rules.md](architecture_rules.md) · [docs/architecture-rules-diagrams.md](docs/architecture-rules-diagrams.md)

<!-- SHARED-BODY: identical in AGENTS.md and CLAUDE.md; gated by TestAgentInstructionFiles_ShareOneBody -->

## Mission Statement

Roboticus engineering work must make the system simpler, more coherent, and more reliable by default: start with architecture, document the intended boundary or behavior, drive meaningful changes with tests, centralize execution paths, keep domain logic out of connectors and UI surfaces, and apply clean-code, clean-architecture, domain-driven-design, and test-driven-development principles as the normal way of working rather than optional review passes.

Behavioral guidelines to reduce common LLM coding mistakes. Merge with project-specific instructions as needed.

**Tradeoff:** These guidelines bias toward caution over speed. For trivial tasks, use judgment.

## 1. Think Before Coding

**Don't assume. Don't hide confusion. Surface tradeoffs.**

Before implementing:
- State your assumptions explicitly. If uncertain, ask.
- If multiple interpretations exist, present them - don't pick silently.
- If a simpler approach exists, say so. Push back when warranted.
- If something is unclear, stop. Name what's confusing. Ask.

## 2. Simplicity First

**Minimum code that solves the problem. Nothing speculative.**

- No features beyond what was asked.
- No abstractions for single-use code.
- No "flexibility" or "configurability" that wasn't requested.
- No error handling for impossible scenarios.
- If you write 200 lines and it could be 50, rewrite it.

Ask yourself: "Would a senior engineer say this is overcomplicated?" If yes, simplify.

## 3. Surgical Changes

**Touch only what you must. Clean up only your own mess.**

When editing existing code:
- Don't "improve" adjacent code, comments, or formatting.
- Don't refactor things that aren't broken.
- Match existing style, even if you'd do it differently.
- If you notice unrelated dead code, mention it - don't delete it.

When your changes create orphans:
- Remove imports/variables/functions that YOUR changes made unused.
- Don't remove pre-existing dead code unless asked.

The test: Every changed line should trace directly to the user's request.

## 4. Goal-Driven Execution

**Define success criteria. Loop until verified.**

Transform tasks into verifiable goals:
- "Add validation" → "Write tests for invalid inputs, then make them pass"
- "Fix the bug" → "Write a test that reproduces it, then make it pass"
- "Refactor X" → "Ensure tests pass before and after"

For multi-step tasks, state a brief plan:
```
1. [Step] → verify: [check]
2. [Step] → verify: [check]
3. [Step] → verify: [check]
```

Strong success criteria let you loop independently. Weak criteria ("make it work") require constant clarification.

## Rule 5 — Use the model only for judgment calls
Use me for: classification, drafting, summarization, extraction.
Do NOT use me for: routing, retries, deterministic transforms.
If code can answer, code answers.

## Rule 6 — Token spend is surfaced, never silent
No fixed per-session cap. One test suite, soak, or full sweep exceeds any small
number, and a hard cap contradicts driving agreed work to completion.
What binds instead:
- Compact maximally every turn. Never pad, never restate settled context.
- Bound retry loops. Batch repeated work rather than re-running it.
- Flag unusually expensive work (wide fan-outs, repeat soaks) BEFORE incurring
  it, not after.
- When context degrades or the session has drifted well past a clean
  checkpoint, say so and hand off at a green state. Never silently push on.
Never cite session length or cost as grounds to narrow agreed scope.

## Rule 7 — Surface conflicts, don't average them
If two patterns contradict, pick one (more recent / more tested).
Explain why. Flag the other for cleanup.
Don't blend conflicting patterns.

## Rule 8 — Read before you write
Before adding code, read exports, immediate callers, shared utilities.
"Looks orthogonal" is dangerous. If unsure why code is structured a way, ask.

## Rule 9 — Tests verify intent, not just behavior
Tests must encode WHY behavior matters, not just WHAT it does.
A test that can't fail when business logic changes is wrong.

## Rule 10 — Checkpoint after every significant step
Summarize what was done, what's verified, what's left.
Don't continue from a state you can't describe back.
If you lose track, stop and restate.

## Rule 11 — Match the codebase's conventions, even if you disagree
Conformance > taste inside the codebase.
If you genuinely think a convention is harmful, surface it. Don't fork silently.

## Rule 12 — Fail loud
"Completed" is wrong if anything was skipped silently.
"Tests pass" is wrong if any were skipped.
Default to surfacing uncertainty, not hiding it.

---

**These guidelines are working if:** fewer unnecessary changes in diffs, fewer rewrites due to overcomplication, and clarifying questions come before implementation rather than after mistakes.

## Architext Architecture Documentation

This project uses `docs/architext/data/**/*.json` as the machine-readable
architecture and release source of truth.

Derive what you record in those JSON files from the **source code only**.
Existing architecture documentation — prose READMEs, design docs, diagrams,
comments, and even prior Architext claims — may be stale, aspirational, or
wrong; do not treat any of it as authoritative for what the system actually is.
Read the code to determine real responsibilities, flows, data movement,
dependencies, and trust boundaries. Treat existing documents as unverified
hints at most, verify every claim against the code, and when code and a
document disagree, the code wins. (This governs the architecture you record;
this contract and the schema still govern how you record it.)

`docs/architext/data/manifest.json` records the Architext data schema version.
That version tracks the JSON data contract, not the installed CLI/package
version. Additive schema changes may ship in minor releases; breaking schema
changes require a major semver release and an Architext-managed migration path.

When changing architecture, data flow, persistence, external integrations, trust
boundaries, deployment topology, observability paths, or major module
responsibilities, update the relevant Architext JSON files before completing the
task.

When release scope, blockers, milestones, posture, evidence, or target dates
change, update Release Truth data under `docs/architext/data/releases/`.
Release Truth is the reviewed release source of truth: completed work,
deferrals, reprioritization, blockers, dependencies, and next actions belong in
the release detail file, with `releases/index.json` refreshed from those facts.
Keep Release Path labels concise and put long context in the selected release
item's detail data.

When `architext doctor` recovers a damaged or incomplete data file it backs up
the original under a timestamped `.bak` name and records the recovery in
`docs/architext/data/repair-advice.json`. Reconciling recovered content is the
maintaining agent's responsibility: replace every backfilled placeholder with
real facts from the backup, the source code, and git history; run `architext
validate`; then delete the backup file and remove the resolved advice entry.
Do not treat recovered placeholders as reviewed facts.

When planning a future release, use `docs/architext/data/roadmap.json` as the
roadmap source and Release Planning as the approval boundary. Selected roadmap
items keep `source: "roadmap"`; manually entered scope uses `source:
"ad-hoc"` and should be promoted into `roadmap.json` when the plan is approved.
Do not represent unreviewed planning proposals as current Release Truth facts.

When project rules change, update `docs/architext/data/rules.json`.
Categories are maintainer-defined classifications such as Architecture,
Development, Design, Release, or any project-specific grouping. Respect
`protection.edit` and `protection.delete`; protected rules are not casual
cleanup targets. Rank rules by `criticality` and `order`, not alphabetical
order or creation time.

Element notes are human annotations on an architecture element (node, flow,
decision, risk, view, or data class), persisted in the optional
`docs/architext/data/notes.json` and registered as `manifest.files.notes`.
Each note records `target: { kind, id }`, a `category`
(`note` | `mitigation` | `caveat` | `todo`), a `body`, and timestamps; the
note's `target.id` must reference an existing element (validation enforces
this). Notes capture maintainer judgement — for example, that a high-risk
area is intentionally mitigated by the documented system — so treat them as
user-owned: preserve and update them, but do not fabricate notes or delete a
human's note as cleanup. They are edited in the viewer (the detail panel's
Notes section) and never replace validation or recorded architecture facts.

When ordered work or use-case paths deserve a dedicated Flows projection, add a
`workflow` view in `docs/architext/data/views.json`. Workflow views should reuse
existing nodes and ordered flows; do not duplicate flow facts or invent
workflow-specific routing rules.

Keep flow diagrams free of orphaned elements. Every rendered node, edge, marker,
and label must be traceable to the selected flow, a selected supporting
relationship, or an explicit context relationship shown in the projection.
Remove disconnected context, connect it with a labeled relationship, or split it
into a separate view; do not leave loose boxes, endpoints, markers, or labels
for the reader to interpret. Prefer semantic iconography over UML/code diagrams
or broad flowchart shape palettes for flow enrichment. Mark decision, start,
stop, async, persistence, artifact, return, and process semantics with
`step.kind` when the flow needs them. For decision branches, set `step.outcome`
to the concrete branch/result label that should be readable on the path. A
decision branch should have at least two outgoing outcome steps from the
decision node, and those branch lines should share the decision step number. Do
not add UML/code diagrams for now.
For sequence diagrams, create explicit return paths
for request/response, command/result, event/acknowledgement, and failure-return
interactions when the flow requires them. Mark return steps with `kind:
"return"` and `returnOf` when they answer a specific outbound step. Use
`sequenceFrames` for loops, retries, optional branches, and transaction or
consistency blocks so outbound and return messages are visibly grouped instead
of implied.

For source extraction work, produce a reviewable draft of proposed JSON changes
with source paths and confidence notes before editing data files. Never replace
validation with extracted claims.

For C4 views, keep Context, Container, and Component diagrams at their proper
abstraction level. Prefer splitting dense views over forcing tangled routing,
keep relationship labels visible, and treat duplicate node membership in one
C4 view as a documentation defect to repair in `docs/architext/data/views.json`.
Use explicit `scopeNodeId` metadata to make C4 drilldown navigable: a Context
node that represents the system should have a scoped Container view, a
decomposable Container node should have a scoped Component view, and a
decomposable Component node should have a scoped Code view when code-level
documentation exists. If a node is external or intentionally outside the
project boundary, leave it without a child view so the viewer can explain that
drilldown is unavailable.

Run the Architext validator after edits:

```sh
architext validate [path]
```

Use the local viewer for review:

```sh
architext serve [path]
```

The optional path defaults to the current directory. Target repositories should
not vendor or edit Architext viewer, schema, tool, package, or Vite files.
Those are owned by the globally installed `architext` package. Edit project
architecture, roadmap, and release data under `docs/architext/data/**/*.json`;
use `architext sync [path]` to install or migrate lifecycle metadata and
instructions.

Use `architext doctor [path]` to inspect installation health, including C4
document quality issues, and `architext doctor [path] --yes` to apply
deterministic repairs. `architext sync [path]` runs the same doctor diagnostics
before converging lifecycle state. Use `architext prompt [path]` to print the
current agent build-out or maintenance instructions.
Do not claim the architecture documentation is current if validation fails or
was skipped.

## Architext Project Rules

Project rules are maintained in `docs/architext/data/rules.json`.
Read that file before changing code, update it when project rules change, and run `architext validate [path]` after Architext data edits.
Do not duplicate long-lived project rules across model-specific instruction files.
