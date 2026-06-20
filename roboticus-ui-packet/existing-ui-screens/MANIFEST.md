# Roboticus dashboard — full UI screen capture

Live full-page screenshots of every dashboard view + every tab, rendered at 2× from a
**safe isolated clone** of the dev instance (never production), with real data.

Sidebar views and their captured screens (NN = file prefix):

- **Overview** — 01-overview
- **Sessions** — 02-sessions, 03-sessions-list, 04-sessions-context
- **Context** (turn forensics) — 05-context, 06-context-list, 07-context-context
- **Memory** — 08-memory, 09-memory-working, 10-memory-episodic, 11-memory-semantic, 12-memory-search
- **Skills & Plugins** — 13-skills, 14-skills-installed, 15-skills-catalog
- **Agents** — 16-agents, 17-agents-roster, 18-agents-list, 19-agents-workspace
- **Scheduler** — 20-scheduler, 44-scheduler-modal-add-job (New Job modal)
- **Tasks** — 21-tasks
- **Integrations** — 22-integrations
- **Observability** (metrics) — 23-metrics, 24-overview, 25-model-selection-log, 26-request-log, 27-pipeline-traces, 28-flight-recorder, 29-delegation-outcomes
- **Prompt Performance** (efficiency) — 30-efficiency, 31-performance, 32-recommendations, 33-tuning
- **Recommendations** route — 34-37 (this route shares the Prompt-Performance tab bar, so 35-37 mirror Performance/Recommendations/Tuning)
- **Wallet** — 38-wallet
- **Settings** — 39-settings, 40-form, 41-model-order, 42-access-control, 43-agency

Notes:
- Channels show "Disconnected" because the clone has no live channel tokens (by design).
- The Overview "Attention" banner shows an n-gram embedder fallback — a real captured state in the clone (ollama not running).
- NOT captured this pass: the Help dialog + Add-Sub-Agent modal (selector timeouts), and
  drill-in detail screens (session detail, turn-detail forensics) + other modals (New Session,
  Edit, Add Model). These can be added in a focused follow-up capture.
- Model-management content to migrate into the new Models page is visible across:
  Settings → Model Order (41), Prompt Performance → Tuning (33) + Performance scorecard (31),
  Observability → Model Selection Log (25) + capacity, Context → model-selection forensics (07),
  and the Agents per-agent model fields (18). See dashboard-views.md for the migration map.
