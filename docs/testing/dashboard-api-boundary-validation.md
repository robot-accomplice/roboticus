# Dashboard API Boundary Validation

## Purpose

The dashboard is a Roboticus-owned product surface. It must not use
externally-addressable `/api/**` routes as its internal transport. The permitted
dashboard transports are WebSocket domain events, WebSocket topic snapshots,
WebSocket control commands, and shared producer/service seams owned outside the
dashboard.

Event-driven updates are preferred wherever possible. Topic snapshots are valid
for initial hydration, reconnect/resync, and intentionally low-frequency/static
views. A snapshot-only migration is acceptable as an intermediate step away from
REST polling, but release-ready dynamic surfaces should publish domain events and
use snapshots only to recover state.

Page-topic subscriptions must be idempotent. A page render may subscribe to its
required snapshot topics, and a snapshot handler may re-render the current page,
but re-rendering the same page must not unsubscribe/resubscribe identical topics
and request another initial snapshot. That loop detaches controls, makes clicks
appear dead, and hides the real websocket state from the user.

Idempotence must not mean "assume subscribed before the socket is open." The
dashboard tracks desired page topics separately from active websocket
subscriptions. Hard refresh and reconnect paths must force a real subscribe for
the current desired topics after the websocket opens.

This document is the validation ledger for dashboard surfaces that previously
depended on REST API calls. It is intentionally stricter than a migration plan:
every migrated family needs a regression check, and every remaining REST
callsite is release debt until moved or explicitly removed.

This ledger is not the complete first-party UI release gate. The broader Web
UI, CLI, and TUI functionality gate lives in
[first-party-ui-functionality-audit.md](first-party-ui-functionality-audit.md).
That audit owns visible surface functionality, production-state isolation, and
the disposition of CLI/TUI seams. This document owns the dashboard transport
boundary ledger.

## Validated Migrated Surfaces

| Surface family | Former API dependency | Required validation |
| --- | --- | --- |
| WebSocket bootstrap | `/api/ws-ticket` | `TestDashboard_InternalAPILoopbackIsRuntimeBlocked` rejects ticket-based WebSocket bootstrap. |
| Runtime fetch guard | any same-origin `/api/**` fetch from dashboard code | `TestDashboard_InternalAPIBlockerHasNoBypassTransport` proves the blocker is installed, internal API helpers do not exist, and bypass transports are rejected. |
| Overview agent/status/health | `/api/agent/status`, `/api/health` | `TestDashboard_InternalMutationsUseWebSocketControlNotREST` rejects overview polling and requires `agent.status` snapshot/event use. |
| Overview sessions/workspace | `/api/sessions`, `/api/workspace/state` | `TestDashboard_InternalMutationsUseWebSocketControlNotREST` rejects overview polling and requires snapshot/event-backed data. |
| Overview skills/plugins/channels/wallet | `/api/skills`, `/api/plugins`, `/api/channels/status`, `/api/wallet/balance`, `/api/wallet/address` | `TestDashboard_InternalMutationsUseWebSocketControlNotREST` rejects the old polling surfaces and requires the corresponding snapshot caches. |
| Overview stats | `/api/stats/cache`, `/api/stats/costs`, `/api/stats/timeseries`, `/api/stats/throttle`, `/api/stats/transactions`, `/api/stats/efficiency`, `/api/stats/capacity` | `TestDashboard_InternalMutationsUseWebSocketControlNotREST` rejects overview stat polling and requires `stats.snapshot`; `TestBuildTopicSnapshots_StatsDoesNotReplayDBBackedStatsHandlers` pins transactions, efficiency, and capacity to shared `statsstate` producers. |
| Overview breakers | `/api/breaker/status`, `/api/routing/breakers` | `TestDashboard_InternalMutationsUseWebSocketControlNotREST` rejects overview breaker polling and requires `breakers.snapshot`; routing breaker rows are pinned to shared `breakerstate` producers. |
| Scheduler controls | `/api/cron/jobs`, `/api/cron/jobs/{id}` | `TestDashboard_InternalMutationsUseWebSocketControlNotREST` rejects scheduler REST mutations and requires `cron.*` control commands. |
| Model roster control | `/api/roster/{agent}/model` | `TestDashboard_InternalMutationsUseWebSocketControlNotREST` rejects the old mutation path and requires `roster.model.patch`. |
| Plugin install control | `/api/plugins/catalog/install` | `TestDashboard_InternalMutationsUseWebSocketControlNotREST` rejects install REST mutation and requires `plugin.catalog.install`. |
| Skills reload/control | `/api/skills/reload`, `/api/skills/catalog/install`, `/api/skills/catalog/activate` | `TestDashboard_InternalMutationsUseWebSocketControlNotREST` rejects the old mutation paths and requires `skills.reload`. |
| Memory panels | `/api/stats/memory-analytics`, `/api/memory/working`, `/api/memory/semantic`, `/api/memory/episodic`, `/api/memory/search` | `TestDashboard_InternalMutationsUseWebSocketControlNotREST` rejects memory REST reads/search and requires `memory.snapshot`. |
| Agent roster reads | `/api/roster`, `/api/subagents` | `TestDashboard_InternalMutationsUseWebSocketControlNotREST` rejects roster/subagent REST reads and requires `roster.snapshot` and `subagents.snapshot`. |
| Embedder provisioning | `/api/models/provision-embedder` | `TestDashboard_RemainingInternalAPICallsAreExplicitlyValidated` rejects the direct provision fetch and requires the `models.provision-embedder` WebSocket control. |

## Remaining Dashboard REST Debt

