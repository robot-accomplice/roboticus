# claude.ai/design brief — Roboticus "Models" page

## What I'm asking you to design
A new **Models** page for the Roboticus dashboard. The mission is to **migrate ALL
model-management UI into one dedicated page** — today it's scattered across the
**Settings** page and the **Prompt Performance** page, and that needs to become a
single, well-organized home for everything about models.

Attached are first-draft mockup screenshots (already in our visual language). Treat
them as a **starting point to react to and improve**, not a constraint. I want your
design refinement **and** your own insights — better information architecture,
groupings, interactions, hero framing, progressive disclosure, first-run/empty
states, responsive/mobile behavior, anything you'd do differently.

## Product context (so the design is grounded)
Roboticus is a **local-first, single-binary autonomous AI agent runtime** (self-hosted;
this is its admin dashboard). Its defining trait: it runs language models on a
**bundled llama.cpp sidecar** — you can uninstall Ollama and still run locally — and
a routing layer picks among local + cloud models by **measured quality**. It is
**AI-forward, not crypto-forward** (paid model routes exist but are a minor feature,
never the identity). Tone: precise, technical, confident; no hype.

## The page's jobs (5 sections — reorganize if you have a better structure)
1. **Local runtime (hero).** The bundled chat-host + embedder sidecars: status/bound,
   active local model, "runs without Ollama" state. **Hardware-aware recommendation**
   (your RAM → suggested model from a RAM-tiered catalog) with one-click enable/download,
   plus a **"help me choose" concierge**. This is the flagship of the page.
2. **Routing chain.** Primary + ordered fallbacks (reorderable), per-model role
   eligibility, routing mode (metascore). Decomposed out of Settings.
3. **Comparison & recommendations.** A **measured** scorecard: per-intent quality
   grades across 7 intent classes, a quality bar, "recommended per use case", and a
   "run exercise" action that re-measures models through the real pipeline. Important:
   **measured-only** — uncalibrated guessed priors were purged, so unmeasured models
   show no grade until exercised (design a good empty/"not measured yet" state).
4. **Providers & health.** Local + cloud providers, circuit-breaker status, cost,
   key status (keys live in an encrypted keystore, never the config file).
5. **HuggingFace catalog (this release).** A live browse + install surface: search
   HuggingFace GGUF models, **hardware-filter** to what fits the user's RAM, see
   params/quant/size/RAM-tier/downloads per result, and one-click **download +
   SHA256-verified install** (HF `lfs.oid` + commit revision) into the bundled
   runtime — same provenance pin as the shipped models. Models that don't fit the
   hardware are shown but clearly gated ("needs N GB"). This ships in v1.3.0, so
   design it as a first-class section, not a placeholder.

## Design system — MATCH the existing dashboard exactly
Dark theme, **ai-purple** accent. Use these as CSS variables (the dashboard is
**theme-swappable** — crt-orange, crt-green, etc. — so theme everything off tokens,
never hardcode colors):
- `--bg:#060e20` `--surface:#081329` `--surface-2:#0c1a36` `--surface-3:#11224a` `--surface-4:#16264f`
- `--border-ghost:rgba(56,71,109,.45)` `--text:#dee5ff` `--muted:#9baad6` `--outline:#65759e`
- `--accent:#c180ff` `--accent-dim:rgba(193,128,255,.15)` `--accent-glow:rgba(193,128,255,.4)`
- `--tertiary:#7de9ff` `--success:#22c55e` `--warning:#eab308` `--error:#fd6f85`
- radius 4px (sm 2px, xl 8px); subtle shadows + accent glow on emphasis
- Fonts: **Space Grotesk** (headlines/labels, uppercase + wide letter-spacing for nav/section labels), **Inter** (body), **JetBrains Mono** (model ids, ports, metrics, grades)
- Chrome: 252px left sidebar (the page is a new nav entry, marked NEW), 56px top header with breadcrumb; cards are `--surface-2` with ghost borders; status badges (✓ success / ! warning / × error); the page lives at the `#models` route.
- Brand: the robot mascot (rounded head, antenna, square eyes) appears in the sidebar.

## Real data shapes (don't use lorem; use these)
- **Sidecars:** chat host `localhost:11436` running `Qwen2.5-1.5B-Instruct` (route `bundled-chat/bundled-local`); embedder `localhost:11435` running `nomic-embed-text-v1.5`, ~320 MB RSS.
- **RAM-tiered local catalog:** Qwen2.5-1.5B (4 GB tier, Q4_K_M, ~986 MB), Phi-3.5-mini (8 GB), Qwen2.5-7B (16 GB), Qwen2.5-14B (32 GB, ~9 GB file). Host shows e.g. "32 GB RAM" → recommends the 14B.
- **Routing chain:** primary `deepseek/deepseek-v4-pro`; fallbacks `deepseek-v4-flash`, `moonshot/kimi-k2.6`, `ollama/qwen2.5-14b`, `bundled-chat/bundled-local`. Per-model role chips (fast, tool-use, coding, local, local-floor).
- **Scorecard intents:** Execution, Delegation, Introspection, Conversation, Memory-recall, Tool-use, Coding. Grades A/B/C/D (with +/-) + a 0–1 quality + avg latency ms + an evidence count (e.g. 7/7). A "★" marks freshly-exercised models; unmeasured models show "run to measure".
- **Providers:** deepseek (cloud), moonshot (cloud, breaker half-open), openrouter (cloud), ollama (local, free), bundled llama.cpp (local, free). Breaker states: closed/half-open/open.
- **HuggingFace catalog results:** per model — repo id (e.g. `bartowski/Qwen2.5-14B-Instruct-GGUF`), params, quant (Q4_K_M), file size, RAM tier, downloads count, fit-state (fits / needs N GB), optional role tag (e.g. coding). A search query + a "fits my hardware" filter + sort (downloads). Install = SHA256-verified download into the bundled runtime.

## Constraints / principles
- **Local-first hero:** the "run on nothing but the bundled sidecar, no Ollama" story is the emotional center — make it land.
- **Measured truth:** never present a guessed/placeholder grade as if measured; design the honest "not measured yet" state.
- **Safe actions:** enabling/downloading a model and reordering the routing chain are real, consequential operations — design clear affordances + confirmation for the consequential ones.
- **Hardware-aware:** the recommendation adapts to the user's RAM; show *why* a model is recommended (and what's out of reach).

## Full app context
`dashboard-views.md` (included) describes **every** existing dashboard view so you have
the whole app's visual language + IA, and a **migration map** showing exactly which model
content moves into Models and from where (Settings → Model Order, Prompt Performance →
Tuning, Observability, Context forensics, Recommendations). Use it to keep the new page
consistent with the rest of the app and to design the "what's left behind / deep-link
back" seams (e.g., Settings loses its Model Order tab; Context keeps forensics but links
to Models for config).

## Deliverable
A polished design for this Models page (desktop-first; note responsive intent), plus
any insights/alternatives you'd recommend. We'll implement it in the existing
dashboard SPA.
