# Roboticus dashboard — full view set (context for claude.ai/design)

The Roboticus dashboard is a single-file SPA (dark, ai-purple, theme-swappable). It
has **15 view routes** reached from the left sidebar (plus a few sub-views). The
**Models** page is NEW — its mission is to absorb ALL model-management UI that today
is scattered across the views below. This document describes every existing view so a
designer has full app context, and maps exactly what migrates into Models.

Sidebar order: Overview · Sessions · Memory · Skills & Plugins · Agents · **Models (new)** ·
Scheduler · Tasks · Integrations · Observability · Prompt Performance · Wallet · Settings.
(Internal route ids: `overview, sessions, context, memory, skills, agents, scheduler,
tasks, integrations, metrics, efficiency, recommendations, wallet, settings, workspace`.)

---

## Existing views

### Overview  (`overview`)
Runtime health at a glance. A status/attention strip (source-health badges, "All sources
healthy / Partial data", warnings) over a grid of composite metric cards: **Inference Cost
(24h)**, **Token Throughput**, **Cache Hit Rate**, **Wallet Balance**, **Request Latency**,
**Sessions**, **System Health**, **Error Rate** — each with current value, ranges, and a
sparkline. Below: an **Integrations** status grid (per-channel Connected/Disconnected, In/Out
counts, Test button) and a **Rate Limiting** panel (window utilization, active IPs/actors,
throttled, top offenders). First-run shows a dismissible Quick-Start card.
**Model content →** System Health card carries a **circuit-breaker** badge + a **Correction**
badge (embedding mode: "semantic" vs "n-gram fallback") and attention alerts like "run
`roboticus models provision-embedder`".

### Sessions  (`sessions`)
Browse/manage sessions, then read a thread. Tabs **List** / **Context**. List = control bar
("New session", active count, "Show archived (N)") + paginated table (Topic, Agent, Status
badge active/closed/archived, Created, Updated, Open/Archive/Delete). Detail = message thread
with relative timestamps, a per-assistant-message **Context** expander, **grade stars (1–5)**
+ comment, and a writable input (Attach/Camera/Mic/Send) or a read-only lock for cron/subagent
sessions. Empty: "No sessions yet."
**Model content →** model used is shown as per-turn metadata only (not configurable here).

### Context  (`context`)
Turn-level forensics. Root = sessions table (Session, Agent, Volume turns/messages, Evidence
traces/snapshots, Tokens, Cost, Latest Activity). Turn detail = stats (Complexity, Token
Budget, History Depth, Tokens, Cost), a **Request Context Footprint** stacked bar (system /
instructions / tool_calls / memory / memory_index / history / turn_envelope / filler),
Reasoning Trace, Tool Calls (status+duration), Analysis Tips, an **Analyze with AI** button,
and a turn timeline sidebar.
**Model content (HEAVY) →** the **Model Selection Forensics** block: selected model + strategy
badge, and a candidate table (Candidate, Source, Provider available?, **Breaker** closed/open,
Usable?, Reason). A primary migration source.

### Memory  (`memory`)
Inspect the memory tiers. Tabs **Working / Episodic / Semantic / Search**, a **Retrieval Health**
strip (Hit Rate, Avg Similarity, Budget Util, tier breakdown), a filter box, and paginated
entry cards (content + type/importance/confidence badges; Semantic adds a category sidebar;
Working adds a session filter). Search = query box + cross-tier results.
**Model content →** none (retrieval/recall only).

### Skills & Plugins  (`skills`)
Toggle runtime skills and browse the catalog. Tabs **Installed / Catalog**. Installed = control
bar ("Reload skills", "Create Skill", "N / M enabled") + a card grid (name, enable toggle,
description, Edit). Catalog = installable skills/plugins/themes/apps with discovery alerts.
Empty: "No skills registered."
**Model content →** none.

### Agents  (`agents`)
Manage the agent roster + sub-agents. Tabs **Roster** (cards with ORCHESTRATOR/SUBAGENT badges,
state dot, model, skills, sessions, last-used), **List** (sub-agent cards with a metadata grid),
and **Workspace** (live animated canvas). Add/Edit Sub-Agent modal (Name, Display Name, Role
subagent|model-proxy, Fixed Skills, Description). Empty: "No taskable agents found."
**Model content →** each sub-agent card/modal carries **Model**, **Fallback Models**, **Mode**,
**Resolved** (runtime-selected), plus **model-proxy** agents and a discovered-models picker.

### Scheduler  (`scheduler`)
Recurring jobs on a month calendar with color-coded run dots, a legend of **Scheduled Jobs (N)**
(name, schedule expr, status, run-now ▶ / edit ✎ / delete ✕), and a day-detail panel (historical
vs planned runs). Add/Edit Job modal (Name, Intent, Recurrence interval/hourly/daily/weekly).
**Model content →** none.

### Tasks  (`tasks`)
Unified work board across **Kanban / List / Timeline / Gantt** with age (1d/7d/30d/All) and
source filters. Kanban = two lanes (Agent Work, Durable) × Pending/In-Progress/Done/Failed.
Empty: "No tasks to show."
**Model content →** none.

### Integrations  (`integrations`)
Channel adapters: a card per channel (health badge connected/degraded/disconnected, Received/
Sent/Errors, last error, **Test**) and a **Dead Letter Queue** table (Channel, Recipient, Error,
Created, **Replay**). Empty: "No channel integrations configured."
**Model content →** none.

### Observability  (`metrics`)
Cost/usage telemetry. Tabs **Overview / Model Selection Log / Request Log / Pipeline Traces /
Flight Recorder / Delegation Outcomes**. Overview = "Cost by Provider (24h)" + "Token Volume by
Provider" charts, a **Capacity & Headroom** table (Provider, Headroom %, State, TPM/RPM util),
and a **Live Model Selection Log** (Turn, Selected Model, Strategy, Candidates, Complexity, Time).
**Model content →** the Model Selection Log + Capacity & Headroom (per-provider capacity + breaker
state) are model-routing telemetry.

### Prompt Performance  (`efficiency`)
Cost/quality + routing tuning. Tabs **Performance / Recommendations / Tuning**. Performance =
period selector, cost overview, per-model comparison cards (turns, cost/turn, cache, density,
health, cost-attribution bar), a **Model Comparison** table, **Subagent Assignment Efficacy**, a
**Model Scorecard** (per-intent quality), and Quick Optimizations. Tuning = **Routing Weights
(6-axis metascore)** sliders + spider chart, **Context Budget** sliders (L0–L3), a **Circuit
Breakers** grid (per-provider reset), **Model Policy**, and a **Model Decision Graph**.
**Model content (HEAVY) →** essentially the whole Tuning tab + the scorecard/comparison are
model management. A primary migration source.

### Recommendations  (`recommendations`)
AI-generated optimization recs. Period selector + "Generate Deep Analysis" + recommendation
cards (category icon, priority badge, explanation, action, estimated $ impact, evidence toggle).
Categories include **ModelSelection**, CostOptimization, etc.
**Model content →** the ModelSelection-category recommendations + model-cost evidence.

### Wallet  (`wallet`)
Treasury: wallet address (immutable), Balances (per-token), Treasury Policy caps, Revenue Swap
Policy, $50 seed readiness + exercise plan, Revenue Strategy/Feedback summaries, Swap/Tax task
tables, and Transaction history.
**Model content →** none.

### Settings  (`settings`)
Runtime config. Top tabs **Form / Model Order / Access Control / Agency** + a **Form / TOML**
toggle, with Save/Apply/Cancel. Form = schema-driven sections (Agent & Identity, Session, Server,
Cache, Channels, Providers, Security, Wallet & Treasury, Plugins, Skills, Memory). Access Control
= the Authority Matrix + security/filesystem policy. 
**Model content (HEAVY) →** the **Model Order** tab (primary + fallback list, auto-order, drag
reorder, add-model with catalog/detected suggestions, provider discovery alerts) and the models
fields in Form mode (routing mode metascore/round_robin/cost_aware/local_first, confidence/
accuracy thresholds, canary, blocked_models, tiered inference, per-provider timeouts, embedding
provider/model, context budgets, delegation policy). A primary migration source.

### Workspace  (`workspace`)
Live control-room canvas: animated agents + task bubbles + a status panel. (Also surfaced as the
Agents → Workspace tab.)
**Model content →** none.

---

## Model-management migration map — into the new Models page
| From view | What moves → Models page section |
|-----------|----------------------------------|
| **Settings → Model Order** + models form fields | Routing chain (primary/fallbacks/mode/thresholds/canary/blocked); embedding model → Local runtime |
| **Prompt Performance → Tuning** (routing weights, context budget, circuit breakers, model policy, decision graph) | Routing chain + Providers & health |
| **Prompt Performance → Performance** (model comparison, model scorecard, subagent efficacy) | Comparison & recommendations |
| **Observability → Overview** (Model Selection Log, Capacity & Headroom) | Comparison & recommendations + Providers & health |
| **Context → Model Selection Forensics** (candidate table, breaker, strategy) | Comparison & recommendations (per-turn "why this model") + Providers & health |
| **Recommendations → ModelSelection** category | Comparison & recommendations |
| **Agents** per-agent model/fallbacks/mode/resolved + model-proxy | Stays in Agents, but reads from the same model registry the Models page owns |
| **Overview** breaker badge + embedding "Correction" badge | Deep-links to Models (Local runtime / Providers & health) |

Net: after migration, **Settings loses the Model Order tab + model fields**, **Prompt Performance's
Tuning tab folds into Models**, and **Context/Observability keep their forensics but link to Models**
for routing/provider config. The Models page becomes the single home for: local runtime, routing,
measured comparison, providers/health, and the live HuggingFace catalog.
