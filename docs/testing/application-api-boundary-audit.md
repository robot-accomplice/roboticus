# Application API Boundary Audit

## Purpose

This audit tracks every known intra-application use of Roboticus `/api/**`
routes. Roboticus treats `/api/**` as an externally addressable, independently
permissioned integration surface. It is not an internal application bus.

Dashboard, TUI, CLI, benchmark, mechanic, upgrade, and local repair flows should
use shared producers, repositories, or daemon-owned webchannels when a secure
alternative exists. Retained `/api/**` use must be explicit, temporary where
possible, and justified by the absence of a secure non-API seam.

Provider runtime APIs such as Ollama's `/api/tags` are not Roboticus API
loopback and are outside this audit.

## v1.0.8 Boundary Rule

- Release-critical benchmark execution must not call `/api/agent/message`.
- CLI read/report paths must not call `/api/**` when the configured local store
  or provider metadata can answer the request.
- Dashboard-private state should move through webchannels or shared in-process
  producers, not public API polling.
- API routes remain valid for external clients, debugging, and intentionally
  permissioned control surfaces.
- Any retained internal `/api/**` consumer must have a documented disposition
  and removal path.

## Current Findings

| Surface | Current `/api/**` use | Disposition |
| --- | --- | --- |
| `cmd/models` benchmark and scorecard paths | Benchmark exercise/warmup/rescore/diagnostics/reset/list paths have been moved off Roboticus API loopback. Direct exercise uses a local benchmark runtime and `ChannelLabel=benchmark`; no `/api/agent/message` loopback remains in the measurement path. | Closed for v1.0.8 benchmark blocker. Keep static tests that ban reintroduction. |
| CLI local read/report commands | Most config, update, wallet, status, session read/write, scheduler read/write, memory read/search/stats, skills read/export/catalog, plugin list/info, channel list/health/dead-letter, admin stats/roster/subagents, and model diagnostics paths now use local producers. | Partially closed. Detailed command-level status remains in `docs/testing/cli-api-boundary-audit.md`. |
| CLI live daemon controls | Channel test/replay, MCP connect/disconnect/test/validate, skill reload/install/activate, plugin install/enable/disable/uninstall, model breaker status/reset, agent start/stop, session nickname backfill, memory curation/reindex, log follow/capacity, and cron run/recover still call `/api/**`. | Accepted temporary exceptions for v1.0.8 only where the operation mutates or interrogates live daemon state. Each needs a daemon-control or shared runtime producer seam before full closure. |
| TUI (`cmd/tuicmd`, `internal/tui`) | TUI creates sessions through `/api/sessions` and sends messages through `/api/agent/message`. | Open architecture violation. TUI needs the same local/channel pipeline seam used by dashboard webchannels or a clearly permissioned daemon-control channel. |
| Dashboard SPA (`internal/api/dashboard_spa.html`) | The dashboard still polls many `/api/**` routes for sessions, context, agents, observability, prompt performance, settings, integrations, memory, and operational controls. | Open architecture violation. Dashboard read paths should migrate to webchannel topic snapshots backed by shared producers. Mutating controls need explicit dashboard-private command channels or intentionally permissioned API routes. |
| Webchannel topic bridge (`internal/api/ws_topics.go`) | Some topic snapshots invoke HTTP handlers through `httptest` to avoid duplicating route semantics. | Transitional exception. This keeps payload truth aligned with routes but still treats route handlers as producers. Replace with shared producers called by both routes and webchannels. |
| Live behavior soak script (`scripts/run-agent-behavior-soak.py`) | The soak intentionally calls `/api/health`, `/api/sessions`, `/api/agent/message`, `/api/turns/{id}/tools`, and `/api/traces/{id}`. | Accepted test-harness exception. The soak validates the externally exposed daemon channel and should remain distinct from direct in-process unit/integration tests. |
| API route tests | Route and response-shape tests use `/api/**` paths through `httptest`. | Accepted. These are API contract tests, not intra-application loopback. |
| Documentation examples/specs | Docs list public route contracts such as memory, trace, config, and observability endpoints. | Accepted. Documentation is describing the external API surface. |

## Pinned Source Inventory

`internal/api/architecture_test.go::TestArchitecture_ApplicationAPIBoundaryInventoryStaysExplicit`
pins the current production-source inventory below. If a file leaves the list,
the audit and test should both be reduced. If a file enters the list, the change
must either be rejected or documented with a disposition and removal path.

- `cmd/admin/logs.go`
- `cmd/admin/metrics.go`
- `cmd/agent/agents.go`
- `cmd/agent/memory.go`
- `cmd/agent/sessions.go`
- `cmd/channels/channels.go`
- `cmd/channels/mcp_cmd.go`
- `cmd/client.go`
- `cmd/models/circuit.go`
- `cmd/schedule/schedule.go`
- `cmd/skills/plugins.go`
- `cmd/skills/skills.go`
- `internal/api/dashboard_spa.html`
- `internal/api/ws_topics.go`
- `internal/tui/api_client.go`
- `internal/tui/app.go`
- `scripts/run-agent-behavior-soak.py`

## Required Migration Order

1. Keep benchmark paths closed first. They are the diagnostic-trust gate.
2. Keep CLI local-state paths closed and continue shrinking live-control
   exceptions one command family at a time.
3. Extract dashboard read producers before changing UI transport. The producer
   seam must be shared by API routes and webchannels so the dashboard does not
   fork semantics.
4. Replace `ws_topics.go` handler replay with shared producers after those
   producers exist.
5. Move TUI message/session flows onto the same internal channel/pipeline seam
   used by dashboard-private traffic.

## Release Gate

For v1.0.8, the blocking requirement is not full dashboard/TUI migration. The
blocking requirement is truthful inventory and no regression in release-critical
measurement, config, update, wallet, mechanic, and local CLI paths.

The broader application boundary remains open until:

1. Dashboard read paths use dashboard-private webchannels backed by shared
   producers instead of public API polling.
2. TUI message/session flows use an internal channel/pipeline seam instead of
   `/api/agent/message` and `/api/sessions`.
3. `ws_topics.go` no longer uses HTTP handlers as producers.
4. Live-control CLI exceptions have either secure non-API daemon-control seams
   or explicit command documentation that they are external API clients.
5. A static architecture test scans `cmd`, `internal/tui`,
   `internal/api/ws_topics.go`, and `internal/api/dashboard_spa.html` for
   prohibited internal `/api/**` consumers while allowing documented
   exceptions.
