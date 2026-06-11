# First-Party UI Functionality Audit

## Purpose

This audit is the release-gate owner for Roboticus-owned user surfaces in
`v1.1.0`: the Web UI, CLI, and TUI. It complements
[dashboard-api-boundary-validation.md](dashboard-api-boundary-validation.md),
which is a transport-boundary ledger, by asking the stricter product question:
does every visible first-party surface actually work without violating the
architecture rules?

The answer is currently mixed. The Web UI no longer has dashboard-internal
same-origin `/api/**` product callsites after the line-by-line dashboard pass,
and isolated browser validation confirms the primary pages render without the
API-loopback blocker. Several visible controls are intentionally disabled until
their websocket control seams exist. The TUI now uses a direct local
application/pipeline seam instead of REST or browser websocket transport, and
isolated manual lifecycle evidence now covers both final assistant output and
framework-originated terminal failure rendering. The CLI has direct local
readers for durable state and an explicit non-REST
daemon-control seam for the currently inventoried daemon-live command family.

Production state is out of scope for this audit and for all automated
validation. Development, test, soak, browser, CLI, and TUI checks MUST use an
isolated profile, isolated config path, and isolated database. They MUST NOT
start, stop, mutate, inspect, repair, or otherwise depend on the operator's
production Roboticus instance or `~/.roboticus` state.

## Architecture Criteria

First-party surfaces are Roboticus product surfaces, not external clients.

They MUST NOT use Roboticus HTTP API routes as an internal loopback transport.
The HTTP API exists for external integration only until Roboticus has real
local authentication, authorization, and TLS support.

Allowed first-party seams:

- Direct CLI/application service calls for local command execution.
- Shared state producers for read-only projections.
- Explicit non-REST daemon-control seams for state that lives only inside a
  running daemon process.
- WebSocket domain events and topic snapshots for Web UI hydration,
  reconnect/resync, and live updates.
- WebSocket control commands for Web UI authority-bearing actions.
- TUI direct local application/pipeline seams; websocket/webchannel transport is
  reserved for browser dashboard internals, not local TUI behavior.
- Accurate first-party telemetry labels for local surfaces; sharing the same
  in-process pipeline does not permit TUI or voice turns to be recorded as CLI
  turns.

Direct local execution is not a license to construct fake state. If a command
needs the running daemon's in-memory service state, the release path is a
daemon-control seam that reaches that daemon instance, not a new local runtime
that reports unrelated defaults.

All validation and manual test instructions MUST name the isolated state they
use. A test that defaults to production state is invalid release evidence.

Event-driven updates are preferred wherever practical. Snapshots are acceptable
for initial load, reconnect, static/low-frequency views, and as an intermediate
step away from REST polling. No surface may hide a blocked or failed internal
transport by rendering an empty successful state.

## Evidence From Current Audit

Observed user-facing failures that triggered this audit:

- Settings, Agents, and Observability rendered the dashboard API-loopback
  blocker instead of functioning UI.
- Memory rendered an empty state while blocked REST reads were swallowed as
  empty results.
- Skills installed view rendered usage fields without meaningful telemetry.
- Skills catalog refresh reported success while the catalog appeared empty.
- Catalog, agents, observability, settings, and multiple control paths were
  visibly nonfunctional.

Current isolated Web UI evidence:

- Static line-by-line scan of `internal/api/dashboard_spa.html` finds only the
  runtime fetch blocker, its single native fetch continuation, and `/ws`.
- `go test ./cmd ./internal/api ./internal/memorystate -count=1` passes.
- `go test ./cmd ./internal/tui -count=1` passes.
- Dashboard script syntax check passes by extracting the embedded script and
  compiling it with `new Function`.
- Isolated browser pass used `HOME=/tmp/roboticus-ui-audit.*`,
  `ROBOTICUS_PROFILE=ui-audit`, and `localhost:18889`; it did not touch
  `~/.roboticus` or the production daemon.
- Browser pass covered Overview, Sessions, Memory, Skills, Agents, Scheduler,
  Integrations, Observability, Prompt Performance, Wallet, and Settings.
  None rendered the API-loopback blocker.
- Browser pass also covered Skills Catalog, Agents List, all Observability
  tabs, and Settings Model Order / Access Control / Agency / TOML.
- The May 12 isolated browser re-pass covered the same top-level pages plus
  Settings Model Order / Access Control / Agency / TOML, Agents Roster / List /
  Workspace, Observability Model Selection Log / Request Log / Pipeline Traces /
  Flight Recorder / Delegation Outcomes, and Memory Working / Episodic /
  Semantic / Search. No page rendered the API-loopback blocker, and the browser
  console reported no warnings or errors during the pass.
- The hosted plugin catalog now publishes explicit install sources for official
  plugin entries from the synchronized site branch. The dashboard still shows
  metadata-only entries as install unavailable, and `pluginstate` still rejects
  metadata-only installation instead of guessing a repository/subdirectory and
  producing a broken install attempt.
- Browser session lifecycle drill created an isolated session and sent a message
  through `agent.message.send`. The control seam returned a framework terminal
  failure because the isolated config had no usable model, which is expected for
  that fixture. The UI now renders that as a final `FRAMEWORK ERROR`, not as an
  assistant message that still claims `STREAMING`, and the empty-thread prompt
  disappears once a user message exists.
