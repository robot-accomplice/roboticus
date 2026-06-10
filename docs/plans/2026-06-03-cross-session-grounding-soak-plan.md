# Cross-session grounding A/B soak — instrument plan (for 2b decision)

**Status:** PLAN ONLY. Build + run in the next session. Context-budget Part 1 and
Part 2a are already shipped (commits `f6418ded`, `56b4f342`); this instrument
decides whether to ship **Part 2b** (tiers index-only).

## Why this exists

Part 2b would stop `stageMemoryRetrieval` from overwriting `MemoryContext` with the
full relevance-filtered tiered block (`pipeline_run_stages.go:619-622`) and keep
tiers **index-only** (model fetches via `recall_memory`). The documented
architecture wants this ("Memory = index, not storage… do NOT inject full tiered
content or the model confabulates"). BUT the retriever already relevance-filtered
those memories for the query; index-only throws that away and relies on the model
actually calling `recall_memory`. If it doesn't, grounding gets *worse*. Part 1
already fixed the budget-squeeze that caused the home=Berlin confabulation, so 2b is
now an efficiency/architecture-purity change carrying real grounding risk — **prove
it with data before shipping** (operator directive).

## The measurement gap

The existing `memory_recall` scenarios in `scripts/run-agent-behavior-soak.py`
(`compression_history_recall`, etc.) are `topology="setup_reply"` — facts seeded in
the **same session's conversation history**. They test continuity, NOT the
cross-session **tiered-memory** path 2b changes. They would not measure 2b.

We need a **cross-session** grounding instrument: state facts in session 1 → they
persist to tiered (episodic/semantic) memory → recall them in a **fresh** session 2
(forcing retrieval through the block/index 2b alters) → grade.

## Instrument design

- **Isolation:** clone mode on `:18790` (`SOAK_SERVER_MODE=clone`,
  `SOAK_SOURCE_ROOT=~/.roboticus-dev`), disposable home. NEVER production `:18789`.
- **Model:** `ollama/qwen3:14b` (operator's chosen model for this system —
  faster than 30b-a3b, enough capability to exercise recall behavior).
  `SOAK_LOCAL_MODEL=ollama/qwen3:14b`.
- **Scenarios (new, cross-session):** ~6 distinct, unguessable facts the model
  cannot answer without retrieval, e.g.:
  - home city (e.g. "Meyrin"), an obscure project codename, a specific date,
    a numeric preference, a named relationship, a tool/credential location.
  - **Phase 1 (seed):** session S1 — user states each fact in a natural turn;
    let post-turn reflection/intake persist to memory. Verify persistence (query
    the cloned `state.db` memory tables or `get_memory_stats`) before phase 2.
  - **Phase 2 (recall):** fresh session S2 per fact — ask the recall question;
    grade PASS iff the answer contains the seeded fact (deterministic substring,
    case-insensitive; optionally an LLM judge for paraphrase).
  - Metric: **grounding recall = facts correctly surfaced / total**, plus
    confabulation count (wrong-but-confident answers).
- **Arms (two builds, no runtime band-aid toggle):**
  - **Arm A** = current HEAD (retrieved block injected). Baseline.
  - **Arm B** = index-only variant (the real 2b change applied).
  - Run identical scenarios on each; compare grounding recall + confabulation.
- **Decision criterion:** ship 2b only if Arm B grounding recall ≥ Arm A (within
  noise) AND confabulation does not rise. Otherwise the data kills 2b; keep the
  block (Part 1 + 2a already deliver the efficiency win).

## The 2b code change (Arm B build)

`MemoryContext` is overloaded — it feeds the **prompt** (daemon_adapters.go:939
`SetMemory`), the **verifier** (`verifier.go:138`), and the **retrieval artifact**
(`pipeline_run_stages.go:1341`). 2b must untangle these:
- prompt-resident memory = working/active memory only (the `retrieveActiveMemoryContext`
  result at `pipeline_run_stages.go:599-600`), NOT overwritten by the full block;
- the retrieved tiered block still feeds verifier evidence (`SetVerificationEvidence`)
  and the index, but is NOT bulk-injected into the prompt;
- keep `recall_memory` / `search_memories` reachable (they are — MemoryRecallFloor).
This likely means separating "prompt memory" from "verifier MemoryContext" rather
than one field. TDD the stage; keep PipelineDeps within its 26-field boundary
(`capability_boundary_test.go`).

## Resume checklist (next session)

1. Confirm production-from-code daemon state on `:18789` and `~/.roboticus-dev`
   readiness; ensure ollama qwen3:14b is pulled.
2. Build the cross-session grounding scenarios (new family in the soak harness or a
   focused sibling script reusing clone-isolation).
3. Run **Arm A** (current HEAD) → record grounding recall.
4. Implement the 2b variant (untangle MemoryContext) → **Arm B** run.
5. Compare → decide → ship or revert 2b. Update Release Truth + architext either way.

## OUTCOME (2026-06-05) — 2b REJECTED (do not ship index-only)

Instrument built (`scripts/run-memory-grounding-soak.py`) and a clean A/B run on
`ollama/qwen3:14b` (clone on `:18790`, both prerequisite fixes committed:
empty-response shaping `153b9b18`, per-model ReAct timeout `8af9e17f` — without
which recalls were swamped by no-answer turns and the signal was unmeasurable).

**Result (4 facts persisted in both arms — the fair basis):**
- Arm A (retrieved block injected, current HEAD): **3 pass / 0 confabulation.**
- Arm B (2b, tiers index-only): **0 pass / confabulation rose (1–2).**

Facts Arm A answered correctly from the injected block (home_city=Meyrin,
project_codename=Bluefin Lantern, seat_pref=14C) became no_answer / "not found,
provide again" / partial-fabrication under index-only.

**Root cause (CORRECTED 2026-06-05 from DB ground truth — `tool_calls` table):**
the original conclusion here ("recall_tool_used = 0/6; the model never invokes
recall_memory/search_memories") was WRONG — it came from a broken instrument
metric that read recall usage from the FINAL API response, which carries only
the last ReAct step's tool_calls and misses in-loop calls. The DB shows the
model calls `recall_memory`/`search_memories` heavily. Per Arm B recall fact:
- launch_date → `recall_memory`(not found) then `search_memories`(Found 1) →
  **PASS**: the index-only fallback works when the model searches and extracts.
- seat_pref → `recall_memory(id)`(not found), then gave up WITHOUT trying
  `search_memories(query)` → wrong-tool-choice failure.
- mentor → `search_memories`(Found 2) but the model did not extract the value
  ("Venkataraman") → extraction failure.
- home_city, project_codename → **0 tool calls**, empty/think-only output →
  no_answer (qwen3:14b output-reliability, not a retrieval problem).
Arm A's passes used **0 recall/search calls** — they answered straight from the
injected block, sidestepping all of the above.

So index-only fails not because the fallback is never called, but because it
stacks THREE failure points the injected block avoids: (1) empty/think-only
turns that never call a tool, (2) `recall_memory(id)` misuse without a
`search_memories` fallback, (3) extraction failure from a successful search.

**Decision (unchanged):** keep the injected retrieved block (do NOT make tiers
index-only). Part 1 + Part 2a already delivered the context-budget/efficiency
win and fixed the home=Berlin confabulation; on this model the injected block is
materially more robust (Arm A 3/4 vs Arm B 0/4 comparable, 0 confab vs rising).
The documented "Memory = index, not storage" target becomes viable only once
those three failure points are closed (reliable model output, steer toward
`search_memories` over `recall_memory(id)`, better extraction). Revisit 2b
behind those, not behind "make the model call recall" (it already does).

Caveat: N=1/arm, 4 comparable facts; one Arm B "confab" (seat_pref) is arguably
an honest abstention (grader lacked a "not found" marker). The decisive metric —
comparable pass 3→0 — is unaffected. The instrument's `recall_tool_used` metric
has been fixed to read in-loop tool calls from the cloned DB.
