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
| Runtime fetch guard | any same-origin `/api/**` fetch from dashboard code | `TestDashboard_InternalAPIBlockerHasNoBypassTransport` proves the blocker is installed before API helpers and rejects bypass transports. |
| Overview agent/status/health | `/api/agent/status`, `/api/health` | `TestDashboard_InternalMutationsUseWebSocketControlNotREST` rejects overview polling and requires `agent.status` snapshot/event use. |
| Overview sessions/workspace | `/api/sessions`, `/api/workspace/state` | `TestDashboard_InternalMutationsUseWebSocketControlNotREST` rejects overview polling and requires snapshot/event-backed data. |
| Overview skills/plugins/channels/wallet | `/api/skills`, `/api/plugins`, `/api/channels/status`, `/api/wallet/balance`, `/api/wallet/address` | `TestDashboard_InternalMutationsUseWebSocketControlNotREST` rejects the old polling surfaces and requires the corresponding snapshot caches. |
| Overview stats | `/api/stats/cache`, `/api/stats/costs`, `/api/stats/timeseries`, `/api/stats/throttle` | `TestDashboard_InternalMutationsUseWebSocketControlNotREST` rejects overview stat polling and requires `stats.snapshot`. |
| Overview breakers | `/api/breaker/status` | `TestDashboard_InternalMutationsUseWebSocketControlNotREST` rejects overview breaker polling and requires `breakers.snapshot`. |
| Scheduler controls | `/api/cron/jobs`, `/api/cron/jobs/{id}` | `TestDashboard_InternalMutationsUseWebSocketControlNotREST` rejects scheduler REST mutations and requires `cron.*` control commands. |
| Model roster control | `/api/roster/{agent}/model` | `TestDashboard_InternalMutationsUseWebSocketControlNotREST` rejects the old mutation path and requires `roster.model.patch`. |
| Plugin install control | `/api/plugins/catalog/install` | `TestDashboard_InternalMutationsUseWebSocketControlNotREST` rejects install REST mutation and requires `plugin.catalog.install`. |
| Skills reload/control | `/api/skills/reload`, `/api/skills/catalog/install`, `/api/skills/catalog/activate` | `TestDashboard_InternalMutationsUseWebSocketControlNotREST` rejects the old mutation paths and requires `skills.reload`. |
| Memory panels | `/api/stats/memory-analytics`, `/api/memory/working`, `/api/memory/semantic`, `/api/memory/episodic`, `/api/memory/search` | `TestDashboard_InternalMutationsUseWebSocketControlNotREST` rejects memory REST reads/search and requires `memory.snapshot`. |
| Agent roster reads | `/api/roster`, `/api/subagents` | `TestDashboard_InternalMutationsUseWebSocketControlNotREST` rejects roster/subagent REST reads and requires `roster.snapshot` and `subagents.snapshot`. |

## Remaining Dashboard REST Debt

`TestDashboard_RemainingInternalAPICallsAreExplicitlyValidated` scans
`internal/api/dashboard_spa.html` for `api('/api...')` and
`fetchWithFallback('/api...')`. Every remaining callsite must match that test's
explicit allowlist. This does not make those calls acceptable architecture; it
prevents unclassified drift while each family is moved to webchannels or shared
producers.

| Surface family | Current API dependency | Required closure |
| --- | --- | --- |
| Skills detail/editor | `/api/skills/catalog`, `/api/skills/{id}`, `/api/skills/{id}/toggle` | Move catalog/detail/editor/delete/toggle to skill producers and WebSocket controls; emit skill changed events after mutation. |
| Prompt performance | `/api/stats/costs`, `/api/stats/transactions`, `/api/stats/capacity`, `/api/models/selections` | Add prompt-performance snapshot producer and push model/cost/selection events after inference or routing updates. |
| Metrics/observability | `/api/sessions`, `/api/observability/*`, `/api/traces/*`, `/api/models/*`, `/api/routing/breakers`, `/api/recommendations*` | Add observability/routing/recommendation producers; use trace/model/recommendation events for live updates and snapshots for detail hydration. |
| MCP management | `/api/mcp/servers`, `/api/mcp/servers/{name}/test`, `/api/runtime/mcp/clients/{name}/discover` | Add MCP snapshot and WebSocket controls for test/discover; emit MCP server changed events. |
| Wallet services | `/api/stats/transactions`, `/api/services/swaps`, `/api/services/tax-payouts` | Extend wallet/services snapshots and emit transaction/service lifecycle events. |
| Agents/subagents controls | `/api/subagents*`, `/api/config` | Move subagent mutations and config-backed modal data to shared producers and WebSocket controls; emit roster/subagent changed events. |
| Settings/config/keystore/provider keys | `/api/config*`, `/api/keystore/*`, `/api/providers/*/key` | Move settings reads to config snapshots and all authority-bearing writes to confirmed WebSocket controls; emit config/security changed events after confirmed mutation. |
| Channel test | `/api/channels/{name}/test` | Move to a channel WebSocket control backed by shared channel services; emit channel test/result events. |
| Theme catalog install/uninstall | `/api/themes/catalog/install`, `/api/themes/catalog/uninstall` | Move to theme WebSocket controls backed by `themestate`; emit theme catalog changed events. |
| Turn feedback/context actions | `/api/turns/*`, `/api/sessions/*` | Add session/turn snapshots and feedback/analyze controls; emit turn/session changed events after writes or new analysis. |

## Release Gate

Before `v1.1.0` release readiness, the remaining REST debt table must be empty
or each retained item must be reclassified as an external-client-only API path
that the dashboard no longer calls. The scanner test should remain after cleanup
with an empty allowlist so any new dashboard REST dependency fails immediately.