- After the recoverable topic-loading change, isolated browser validation on
  `localhost:18889` confirmed `#settings` direct load and hard refresh both
  render the real Settings UI instead of remaining on the websocket loading
  panel. Memory, Agents, and Settings all rendered expected content with no
  API-loopback blocker, no normal-path retry placeholder, and no browser
  warning/error logs.
- Settings Model Order must distinguish configured preference from available
  model discovery. Showing only the configured primary/fallback rows without a
  visible available-model summary overclaims that the model catalog has
  disappeared when it is merely available through the add-model selector.
- Settings Model Order depends on both `config.snapshot` and `models.snapshot`.
  The configured preference list comes from config; detected/available models
  come from the shared model inventory producer. The dashboard must not render
  the model-order page from config alone and imply that unconfigured-but-known
  models have been deleted.
- The May 13 isolated browser re-pass used
  `HOME=/tmp/roboticus-ui-audit-home.TjchH0`,
  `ROBOTICUS_PROFILE=ui-audit`, and `localhost:18889` after the
  turn-detail websocket seam landed. Overview, Sessions, Memory, Skills &
  Plugins, Agents, Scheduler, Integrations, Observability, Prompt Performance,
  Wallet, and Settings all rendered content with no API-loopback blocker and no
  stuck websocket-loading panel. A hard refresh on `#settings` rendered the
  real settings form, model-order, access-control, and agency controls instead
  of the historical loading-only state.
- The same isolated current-code browser pass switched only the temp audit
  config to `ollama/phi4-mini:latest`, created a new dashboard session, sent a
  user message through the Sessions page, observed thinking/streaming state,
  received a final assistant response, and confirmed the input returned to the
  enabled state. Evidence:
  `/tmp/roboticus-v1.1-web-ui-current-code-liveness.json`.
- A later May 13 isolated browser audit used
  `HOME=/tmp/roboticus-ui-audit-home.UaVLLy`,
  `ROBOTICUS_PROFILE=ui-audit`, and `localhost:18889` from the current branch.
  Overview, Sessions, Memory, Skills & Plugins, Agents, Scheduler,
  Integrations, Observability, Prompt Performance, Wallet, and Settings all
  rendered without the API-loopback blocker, a stuck websocket-loading panel,
  or browser console warnings/errors. The Help navigation item is a modal
  trigger, not a routed page; the same pass opened the Help modal and verified
  the wiki link. Evidence: `/tmp/roboticus-v1.1-web-ui-current-audit.json`.
- A May 13 representative control drill used
  `HOME=/tmp/roboticus-ui-drill.MC3nd9` and `localhost:18891`. It covered
  primary route rendering, Sessions new-session creation, Settings hard refresh,
  the Settings Agency authority panel, Skills Catalog refresh, and the
  Observability Pipeline Traces tab. The drill verified no API-loopback blocker,
  no websocket loading dead panel, settings authority copy with the cloud token
  daily limit, plugin catalog rows with explicit install-unavailable copy when
  the hosted catalog lacks source metadata, and Pipeline Traces session labels
  derived from timestamp/agent evidence. Evidence:
  `/tmp/roboticus-v1.1-web-ui-representative-controls-20260513.json`.
- The same isolated drill seeded `ui-drill-skill` under the temporary skills
  directory and proved the installed skill card, usage/last-used fields, source
  detail modal, confined source path, and source editor save path. It also
  created a scheduler job through the dashboard and observed calendar/list
  refresh plus success feedback. Scheduler delete was cleaned up by CLI ID
  because the automation driver hung on the delete click, so full scheduler
  delete UI proof remains open. Evidence:
  `/tmp/roboticus-v1.1-web-ui-seeded-controls-20260513.json`.
- Follow-up scheduler validation proved delete through a deterministic browser
  dialog path, then exposed a release defect: the dashboard had a `cron.run`
  websocket handler but rendered no visible run control in the scheduler job
  row. The fix must render a run button that uses the existing centralized
  `cron.run` websocket command rather than introducing a new scheduler path.
- The scheduler run-control fix was verified in the same isolated dashboard
  home. The job row rendered a visible run button, `cron.run` reached the
  central scheduler/pipeline path, and the no-provider fixture returned a
  visible truthful failure: "no model provider is currently available.
  Configure a model/provider, then retry." Cleanup through the browser delete
  dialog left zero scheduled jobs. Evidence:
  `/tmp/roboticus-v1.1-web-ui-scheduler-run-20260513.json`.
- Scheduler edit/update was then verified through the visible dashboard modal.
  The edit form populated from the existing cron snapshot, saving changed the
  job name to `ui-edit-proof-updated`, calendar/list state refreshed, and the
  UI showed `Updated "ui-edit-proof-updated"`. Evidence:
  `/tmp/roboticus-v1.1-web-ui-scheduler-edit-20260513.json`.
- Session send/persistence validation then exposed and closed a route-stability
  and transcript durability defect. The Send control now suppresses delegated
  navigation side effects, and central pipeline terminal-failure persistence
  records framework-originated failure messages in `session_messages`. Browser
  proof showed the page remained on `#sessions`, the user message rendered, the
  framework error rendered, and both survived a hard refresh. Evidence:
  `/tmp/roboticus-v1.1-web-ui-session-send-persistence-20260513.json`.
