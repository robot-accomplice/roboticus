# Application API Boundary Audit

## Purpose

This audit tracks every known intra-application use of Roboticus `/api/**`
routes. API routes are external integration surfaces only. They are externally
addressable, independently permissioned integration surfaces, not an internal
application bus.

Dashboard, TUI, CLI, benchmark, mechanic, upgrade, and local repair flows should
use shared producers, repositories, in-process services, daemon-control seams, or
daemon-owned webchannels. Roboticus itself must not call its own `/api/**` routes
for internal state reads, internal mutation, dashboard controls, TUI actions,
CLI actions, benchmarking, repair, or scheduler work. Retained `/api/**` use
must be explicit and external-client-facing. Web UI, TUI, and CLI product code
have no exceptions: every Roboticus-owned call must be removed with prejudice,
not documented as tolerated debt.

Provider runtime APIs such as Ollama's `/api/tags` are not Roboticus API
loopback and are outside this audit.

## v1.0.8 Boundary Rule

- Release-critical benchmark execution must not call `/api/agent/message`.
- CLI read/report paths must not call `/api/**` when the configured local store
  or provider metadata can answer the request.
- Dashboard-private state should move through webchannels or shared in-process
  producers, not public API polling.
- API routes remain valid for external clients, debugging, and intentionally
  permissioned external integration surfaces. They are not valid internal
  invocation paths for Roboticus-owned dashboard, TUI, CLI, or daemon flows.
- Reconsidering this restriction requires a real local-control authentication
  mechanism and SSL/TLS support. Until both exist, REST mutation paths remain
  external-only even when bound to localhost.
- Any retained `/api/**` consumer in Web UI, TUI, or CLI product code is a
  release-blocking architecture violation.

## Current Findings

| Surface | Current `/api/**` use | Disposition |
| --- | --- | --- |
| `cmd/models` benchmark and scorecard paths | Benchmark exercise/warmup/rescore/diagnostics/reset/list paths have been moved off Roboticus API loopback. Direct exercise uses a local benchmark runtime and `ChannelLabel=benchmark`; no `/api/agent/message` loopback remains in the measurement path. | Closed for v1.0.8 benchmark blocker. Keep static tests that ban reintroduction. |
| CLI local read/report commands | Most config, update, wallet, status, session read/write, scheduler read/write, memory read/search/stats, skills read/export/catalog, plugin list/info, channel list/health/dead-letter, admin stats/roster/subagents, and model diagnostics paths now use local producers. | Partially closed. Detailed command-level status remains in `docs/testing/cli-api-boundary-audit.md`. |
| CLI live daemon controls | Commands that formerly used `/api/**` now either call local/shared services or return an explicit unavailable error until a non-REST local/control seam exists. | Closed for the current code path. Preserve the static test that rejects CLI REST loopback. |
| TUI (`cmd/tuicmd`, `internal/tui`) | The TUI launcher and TUI session/message commands no longer perform REST calls. They are disabled until a non-REST session/message seam exists. | Closed for the current code path. The feature remains unavailable until rebuilt on a permitted seam. |
| Dashboard SPA (`internal/api/dashboard_spa.html`) | Runtime same-origin `/api/**` fetches are blocked before the dashboard API helper is defined, websocket connection no longer depends on `/api/ws-ticket`, and authority-bearing model/plugin controls use websocket/control commands backed by shared services. Overview core, skills, plugins, channels, wallet, breakers, and overview stats reads now consume websocket snapshots. Static tests also reject bypass transports such as direct `nativeFetch`, `XMLHttpRequest`, `sendBeacon`, or `EventSource`. Legacy read call sites remain and must be removed panel-by-panel as topic snapshots and websocket controls cover each surface. Scheduler migration is tracked in `docs/plans/v1.1.0-dashboard-scheduler-websocket.md`; skills/plugins control cleanup is tracked in `docs/plans/v1.1.0-dashboard-skills-websocket.md`. | Open release debt. The blocker prevents execution, but retained product-owned Web UI REST callsites are not an acceptable final architecture. |
| Webchannel topic bridge (`internal/api/ws_topics.go`) | Workspace, scheduler, themes, skills, skills catalog, plugins, channels, config capabilities/schema/keystore status, wallet, wallet service tasks, breakers, routing breaker status, routing diagnostics, benchmark exercise summaries, overview stats, stats transactions, stats efficiency, provider capacity, model-selection, recommendation, observability trace-page, and delegation snapshots use shared producers. Some remaining topic snapshots still invoke HTTP handlers through `httptest` to avoid duplicating route semantics. | Transitional exception. This keeps payload truth aligned with routes but still treats route handlers as producers where shared producers do not yet exist. Replace remaining handler replay with shared producers called by both routes and webchannels. |
| Live behavior soak script (`scripts/run-agent-behavior-soak.py`) | The soak intentionally calls `/api/health`, `/api/sessions`, `/api/agent/message`, `/api/turns/{id}/tools`, and `/api/traces/{id}`. | Accepted test-harness exception. The soak validates the externally exposed daemon channel and should remain distinct from direct in-process unit/integration tests. |
| API route tests | Route and response-shape tests use `/api/**` paths through `httptest`. | Accepted. These are API contract tests, not intra-application loopback. |
| Documentation examples/specs | Docs list public route contracts such as memory, trace, config, and observability endpoints. | Accepted. Documentation is describing the external API surface. |

