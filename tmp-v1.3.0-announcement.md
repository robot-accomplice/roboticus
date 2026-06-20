# Roboticus v1.3.0 release announcement (DRAFT — ON HOLD, INCOMPLETE)

> HOLD until the release actually ships, then REWRITE comprehensively. Two known gaps in
> the copy below:
> 1. It buries the BUNDLED SIDECAR. "Run local chat + embedding models in-process, with
>    no separate install and no Ollama" is a flagship differentiator and must be a
>    HEADLINE, not a sub-clause of the Models bullet.
> 2. It is dashboard-centric (the slice built this session). The final announcement must
>    capture EVERYTHING of value in the whole release: bundled sidecar / local-model
>    hosting, packaged embedder, behavioral-correctness work, integrations, AND the
>    dashboard redesign. Inventory from Release Truth + the actual diff before drafting.

Voice: first person plural (we/our). No em dashes. AI-forward (local-first models,
answer fidelity, observability). Wallet/treasury are a feature, not the identity, and
are not led with. Drop in the final release link + any headline numbers at ship time.

Screenshots live in `tmp-announce-shots/` (AI Purple theme, clean chrome, retina).

---

## New feature list (headline)

- New **Models** page (top-level). Roboticus runs a bundled llama.cpp sidecar, so chat
  and embeddings serve locally with no Ollama required. It reads your hardware and
  recommends a model that fits, enables and downloads it in one click, exposes the
  routing chain with a six-axis metascore (efficacy, cost, availability, locality,
  confidence, speed), shows measured per-model grades in Comparison, provider health in
  Providers, and searches HuggingFace GGUF repos directly from the Catalog.
- New **command palette** (Cmd-K / Ctrl-K). Jump to any page, model, session, agent, or
  skill, and run common actions, from one keyboard-accessible entry point.
- **Observability**, rebuilt. A live trace stream you can pause, a Performance view with
  cost, throughput, and advisories, plus Delegation and Errors & Logs in one place.
  Prompt Performance is folded in.
- **Settings**, as master-detail Configuration derived from the config struct, with
  per-section change tracking.
- **Wallet**, treasury controls that lead with balances and caps, collapse empty panels,
  and give the ledger a filter and pagination.
- **Tasks, Scheduler, Themes, and the agent Workspace** brought into one consistent
  design language: a scannable month calendar, a system kanban, readable theme cards,
  and a collision-free workspace view.
- A shared **design system** underneath: one status vocabulary, consistent tables, and
  accessible contrast across every page.

---

## LinkedIn post

We just shipped Roboticus v1.3.0, our biggest dashboard release yet.

This one is about making the agent legible and local-first. You can see exactly what
your agent is doing, run capable models on your own hardware, and reach anything in two
keystrokes.

What is new:

Models, a new top-level page. Roboticus runs a bundled llama.cpp sidecar, so you can
serve chat and embeddings locally with no Ollama required. It reads your hardware and
recommends a model that fits, enables and downloads it in one click, and lets you tune
the routing chain with a six-axis metascore: efficacy, cost, availability, locality,
confidence, and speed. Comparison shows measured per-model grades, Providers shows
health, and the Catalog searches HuggingFace GGUF repos directly.

A command palette. Press Cmd-K (or Ctrl-K) to jump to any page, model, session, agent,
or skill, and run common actions, from one keyboard-accessible entry point.

Observability, rebuilt. A live trace stream you can pause, a Performance view with cost,
throughput, and advisories, plus delegation and error views, all in one place.

A cleaner everything else. Settings is now a master-detail configuration view, the
Wallet leads with balances and caps instead of an endless ledger, Tasks and the
Scheduler are scannable again, theme cards are readable over their artwork, and the
agent workspace lays out without overlapping labels. All of it sits on one shared
design system: a single status vocabulary, consistent tables, and accessible contrast.

Local-first, measurable, and fast to navigate. That is the release.

[release link]

#AI #LocalLLM #LLM #AIagents #DeveloperTools

---

## X.com post (single)

Roboticus v1.3.0 is here.

Run capable models on your own hardware (bundled llama.cpp, no Ollama needed), watch
exactly what your agent does with a live, pausable trace stream, and jump anywhere
with Cmd-K.

Local-first AI, made legible.

[release link]

---

## X.com thread (option)

1/ Roboticus v1.3.0 is our biggest dashboard release. Local-first, measurable, fast to
navigate. Here is what shipped.

2/ A new Models page. A bundled llama.cpp sidecar runs chat and embeddings locally, no
Ollama needed. Roboticus reads your hardware, recommends a model that fits, and enables
it in one click. [01-models]

3/ Tune routing with a six-axis metascore, compare measured per-model grades, and search
HuggingFace GGUF repos from the Catalog. [02-routing]

4/ A command palette. Cmd-K jumps to any page, model, session, agent, or skill from one
keyboard entry. [06-command-palette]

5/ Observability, rebuilt: a live trace stream you can pause, plus cost, throughput, and
advisories in one place. [04-observability]

6/ Everything else got cleaner too: master-detail Settings, a wallet that leads with
balances, scannable Tasks and Scheduler, readable themes, all on one design system.

---

## Recommended screenshots (at least 4; all AI-forward)

1. `tmp-announce-shots/01-models.png`
   Caption / alt: The new Models page. A bundled llama.cpp sidecar runs models locally,
   with hardware-aware recommendations and one-click enable.

2. `tmp-announce-shots/02-routing.png`
   Caption / alt: The routing chain. A primary plus ordered fallbacks, tuned by a
   six-axis metascore. (Alternative: `03-comparison.png` for measured per-model grades.)

3. `tmp-announce-shots/04-observability.png`
   Caption / alt: Observability. Cost, throughput, and advisories at a glance.
   (Alternative: `05-live-traces.png` for the LIVE/PAUSED stream.)

4. `tmp-announce-shots/06-command-palette.png`
   Caption / alt: The Cmd-K command palette. Jump to any page, model, session, agent,
   or skill.

Supporting (optional): `09-settings.png` (master-detail configuration). Hold back the
wallet and tax-payout task shots from the lead set to keep the framing AI-forward.
