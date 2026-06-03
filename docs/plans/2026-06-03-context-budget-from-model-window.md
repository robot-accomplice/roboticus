# Context budget from model window (root-cause fix)

## Root cause (confirmed: code + live runtime)

`internal/agent/context.go:effectiveBudget()` returns a **fixed `ContextBudgetConfig` tier**
(default `BudgetTier=1` → **L1 = 8000**), independent of the model. The sane
`ContextConfig.MaxTokens = 128000` exists but is **shadowed** — the daemon always
sets `BudgetConfig`, so the tier wins.

Result: every turn budgets **8000 input tokens regardless of model**. On a 128k-window
model (`gpt-4o-mini`, deepseek) we use ~6% of capacity. The always-resident trio —
system prompt (~2.6k) + memory (~3.1k) + tool defs (~2.9k) = **~8.6k** — alone exceeds
8000 → `remaining` negative **every turn** (`context.go:749` warning, live `budget=-587…-1157`)
→ conversation history / evidence / grounding starved. This is the production-issue-#1
"context budget exhausted 32×/session" and the downstream grounding losses (home=Berlin).

A prior attempt added a memory **index** and a tool **catalog** *alongside* the bulk
memory and full tool schemas — additive, so resident size went **up**, not down.

## Fix — two parts, both architectural (not number-tuning)

Bumping `8000→128000` is forbidden band-aiding: memory caps at `budget/4`, so it would
just let bulk memory bloat to 32k — moving the problem. The systemic fix:

### Part 1 — Budget tracks the model's real usable window (per turn)

- New `internal/llm/context_window.go`: `ContextWindowForModel(model string) int` —
  family-prefix registry (gpt-4o*/gpt-4*→128000, deepseek*→65536 conservative,
  claude*→200000, llama*→131072, qwen*→32768, phi*→16384, gemma*→8192, …) with a
  conservative default (32768) when unknown. Under-estimate over over-estimate.
- `llm.Service.Primary()` (exists) gives the configured primary model. The
  executorAdapter resolves its window and sets it on the `ContextBuilder`.
- `ContextConfig` gains `ModelContextWindow int` + `InputBudgetFraction` (default 0.75,
  reserving output headroom). `effectiveBudget()` returns
  `clamp(ModelContextWindow × fraction, tierFloor=L1, ...)` when the window is known,
  else falls back to the existing tier/MaxTokens path (backward-compatible; small/local
  models keep an appropriate small budget via their own window or the floor).

Kills the 8k-on-128k starvation. Primary-model basis is safe (router escalates upward;
the existing soft-trim/compaction is the backstop on a down-shift — per-call exact-window
refinement is a noted follow-up).

### Part 2 — Efficient use of whatever the window is (resident stays thin)

A large window is headroom for *relevant* evidence fetched on demand — not a license to
bulk-fill. Resident overhead must not scale with the budget:

- Memory resident = **index** (lightweight recall list); full memories via `recall_memory`
  on demand. Bulk `[Memory Context]` injection is **removed or hard-capped to a small
  fixed ceiling** (not `budget/4`). **Gate:** confirm `recall_memory` returns full content
  before removing bulk, so grounding can't regress.
- Tool surface = small native floor + **catalog**; full schemas via `request_tools` on
  demand (mechanism exists; ensure resident floor stays small).

## Verification

- Unit/TDD: `ContextWindowForModel` table; `effectiveBudget` window-derivation + clamp +
  fallback.
- **Live (running from-code daemon on production):** re-probe the flight/weather turn;
  the `context budget exhausted` warning must disappear and grounding improve.
- Full release-gate sweep before ceremony.

## Sequencing

Part 1 first (fixes the starvation), verified live, then Part 2 (efficiency). Both this
session — Part 2 is **not** deferred.