## Pinned Source Rule

`internal/api/architecture_test.go::TestArchitecture_ProductSurfacesDoNotUseInternalREST`
now pins the zero product-owned Web UI, TUI, or CLI internal API callers rule for
compiled product surfaces. Any new CLI/TUI REST helper, direct `/api/**` literal,
or `cmdutil` API wrapper is a test failure. Dashboard runtime fetches are blocked
centrally while the remaining read panels are moved to websocket topic snapshots.
`internal/api/dashboard_modularity_test.go::TestDashboard_InternalAPIBlockerHasNoBypassTransport`
keeps the dashboard blocker ahead of the API helper and rejects alternate browser
transport bypasses.
`docs/testing/dashboard-api-boundary-validation.md` is the dashboard-specific
validation ledger. It records every migrated surface family, the event-first
update preference, and the remaining explicitly validated REST debt, and
`TestDashboard_RemainingInternalAPICallsAreExplicitlyValidated` fails any new
unclassified dashboard `/api/**` callsite.

## Required Migration Order

1. Remove CLI/TUI REST clients or disable the affected commands until a
   non-REST local/control seam exists.
2. Move dashboard mutations off REST before adding or expanding operator
   controls. Model routing, plugin/skill installation, agency/autonomy,
   credential, filesystem, spending, publishing, scheduler, and destructive
   controls must use websocket/control commands or another dashboard-private
   daemon-control seam backed by shared services.
3. Extract dashboard read producers before changing UI transport. The producer
   seam must be shared by API routes and webchannels so the dashboard does not
   fork semantics.
4. Replace `ws_topics.go` handler replay with shared producers after those
   producers exist. Stats transactions, efficiency, provider capacity,
   model selections, recommendations, observability trace pages, delegation
   summaries, config capability/schema/keystore status, skills catalog,
   routing breaker status, routing diagnostics, benchmark exercise summaries,
   and wallet service task snapshots have moved first because shared state
   packages now own those projections.
5. Move TUI message/session flows onto the same internal channel/pipeline seam
   used by dashboard-private traffic.

## Release Gate

For v1.1.0, the blocking requirement is no executable internal REST connection
from Web UI, TUI, or CLI product code. APIs remain available for external clients
and API contract tests only.

The broader application boundary remains open until:

1. Dashboard read paths use dashboard-private webchannels backed by shared
   producers instead of public API polling.
2. TUI message/session flows are rebuilt on an internal channel/pipeline seam.
3. `ws_topics.go` no longer uses HTTP handlers as producers.
4. CLI live-control commands disabled in this pass are rebuilt on non-REST local/control seams.
5. Dashboard static callsite cleanup removes the inert legacy `/api/**` reads after websocket
   snapshots cover their panels.