- A full isolated page/tab audit then exposed a release defect: the startup
  hint preference prompt reused the Help modal overlay and intercepted unrelated
  page controls. The startup hint preference prompt is non-modal; Help remains
  a modal dialog. This preserves the preference prompt without blocking Agents,
  Memory, Settings, Observability, and other tab/control clicks during the
  first browser session. Evidence:
  `/tmp/roboticus-v1.1-web-ui-hint-toast-20260513.json`.
- The post-fix isolated browser audit on `localhost:18892` covered every
  visible top-level page plus representative Memory, Skills, Agents,
  Observability, and Settings tabs. It found no API-loopback blocker, no
  websocket loading dead panel, no reconnect state, and no near-empty routed
  page. Evidence:
  `/tmp/roboticus-v1.1-web-ui-full-audit-post-hint-20260513.json`.
- A seeded trace-detail drill inserted a two-stage trace into the same isolated
  database and proved Pipeline Traces renders the session label, trace row,
  macro fallback, and detail stages from `traces.snapshot` without showing
  "No stages recorded". Evidence:
  `/tmp/roboticus-v1.1-web-ui-seeded-trace-detail-20260513.json`.
- A seeded session drill opened the same isolated session, rendered user and
  assistant messages, saved a four-star turn feedback grade through the
  websocket control, opened inline context detail, and rendered turn analysis
  output without any first-party REST fallback. Evidence:
  `/tmp/roboticus-v1.1-web-ui-session-feedback-analysis-20260513.json`.
- A seeded memory drill inserted working, episodic, and semantic entries into
  the isolated database, then proved each Memory tab renders its seeded tier
  and the Search tab filters across all three tiers from the websocket snapshot
  without REST fallback. Evidence:
  `/tmp/roboticus-v1.1-web-ui-seeded-memory-search-20260513.json`.
- A Skills CRUD drill created `my-new-skill` through the dashboard, toggled it
  off and back on, edited its source through the confined skill editor, reloaded
  the skill list to prove the updated description rendered, and used the exact
  name confirmation dialog to remove it from the runtime view. Evidence:
  `/tmp/roboticus-v1.1-web-ui-skill-crud-20260513.json`.
- An Agents lifecycle drill first reproduced a modal-destruction defect: a
  skills/subagents topic refresh hid the Add Sub-Agent form before fields could
  be edited. The fix guards Agents-page re-render while a subagent mutation
  modal is open. Browser proof then created a subagent, toggled enabled state,
  edited display/description, deleted it through confirmation, and returned to
  the zero-subagent empty state without REST fallback or reconnect/loading
  blockers. Evidence:
  `/tmp/roboticus-v1.1-web-ui-agents-lifecycle-20260513.json`.
- An Integrations drill seeded a dead-letter row in the isolated delivery queue
  while no channel adapters were configured. The page rendered both the
  no-channel empty state and the Dead Letter Queue, and replay through the
  websocket control removed the row from the UI while resetting the database row
  to `pending` with cleared error state. Evidence:
  `/tmp/roboticus-v1.1-web-ui-integrations-deadletter-20260513.json`.
- A May 13 MCP catalog control drill used
  `HOME=/tmp/roboticus-webui-audit.ZqlH8M`,
  `ROBOTICUS_PROFILE=ui-audit`, `localhost:18894`, and an isolated registry
  fixture at `http://127.0.0.1:18904/registry`. All top-level pages rendered
  without the API-loopback blocker, websocket disconnect state, or stuck
  loading panel. Settings rendered after hard refresh, Browse Catalog used the
  runtime-owned `mcp.catalog.list` websocket control, and Add Filesystem opened
  a populated MCP server form from the runtime catalog result. Evidence:
  `/tmp/roboticus-v1.1-web-ui-mcp-catalog-current-20260513.json`.
- The same isolated MCP fixture then added and saved a configured
  `ui-failing-mcp` stdio server with `/bin/false` as a deterministic
  no-network failure. The Settings page rendered Test and Refresh Tools
  controls for the configured server; both controls reached the websocket MCP
  service seam and rendered visible truthful failures without API-loopback
  blocker or websocket disconnect state. Evidence:
  `/tmp/roboticus-v1.1-web-ui-mcp-configured-server-20260513.json`.
- A Recommendations drill rendered the prompt-performance recommendation
  snapshot in an isolated no-traffic fixture and used the visible Generate Deep
  Analysis button. The websocket response rendered a Deep Analysis panel with
  timestamp, recommendation count, and actionable text without REST fallback.
  Evidence:
  `/tmp/roboticus-v1.1-web-ui-recommendations-analysis-20260513.json`.
- A Theme catalog drill first exposed a catalog-state regression: after a
  successful theme install, the catalog tab briefly rendered from an empty
  fallback because `renderSkills` did not wait for the required
  `skills.snapshot` and the `skills.snapshot` handler only re-rendered the
  installed tab. The fix makes catalog rendering wait for the skills snapshot
  and re-render the active catalog tab on skills snapshot refresh. Isolated
  browser proof then installed and uninstalled a catalog theme through the
  `theme.catalog.*` websocket controls while the catalog remained populated and
  no API-loopback blocker or websocket disconnect state appeared. Evidence:
  `/tmp/roboticus-v1.1-web-ui-theme-catalog-20260513.json`.
