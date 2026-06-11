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
| TUI (`cmd/tuicmd`, `internal/tui`) | The TUI launcher and TUI session/message commands no longer perform REST calls. `cmd/tuicmd` constructs an in-process local runtime and sends messages through `pipeline.RunPipeline` with the `tui` preset; `internal/tui` depends on an injected `Runner` interface and owns terminal state only. | Closed for the current code path. Preserve the static tests that reject TUI REST loopback and the local-runner tests that prove the terminal UI does not own runtime behavior. |
| Dashboard SPA (`internal/api/dashboard_spa.html`) | Runtime same-origin `/api/**` fetches are blocked before the dashboard API helper is defined, websocket connection no longer depends on `/api/ws-ticket`, and product controls use websocket/control commands backed by shared services. Dashboard reads consume websocket snapshots/events for the validated first-party surfaces, and static tests reject same-origin `/api/**`, alternate browser transports, and native browser dialogs for product controls. Remaining dashboard work is tracked as topic/control coverage and browser evidence, not as tolerated REST debt. | Closed for internal REST loopback. Keep the first-party functionality audit open for visible-surface completion and browser drills. |
| Webchannel topic bridge (`internal/api/ws_topics.go`) | Workspace, scheduler, themes, skills, skills catalog, plugins, channels, config capabilities/schema/keystore status, wallet, wallet service tasks, breakers, routing breaker status, routing diagnostics, benchmark exercise summaries, overview stats, stats transactions, stats efficiency, provider capacity, model-selection, recommendation, observability trace-page, delegation, agent status, available models, roster, subagents, approvals, and MCP server snapshots use shared producers. | Closed for handler replay. `ws_topics.go` must not import `httptest`, build HTTP handler maps, or invoke route handlers as state producers. |
| Live behavior soak script (`scripts/run-agent-behavior-soak.py`) | The soak intentionally calls `/api/health`, `/api/sessions`, `/api/agent/message`, `/api/turns/{id}/tools`, and `/api/traces/{id}`. | Accepted test-harness exception. The soak validates the externally exposed daemon channel and should remain distinct from direct in-process unit/integration tests. |
| API route tests | Route and response-shape tests use `/api/**` paths through `httptest`. | Accepted. These are API contract tests, not intra-application loopback. |
| Documentation examples/specs | Docs list public route contracts such as memory, trace, config, and observability endpoints. | Accepted. Documentation is describing the external API surface. |

## Pinned Source Rule

`internal/api/architecture_test.go::TestArchitecture_ProductSurfacesDoNotUseInternalREST`
now pins the zero product-owned Web UI, TUI, or CLI internal API callers rule for
compiled product surfaces. Any new CLI/TUI REST helper, direct `/api/**` literal,
or `cmdutil` API wrapper is a test failure. Dashboard runtime fetches are blocked
centrally, and validated first-party dashboard state is supplied by websocket
topics/control commands backed by shared producers/services.
`internal/api/dashboard_modularity_test.go::TestDashboard_InternalAPIBlockerHasNoBypassTransport`
keeps the dashboard blocker ahead of the API helper and rejects alternate browser
transport bypasses.
`docs/testing/dashboard-api-boundary-validation.md` is the dashboard-specific
validation ledger. It records every migrated surface family, the event-first
update preference, and the remaining topic/control validation gaps, and
`TestDashboard_RemainingInternalAPICallsAreExplicitlyValidated` fails any new
unclassified dashboard `/api/**` callsite.

## Required Migration Order

1. Keep CLI/TUI product commands on local/shared services or approved
   same-process runtime seams. If a live-control command lacks an approved seam,
   disable that command with a clear operator-visible message rather than
   reintroducing `/api/**` loopback.
2. Move dashboard mutations off REST before adding or expanding operator
   controls. Model routing, plugin/skill installation, agency/autonomy,
   credential, filesystem, spending, publishing, scheduler, and destructive
   controls must use websocket/control commands or another dashboard-private
   daemon-control seam backed by shared services. The websocket command is only
   a transport seam; business logic must live in shared domain services that can
   also serve REST routes and CLI/TUI commands where those external/local
   surfaces are valid.
3. Extract dashboard read producers before changing UI transport. The producer
   seam must be shared by API routes and webchannels so the dashboard does not
   fork semantics.
4. Keep `ws_topics.go` on shared producers only. HTTP handler replay is now a
   release-blocking regression because topic snapshots have producers for the
   current dashboard state families.
5. Keep TUI message/session flows on the same-process local runtime/pipeline
   seam. The TUI may construct local runtime dependencies in-process, but it
   must not create a second business-logic path or use REST as an internal bus.

## Release Gate

For v1.1.0, the blocking requirement is no executable internal REST connection
from Web UI, TUI, or CLI product code. APIs remain available for external clients
and API contract tests only.

The broader application boundary remains open only for release-surface evidence,
not because internal REST loopback remains tolerated. Before release:

1. CLI live-control commands disabled in earlier passes are rebuilt on
   non-REST local/control seams where the product claims live control.
2. First-party UI/browser evidence proves every visible dashboard control that
   remains in the release surface.