`TestDashboard_RemainingInternalAPICallsAreExplicitlyValidated` scans
`internal/api/dashboard_spa.html` for `api('/api...')` and
`fetchWithFallback('/api...')`. Every remaining callsite must match that test's
explicit allowlist. This does not make those calls acceptable architecture; it
prevents unclassified drift while each family is moved to webchannels or shared
producers.

| Surface family | Current API dependency | Required closure |
| --- | --- | --- |
As of the line-by-line dashboard pass, no dashboard product path may retain a
same-origin `/api/**` dependency. Remaining work is tracked as WebSocket topic
or control gaps, not as allowed REST debt.

| Surface family | Current dashboard state | Required closure |
| --- | --- | --- |
| Skills detail/editor | Installed and catalog views hydrate from `skills.snapshot`; edit/delete/toggle are explicitly disabled. | Add skill edit/delete/toggle WebSocket controls backed by shared skill services; emit skill changed events after mutation. |
| Prompt performance | Reads `stats.snapshot` fields for cost, capacity, selections, exercise runs, and exercise scorecards; model-selection and recommendation rows are pinned to shared `statsstate` producers. Model-selection and model-shift events must invalidate cached stats/routing snapshots and request fresh `stats` and `routing` topic state before re-rendering the page. Benchmark exercise writers must publish `stats.changed`, and the dashboard must invalidate `stats.snapshot` cache and request fresh `stats` topic state before re-rendering prompt-performance views. | Keep prompt-performance state on `stats.snapshot`/`routing.snapshot`; add richer per-prompt visual progress after release if needed. |
| Metrics/observability | Session and trace tables hydrate from `sessions.snapshot` and `traces.snapshot`; trace waterfall/detail renders from parsed stages in `traces.snapshot`; selectors use timestamp/topic labels instead of primary ID fragments. | Add richer diagnostics and turn-analysis producers where needed; do not reintroduce REST fallback for trace detail. |
| MCP management | MCP server list hydrates from `mcp.snapshot`; server test/tool-refresh controls use WebSocket controls backed by `mcpstate`; catalog browsing uses the operator-triggered `mcp.catalog.list` WebSocket control, not browser-side registry fetches. | Browser evidence covers runtime-owned catalog browse, add-form hydration, configured-server save, and configured-server test/refresh feedback from isolated fixtures. |
| Wallet services | Wallet/service panels hydrate from `wallet.snapshot`, `services.snapshot`, and `stats.snapshot`; revenue task mutations use `service_task.transition` WebSocket controls backed by `walletstate`, and payment/failure evidence is persisted by the shared service-task transition path. | Keep service-task transition notification/snapshot tests and add browser evidence for visible task-status refresh before release ceremony. |
| Agents/subagents controls | Roster/subagent reads hydrate from snapshots; subagent create/update/toggle/delete are explicitly disabled. | Add subagent lifecycle WebSocket controls backed by agent-state services; emit roster/subagent changed events. |
| Settings/config/keystore/provider keys | Settings hydrate from normalized `config.snapshot`; config patch/raw update, provider key set/delete, breaker reset, and agency/autonomy controls use confirmed WebSocket controls. Provider key status enrichment must be owned by shared `configstate` producers so REST and WebSocket adapters cannot disagree. | Keep authority-bearing agency/autonomy changes isolated to the agency control seam; add any missing settings controls only through websocket control commands. |
| Channel test/dead-letter replay | Channel/dead-letter reads hydrate from `channels.snapshot`; channel tests use `channel.test` WebSocket control backed by shared channel services; dead-letter replay remains disabled. | Add dead-letter replay WebSocket control backed by shared channel services; emit result events. |
| Theme catalog install/uninstall | Theme catalog install/uninstall use WebSocket controls backed by `themestate`, and catalog rendering waits for the required `skills.snapshot` before showing theme catalog state. | Keep theme install/uninstall browser drill and shared-service control tests in release evidence. |
| Turn feedback/context actions | Session detail uses `sessions.detail`; context detail fallbacks are explicit; feedback/analyze controls are disabled where no seam exists. | Add feedback/analyze controls and turn-context detail producers; emit turn/session changed events after writes or analysis. |
| First-party confirmation/input UX | Destructive, unsafe, or data-collecting dashboard actions use dashboard-owned dialog helpers, not native `window.confirm` or `window.prompt`, so operator confirmation stays visible, non-blocking, recoverable after websocket reconnect, and testable through the same first-party UI surface. | Keep static no-native-dialog guards and browser drills for representative destructive and data-entry controls. |

## Release Gate

Before `v1.1.0` release readiness, same-origin REST debt must remain at zero.
`TestDashboard_RemainingInternalAPICallsAreExplicitlyValidated` must fail on
any dashboard product line that calls `/api/**`, `api(`, `XMLHttpRequest`,
`EventSource`, or `sendBeacon`. The only classified network lines are the
runtime fetch blocker and the websocket connection. Registry/catalog reads must
be owned by runtime services or explicit WebSocket controls, not browser-side
product fetches.

## Line-By-Line Review Protocol

Dashboard migration work is not complete until `internal/api/dashboard_spa.html`
has been reviewed by static inventory, not by visible panels alone.

For every occurrence of `/api`, `api(`, `fetch(`, `XMLHttpRequest`,
`EventSource`, `sendBeacon`, or `WebSocket`, classify the line as one of:

- Runtime blocker or transport bootstrap guard.
- External registry/network call that is not a Roboticus same-origin API.
- WebSocket connection/control/topic usage.
- Defect requiring migration or explicit disabling.

Any same-origin Roboticus API call from dashboard product code is a defect.
Read defects must move to topic snapshots or shared producers. Mutation defects
must move to WebSocket controls backed by connector-agnostic services, or the
visible control must be disabled with explicit user-facing language until that
control seam exists.