- Provider-key settings drills exposed two follow-up defects: websocket
  `config.snapshot` returned raw config while REST `GetConfig` enriched provider
  key status, and native `window.confirm` dialogs blocked repeatable dashboard
  browser drills. The release fix centralizes provider-key status in
  `configstate` for all adapters and requires dashboard-owned confirmation UI
  for destructive/unsafe first-party actions.
- The embedded dashboard shell is runtime UI, not an immutable static asset.
  It must be served with no-store cache headers so local restarts, upgrades,
  and source builds cannot leave the operator interacting with stale HTML.
- Page-topic subscriptions are idempotent. Snapshot handlers may re-render the
  current page, but they must not resubscribe to identical topics and trigger a
  snapshot/render loop that detaches visible controls under the user's cursor.
- Page-topic subscriptions distinguish desired topics from active websocket
  subscriptions. A hard refresh on `#settings` or any other topic-backed page
  must not mark a topic active before the websocket is open, or reconnect will
  skip the required snapshot subscription and leave the page in a permanent
  loading state.
- Topic-backed page loading states are not allowed to be silent indefinite
  placeholders. If a required snapshot is missing, the page must identify the
  websocket topic it is waiting for, show whether the websocket is connected,
  and expose a retry control that re-subscribes through the websocket seam.
- Pipeline trace detail renders from the `traces.snapshot` producer. The Web UI
  must not call disabled REST fallback helpers for trace waterfall/detail data
  and then display "No stages recorded" when stages already exist in the
  snapshot.
- Flight Recorder is a trace-detail view, not a separate transport surface. It
  must render from the same `traces.snapshot` stage data as Pipeline Traces
  until a richer non-REST flight-recorder producer exists.
- Turn context/detail panels must use a shared `turnstate` producer exposed
  through websocket control. The dashboard must not assemble turn context,
  tool calls, tips, or model-selection detail through disabled REST fallback
  calls.
- Trace producers must preserve detail-shape parity across primary and fallback
  paths. If the observability trace producer is unavailable, the raw trace
  producer still has to carry `session_id`, parsed `stages`, and `stage_count`
  so the dashboard cannot silently degrade into detail-less rows.
- Pipeline trace session selectors use human-meaningful labels derived from
  timestamp, nickname/topic/agent/channel, and activity counts. Truncated
  session IDs are acceptable only as a last-resort fallback.

Static evidence:

- `internal/api/dashboard_spa.html` no longer contains first-party product
  `/api/**` read or mutation callsites. The remaining `/api/**` strings are
  only the runtime blocker checks.
- `internal/tui/app.go` depends on an injected local runner, and
  `cmd/tuicmd/tui.go` constructs the in-process runtime/session/pipeline seam.
  TUI production code must not contain Roboticus `/api/**` loopback markers,
  API helper calls, or browser websocket client transport.
- CLI command packages include local direct readers for durable state and an
  explicit daemon-control client for live provider breaker state.
- `roboticus logs` reads the configured local `server.log_dir` directly and
  supports tailing, level filtering, and follow mode without daemon API
  loopback. It remains scoped to local log files; it does not claim access to
  the daemon's in-memory ring buffer.
- `roboticus metrics capacity` reads configured provider limits from local
  config and labels live usage/headroom as unavailable without runtime
  telemetry. It must not report a provider as live-healthy from config alone.
- Dashboard capacity/headroom state labels use evidence-backed user language:
  `available`, `near limit`, `unavailable`, `credit exhausted`, `not configured`,
  or `unknown`. The dashboard must not use vague labels such as `hot`, and it
  must not show `healthy` for capacity rows where the only evidence is a closed
  breaker or missing limits.
- `roboticus memory consolidate` runs the central memory consolidation
  pipeline locally with the minimum interval disabled for explicit operator
  invocation.
- `roboticus memory reindex` rebuilds `memory_index` through the central memory
  backfill path without running dedupe, pruning, or promotion phases.
- `roboticus sessions backfill-nicknames` uses the shared session-state
  nickname backfill producer. It must not call `/api/sessions/**`, and it must
  not claim to perform live LLM nickname refinement.
- `roboticus skills catalog-activate` enables already-installed catalog skills
  through the shared skills repository and does not use internal HTTP loopback.
- `roboticus skills plugins enable/disable` mutates durable plugin policy in
  `plugins.deny`, which is consumed by the shared plugin registry constructor.
  It must not call `/api/plugins/**` and must not pretend a separate running
  daemon's in-memory registry has hot-reloaded.
- Webchannel topic snapshots for agent status, model inventory, roster,
  subagents, approvals, and MCP server lists are owned by shared state
  producers that are also used by REST routes. The websocket bridge must not
  call REST route handlers through `httptest` or treat HTTP handlers as the
  state owner.
- `roboticus mcp connect/test/validate-sse` run local MCP diagnostic
  connections through `internal/mcp`. They must not call `/api/**` and must not
  claim to mutate a separate running daemon's connection manager.
- `roboticus circuit status/reset` uses the explicit non-REST daemon-control
  seam for provider breaker state. A same-process CLI implementation still may
  not construct a new `llm.Service` to report status or reset breakers.
- `roboticus agents start/stop` map to sub-agent enable/disable through the
  shared agent repository, matching the existing central semantics rather than
  inventing process lifecycle behavior.
- `roboticus cron run` queues an enabled job through
  `cronstate.QueueJobNow` for scheduler pickup; `roboticus cron recover`
  clears paused, failed, or stale leased scheduler state through
  `cronstate.RecoverJobs`.
- Legacy CLI mock-API scaffolding has been converted into explicit forbidden
  loopback traps. The tests now set an HTTP listener only to fail if a
  first-party command accidentally calls internal Roboticus `/api/**` routes.

## Gap Matrix

| Surface | Area | Current state | Severity | Required seam | Closure action |
| --- | --- | --- | --- | --- | --- |
| Web UI | Overview | Renders from topic snapshots/events in isolated browser pass. | covered | WebSocket snapshots/events and controls | Keep static no-loopback test and browser smoke. |
| Web UI | Sessions | List/context views render from snapshots and `sessions.detail`; message send uses `agent.message.send`; feedback controls use WebSocket controls backed by `sessionstate`; turn analysis is owned by shared `turnstate` and exposed through both REST and WebSocket adapters. Browser drills have proven new-session creation, send-click non-navigation, message lifecycle, terminal-failure rendering, terminal-failure persistence after hard refresh, final assistant response rendering, feedback persistence, inline context detail, and turn analysis rendering against isolated state. Unsent active-session drafts are browser presentation state and must be persisted by session ID until send succeeds; topic refreshes while a send is in flight must not destroy the optimistic user bubble or thinking state; final-only sends must show thinking rather than a streaming badge because streaming labels are reserved for actual stream lifecycle evidence. | covered | Session/turn snapshots plus message/feedback/analyze controls | Keep session send, draft preservation, in-flight thinking preservation, feedback, context, and analysis browser drills in release evidence. |
| Web UI | Memory | Renders from `memory.snapshot`; empty state is now snapshot-driven rather than blocked REST fallout. Producer-error banners are rendered on every memory tab when any memory snapshot producer is degraded. Seeded browser proof covers working, episodic, semantic, and cross-tier search rendering from the websocket snapshot. | covered | Memory analytics/list/search snapshot producers | Keep seeded memory snapshot/search browser proof in release evidence. |
| Web UI | Skills installed | Installed list renders from snapshot with `usage_count` and `last_used_at` metadata from the skills table. Browser drill with an isolated seeded skill proved the installed card and usage/last-used fields render from durable skill state. | covered | Skill snapshot producer with usage fields | Keep skill usage fields backed by DB state. |
| Web UI | Skills catalog/plugins catalog | Catalog tab renders from shared `catalogstate` snapshot with explicit section status. Empty registry skill lists, unreachable plugin catalogs, remote plugin rows missing install sources, and bundled fallback plugin rows are distinct states; the dashboard must not report refresh success from a zero-length array alone or imply metadata-only plugin rows are installable. No-source plugin entries are shown as install unavailable instead of installable. Plugin installation refuses metadata-only catalog rows and requires an explicit source URL/path/content through shared `pluginstate`. Archive source resolution is shared plugin-state logic and accepts catalog subdirectories relative to either the extracted archive root or a single GitHub-style top-level repository directory. Browser drill proved catalog render/refresh and source-missing install-unavailable copy against isolated state. The synchronized site registry now publishes `source_url` and `source_subdir` for official `codex-cli` and `web-research` plugin entries, so official plugin rows are no longer metadata-only once the site branch is merged and deployed. | covered | Registry/catalog snapshot producer and install controls | Keep plugin install on websocket control and run public-catalog install smoke after site deploy. |
| Web UI | Skill create/update/toggle/delete/catalog activation | Visible controls execute through websocket controls backed by the shared skill service. Browser proof covers create, toggle, source update, re-render after reload, and delete-from-runtime-view against isolated state. REST route handlers and websocket controls call the same `skillstate` use cases; neither may own skill mutation logic. Hosted catalog activation remains constrained by the catalog source-metadata gap tracked in the catalog row. | covered | Skill WebSocket controls backed by shared skill services | Keep skill mutation browser drill and shared-service control tests in release evidence. |
| Web UI | Skill source editing | File-backed raw source editing is owned by a confined `skillstate` file service. The dashboard may read or update only the source path recorded for an installed skill, and only when that path resolves under the configured skills directory. Browser drill proved source read and save against an isolated skill file, then verified the updated version through the CLI shared skill reader. | covered | Skill-source websocket controls backed by shared skill-file service | Keep confined-path regression coverage and browser smoke. |
| Web UI | Agents/roster/subagents | Roster/list render from shared `agentstate` snapshots. The subagent list layout keeps metadata and descriptions in the normal card flow so long descriptions remain readable and cannot collapse into a narrow side column. Subagent mutation modals must not be destroyed by topic refreshes while the operator is editing. Browser proof covers subagent create, toggle, edit, delete, and readable long-description layout against isolated state. Subagent mutations execute through websocket controls backed by shared `agentstate` use cases; REST routes may expose the same use cases for external clients but must not own lifecycle logic. | covered | Roster/subagent snapshots and controls | Keep subagent lifecycle browser drill and shared-service control tests in release evidence. |
| Web UI | Scheduler | Calendar and job views render from cron snapshot; CRUD/run controls use websocket controls. Browser drills proved job creation, edit/update, deletion, and visible run-control feedback through the dashboard. Run uses the existing centralized `cron.run` websocket control and reports a visible truthful no-provider failure in an isolated fixture. | covered | Cron snapshots/events and controls | Keep isolated browser CRUD/run smoke in release gate. |
| Web UI | Integrations | Channel status and dead-letter reads render from snapshot; dead-letter management must render even when no channel adapter is currently configured. Browser proof covers dead-letter replay through the websocket control and snapshot refresh against isolated state. Channel test and dead-letter replay use WebSocket controls backed by shared channel services. REST routes may expose the same services for external clients but must not own channel mutation logic. | covered | Channel/dead-letter snapshots and controls | Keep isolated dead-letter replay drill and shared-service control tests in release evidence. |
| Web UI | Observability/metrics/traces | All tabs render from stats/sessions/traces/routing snapshots; pipeline trace detail must render from snapshot stages, not blocked REST fallback; trace-page and delegation rows are pinned to shared `tracestate` producers. Turn detail lookup prefers the snapshot projection with parsed stage detail when multiple trace projections exist for the same turn, so summary rows cannot mask available raw stage evidence. Browser drills proved Pipeline Traces renders through the tab control, uses timestamp/agent session labels instead of bare truncated IDs, and renders populated seeded stage evidence from `traces.snapshot`. | covered | Observability, trace, model, breaker, delegation snapshots/events | Add richer diagnostics producers after release, but keep waterfall/detail backed by `traces.snapshot`. |
| Web UI | Prompt performance | Renders from `stats.snapshot` and `routing.snapshot`; routing diagnostics are pinned to a shared `routingstate` producer; benchmark exercise summaries are pinned to shared `statsstate` producers; recommendation generation remains disabled where no seam exists. Model-selection and model-shift events invalidate cached stats/routing snapshots and request fresh topic state before re-rendering, so the page does not present stale model-selection or routing diagnostics after inference. Benchmark exercise start/result/complete writers publish `stats.changed`; the dashboard invalidates cached stats and requests a fresh `stats.snapshot` before re-rendering prompt-performance views. | covered | Prompt-performance/model-selection/routing/exercise snapshot producers | Keep prompt-performance topic refresh tests and add richer per-prompt visual progress after release if needed. |
| Web UI | Recommendations | Reads from recommendation snapshot; deep-analysis generation uses a WebSocket control backed by `statsstate`, and the REST route is only an external adapter over the same producer. Browser proof covers generated analysis rendering from the websocket response against isolated state. | covered | Recommendation snapshot and generate control | Keep recommendation generation browser drill and shared-service control tests in release evidence. |
| Web UI | Wallet/services | Wallet/service panels render from wallet/services/stats snapshots; wallet service task rows and status transitions are owned by `walletstate`; Web UI uses a websocket control and REST remains an external adapter over the same service. Revenue task actions collect operator input through dashboard-owned dialogs, not native browser prompts, so the websocket UI remains recoverable and testable. Browser drill seeded an isolated pending swap service request, clicked the visible `Start` control, and proved the row refreshed to `in_progress` with the next lifecycle actions from the `services.snapshot` path. | covered | Wallet/service snapshots and controls | Keep wallet service transition browser drill and shared-service control tests in release evidence. |
| Web UI | Settings/config/keystore/provider keys | Settings render from normalized config and model snapshots; capabilities, schema, keystore status, and provider key status are pinned to shared `configstate` producers; config patch/raw update, provider key set/delete, breaker reset, and agency/autonomy controls use confirmed websocket controls. REST and WebSocket adapters must not have separate provider-key status logic. The Settings hard-refresh path re-requests the same full topic set as page navigation, not a narrower ad hoc topic. The form renderer seeds absent editable channel sections before grouping so the shared channel renderer always runs. Channel settings render every known channel subsection with its full editable field shape, using explicit default values when the channel is not configured, so Telegram and similar integrations cannot collapse into a one-button placeholder or disappear when `[channels]` is absent. Agency controls now include the persisted `agency.cloud_token_daily_limit` budget so unattended cloud inference is blocked by default and budget increases remain authority-bearing. Browser drills proved hard refresh, agency authority-panel rendering, form config save into isolated `roboticus.toml`, and provider-key save into the isolated encrypted keystore with provider status re-rendered from `config.snapshot`. | covered | Config/security snapshots and confirmed controls | Keep isolated settings write drills and shared configstate tests in release evidence. |
| Web UI | MCP management | MCP list renders from shared `mcpstate` snapshot; test and tool-refresh controls use WebSocket controls backed by shared `mcpstate` services; catalog browsing uses the runtime-owned `mcp.catalog.list` WebSocket control instead of direct dashboard registry fetches. Browser drills cover catalog browse/add-form hydration plus configured-server test/refresh feedback against isolated state. REST routes may expose the same services for external clients but must not own MCP lifecycle logic. | covered | MCP snapshot and controls | Keep configured-server browser drill and shared-service tests in release evidence. |
| Web UI | Themes | Theme selection renders; catalog install/uninstall use WebSocket controls backed by shared `themestate` services and refresh both theme and catalog snapshots. Browser proof covers install and uninstall while the catalog remains populated after snapshot refresh. REST routes may expose the same services for external clients but must not own theme mutation logic. | covered | Theme snapshots and controls | Keep isolated theme catalog browser drill and shared-service tests in release evidence. |
| Web UI | Context/turn tools/tips | Session detail uses websocket control; turn context/tools/tips/model-selection detail and turn analysis use the shared `turnstate` service through WebSocket controls. REST handlers are external adapters over the same producer, not dashboard dependencies. Seeded browser proof renders inline context footprint, model/cost metadata, and turn analysis output from isolated turn evidence. | covered | Session/turn/context snapshots and controls | Add richer tool/tip visual fixtures after release; keep current turn context and analysis drills in the gate. |
| Web UI | Workspace | Overview workspace/status surfaces render without REST fallback. | covered | Workspace snapshots/events | Add seeded-state visual drill for canvas-specific behavior if claimed. |
| Web UI | Help modal | Help is a modal trigger, not a routed page. It opens without REST, exposes contextual hint preferences, and links to the project wiki. The startup hint preference prompt is non-modal and must not intercept unrelated page controls. | covered | Local dashboard modal state | May 13 isolated browser audit opened the modal and verified the wiki link; keep modal static contract tests and non-blocking startup prompt tests. |
| CLI | Root taxonomy | Command groups are coherent product domains: runtime/operations, configuration/identity/security, agent intelligence/resources, automation/channels, administration, and help. `mechanic` owns `check` and exposes `--repair` (the retired `defrag` subcommand's DB maintenance folded in); `doctor` is an alias of `mechanic`. | covered | Cobra command grouping and contract tests | May 13 focused CLI validation: `go run . --help`, `go test ./cmd -run 'TestCLI_CommandGroups|TestCLI_SubcommandSets|TestMechanicCmd_Flags|TestUpdateCmd_SubcommandRegistration|TestFirstParty|Test.*Loopback|Test.*API' -count=1`. |
| CLI | Config/auth/keystore | Mostly local direct file/keystore operations with authority confirmation tests. | covered | Direct local services | Keep tests proving no config/provider-key API loopback. |
| CLI | Sessions/memory/metrics/admin inventory/logs/skills/agents/cron | Mostly local direct readers; logs tail configured local log files directly, capacity reports configured limits without live-health overclaim, memory consolidate/reindex use central memory services, skill reload/install/activation use shared skill state or installer paths, agent start/stop uses shared sub-agent enablement semantics, and cron run/recover mutate central scheduler state for pickup. Legacy mock-API tests are now forbidden loopback traps. | covered | Direct state producers/services | Keep local reader/service tests and first-party loopback traps in the release gate. |
| CLI | Channel probe/replay | Channel probe performs the shared configuration probe locally and explicitly does not prove outbound delivery; dead-letter replay resets persisted dead-letter rows for delivery-worker retry. | covered | Direct local application service/state | Keep copy/tests clear that probe means configured/enabled/reachable-from-config, not delivery. MCP live lifecycle remains a separate daemon-control gap, not a channel CLI gap. |
| CLI | Models benchmark/exercise | Direct provider/model path, not Roboticus API loopback. | covered | Direct services/providers | Continue benchmark formatting/telemetry work separately; no internal REST issue found. |
| CLI | Model circuit status/reset | Uses non-REST daemon-control websocket topic/control semantics to inspect and mutate the running daemon's breaker registry. | covered | Non-REST daemon-control seam backed by daemon `llm.Service.Breakers()` | Keep tests proving no `/api/**` loopback and no temporary unavailable guard. Do not fake status/reset with a fresh local service. |
| CLI | Wallet | Wallet commands read local wallet state through `walletstate` and the configured store; tests guard against wallet API loopback. | covered | Direct wallet service | May 13 focused validation included `go test ./cmd/wallet -count=1`; no production `/api/**` loopback markers remain in wallet command code. |
| CLI | Legacy mock API tests | Former mock API command tests now create forbidden loopback traps and fail if first-party commands call Roboticus HTTP routes. | covered | Test fixtures reflect direct local seams | Keep the trap tests so regressions fail loudly. |
| TUI | Launch command | Builds an in-process local runtime and creates an isolated session through the shared store. | covered | Direct local application/pipeline seam | May 13 isolated lifecycle proof created session `e60c8d2a` under `/tmp/roboticus-ui-audit-home.TjchH0`; evidence: `/tmp/roboticus-v1.1-tui-current-code-lifecycle.txt`. |
| TUI | Chat/session lifecycle | `internal/tui/app.go` delegates session creation and message send to an injected local runner; `cmd/tuicmd` routes messages through the shared pipeline with `tui` telemetry labeling. | covered | Direct local session creation, message send, thinking/final/error rendering | May 13 isolated lifecycle proof sent `Hello from isolated TUI.`, rendered thinking, logged `channel=tui`, and rendered final assistant response `Hey there! How can I assist you today?`; evidence: `/tmp/roboticus-v1.1-tui-current-code-lifecycle.txt`. |
| TUI | Error/terminal failure visibility | Pipeline user-visible failure messages are surfaced as TUI content from the `framework` role instead of silent death or assistant prose. | covered | Framework terminal-failure events rendered in TUI | May 13 isolated failure proof used missing local model `ollama/roboticus-missing-tui-smoke:latest` and rendered `framework: Error: model failed before producing a verified answer. Nothing further was completed.` Evidence: `/tmp/roboticus-v1.1-tui-terminal-failure.txt`. |

## May 13 WebSocket Control-Seam Reconciliation

The earlier UI screenshots exposed a real release risk: visible Web UI controls
were present while some pages still depended on blocked same-origin REST
fallbacks or had no implemented control seam. The current code now has focused
unit evidence for the backend control seams below. These tests prove the
dashboard controls delegate to shared domain services through websocket control
commands; they do not replace browser visual drills for layout, disabled-copy,
or click wiring.

Command:

```sh
go test ./internal/api ./cmd -run 'TestArchitecture_FirstPartySurfacesDoNotUseRoboticusAPILoopback|TestDashboard_InternalAPILoopbackIsRuntimeBlocked|TestFirstPartyCLIAndTUIDoNotUseRoboticusAPILoopback|TestFirstPartyUIFunctionalityAuditCoversCLIAndTUI|TestFirstPartyUIFunctionalityAuditCoversDashboardPages' -count=1
go test ./internal/api -run 'TestWebSocketControl_(SkillMutationsUseCentralService|SkillSourceControlsUseConfinedSkillState|SubagentLifecycleUsesCentralService|CronLifecycleUsesSharedProducers|CronRunUsesWorkerLifecycle|DeadLetterReplayUsesCentralService|MCPControlsUseCentralServices|ThemeCatalogControlsUseCentralService|SessionLifecycleUsesSharedProducers|AgentMessageUsesDashboardPreset)' -count=1
go test ./internal/api -run 'TestWebSocketControl_(TurnFeedbackUsesSessionState|TurnAnalyzeUsesTurnState|TurnDetailUsesTurnState|RecommendationsGenerateUsesStatsState|ServiceTaskTransitionUsesWalletState)' -count=1
```

Result: all focused command sets passed on commit `88be5031`.

Covered control seams:

- Skill install, update, activate, toggle, delete, source read, and source
  update use shared skill state/services.
- Subagent create, update, toggle, and delete use shared agent state.
- Cron create, update, delete, and run use shared scheduler state and pipeline
  worker lifecycle.
- Dead-letter replay uses central channel delivery state.
- MCP server test and tool-refresh controls use shared MCP services.
- Theme install/uninstall controls use shared theme state.
- Session create/detail/archive and dashboard message send use shared
  session/pipeline producers.
- Turn feedback, turn analysis, and turn detail use shared session/turn state.
- Recommendation generation uses shared stats state.
- Wallet/service task transitions use shared wallet/service state.

Remaining browser-level evidence:

- Prove visible click wiring for representative controls in each page category
  against isolated state.
- Prove disabled controls use plain operator-facing language and cannot imply a
  successful mutation.
- Prove page refresh/reconnect preserves the correct topic subscriptions after
  each representative mutation.

## Required Validation

Validation must cover both transport correctness and visible functionality.

- Static scanners must fail new first-party `/api/**` dependencies in Web UI,
  CLI, and TUI code.
- Web UI same-origin REST debt must remain at zero; remaining gaps must be
  classified as websocket/topic/control gaps or explicitly disabled controls.
- Tests must reject UI code that catches blocked internal API errors and renders
  successful empty data.
- Every visible Web UI nav item must have an audit row and a functional status.
- Every CLI command family must be classified as direct local, approved
  daemon/control seam, external API client, or intentionally unavailable.
- The TUI must pass session/message lifecycle checks through its approved
  direct local application/pipeline seam and static scans must reject both REST
  loopback and browser websocket transport in TUI production code.
- Browser/manual validation must exercise every visible Web UI nav item and
  representative controls using only isolated state. Operator approval is not a
  substitute for isolation when production is running.

## Closure Queue

1. Keep the line-by-line dashboard scanner in the release gate so blocked
   internal transports cannot reappear or masquerade as successful empty UI.
2. Keep websocket topic snapshots on shared producers only; handler replay is
   forbidden for new and existing dashboard topics.
3. Replace Web UI snapshot-only transitional surfaces with domain events where
   data changes frequently: prompt performance, recommendations, observability,
   skills usage, and wallet/service tasks.
4. Implement remaining Web UI controls behind websocket control commands:
   skill mutations, subagent mutations, theme installs, recommendation
   generation, MCP test/discover, service tasks, and feedback/analyze actions.
   Websocket controls and REST routes must share domain use cases; moving a
   button from REST to websocket is not sufficient if it duplicates route-owned
   business logic.
5. Re-scan CLI command families for any new disabled or fake-local live-daemon
   controls before release. Fake local daemon-live state remains forbidden.
6. Gather isolated manual evidence for the TUI session/message direct local
   lifecycle and terminal-failure rendering.
7. Rewrite stale CLI mock-API tests so they verify direct local seams instead
   of preserving old mental models.
8. Run a full first-party surface audit: static scanners, focused unit tests,
   isolated browser pass, and manual CLI/TUI checks.

## `v1.1.0` Release Gate

`v1.1.0` is not release-ready until:

- No visible Web UI page renders the dashboard API-loopback blocker.
- No visible Web UI page silently converts blocked transport failure into an
  empty success state.
- All Web UI product callsites are websocket/topic/control backed or explicitly
  removed from the visible product surface.
- Any visible Web UI control without an implemented websocket control seam is
  explicitly disabled with user-facing language and excluded from release
  capability claims.
- CLI commands do not use Roboticus HTTP API loopback for internal behavior.
- CLI commands that remain unavailable are documented, tested, and excluded
  from release claims or implemented before release.
- TUI works through an approved direct local application/pipeline seam.
- The release evidence includes a full Web UI, CLI, and TUI audit result.
- All release evidence was gathered against isolated non-production state.
