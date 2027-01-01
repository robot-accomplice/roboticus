# CLI/API Boundary Audit

## Purpose

This audit tracks CLI commands that still loop back through `/api/**`.
Roboticus treats `/api/**` as an externally permissioned integration surface,
not an internal application bus. Normal CLI, dashboard, mechanic, benchmark,
upgrade, and local repair flows should use in-process services or shared
producers unless no secure alternative exists.

This document is the command-level CLI subset of the broader application audit
in `docs/testing/application-api-boundary-audit.md`.

## v1.0.8 Rule

- Release-critical measurement paths must not use API loopback.
- Operator-facing read/report commands should prefer direct store/service
  access when the daemon is not required for live state.
- Commands that intentionally control live daemon-only state must use a
  non-REST daemon-control seam. A fresh in-process CLI runtime is not a valid
  substitute for daemon-live state because it would inspect or mutate the wrong
  service instance.
- New CLI features must not add `cmdutil.API*` calls without an architecture
  note and regression coverage.

## Current Findings

| Area | API loopback currently present | v1.0.8 disposition |
| --- | --- | --- |
| `cmd/models` exercise/rescore/diagnostics/reset/list | Removed from the release-critical benchmark and local scorecard paths; Ollama `/api/tags` is provider runtime probing, not Roboticus API loopback. Local scorecard reads suppress framework logs so operator tables are not interleaved with DB/open telemetry. Direct exercise uses the benchmark connector label and materializes model override / no-escalate controls into every ReAct inference request, including reflection and continuation. | Closed for benchmark blocker. Keep tests that ban `/api/agent/message`, `/api/models/exercise/rescore`, `/api/models/routing-diagnostics`, and `/api/models/reset`, tests that protect benchmark channel labeling, and tests that ensure benchmark target identity is preserved across post-tool reflection. |
| `cmd/configcmd`, `cmd/updatecmd`, `cmd/wallet` | Tests already assert no Roboticus API loopback for critical config/update/wallet paths. | Closed for current release scope. |
| `cmd/admin` metrics/logs/roster/subagents | DB-backed stats, roster, and subagent inventory use local readers; logs and capacity remain API/live-daemon paths. | Partially closed. `admin stats` aggregates local costs/cache/efficiency state, while `admin roster` and `admin subagents` read the shared DB-backed agent registry projection. Capacity and log streaming remain daemon-live surfaces until explicit non-API control/read seams exist. |
| `cmd/agent status` | API loopback removed. | Closed for local snapshot. `roboticus status` reads config plus DB-backed session, skill, cron, cache, wallet, provider, and channel summaries from local state. Live uptime/breaker/process truth is reported as `unknown` instead of fetched through `/api/**`; a future explicit daemon-status/control command may own live probes. |
| `cmd/agent sessions` | Read-side, create, delete, and nickname backfill use local session state/repositories. | Closed for current command semantics. Session list/show/export/create/delete/backfill-nicknames are DB-backed operations and must not use `/api/sessions*`. Backfill uses the same deterministic first-user-message projection as the HTTP route; live LLM nickname refinement remains pipeline-owned background enrichment, not a CLI backfill behavior. |
| `cmd/agent memory` | Read/search/analytics loopback removed. Consolidation/reindex use central memory services locally. | Partially closed. Working/episodic/semantic reads, search, stats, explicit consolidation, and index rebuild use the configured local store and shared memory service paths. Live autonomous curation remains daemon-owned. |
| `cmd/agent agents` | Start/stop/list loopback removed for sub-agent registry state. | Partially closed. `roboticus agents list` reads the shared DB-backed agent registry producer directly from the configured local store. `agents start/stop` map to sub-agent enable/disable through the shared agent repository rather than process lifecycle behavior. |
| `cmd/skills` and `cmd/skills plugins` | Skill read-side, disk reload, registry skill install, local catalog activation, plugin inventory, plugin install, and plugin policy enable/disable loopback removed. | Partially closed. `skills list`, `skills show`, `skills catalog`, `skills catalog-list`, `skills export`, `skills reload`, `skills catalog-install`, and `skills catalog-activate` read or mutate the configured local store through shared skill state/repository paths. `skills reload` reconciles disk files into DB state; it does not claim to refresh a separate running daemon's in-memory matcher. `skills plugins list/info` builds the same configured manifest registry used by the daemon through `internal/pluginstate`, so installed plugin inspection does not depend on `/api/plugins`. `skills plugins enable/disable` mutate the durable `plugins.deny` config policy consumed by the same registry constructor instead of toggling a CLI-local in-memory registry. Hot activation of a running daemon's plugin registry remains a future non-API daemon-control seam. |
| `cmd/channels` and `cmd/channels mcp` | Channel status/health, channel config probes, dead-letter reads, dead-letter replay, and MCP local diagnostics use local config/DB/runtime state. | Partially closed. `channels list`, `channels health`, `channels test`, `channels dead-letter`, and `channels replay` use `internal/channelstate`, `internal/workspacestate`, or delivery repository state instead of `/api/channels/**`. `mcp connect/test/validate-sse` run explicit local diagnostic connections through `internal/mcp`; they do not claim to mutate a separate daemon's live connection manager. `mcp disconnect` is an honest local no-op until a persistent non-API daemon-control seam exists. |
| `cmd/schedule` | Cron list/history/create/delete/run/recover use local scheduler state/repositories. | Closed for current command semantics. Persisted scheduler read/write operations are DB-backed and must not use `/api/cron/jobs*`. `run now` queues an enabled job for scheduler pickup by updating `next_run_at`; it does not execute job business logic in the CLI. Recovery clears failed/stale scheduler state for pickup. |
| `cmd/models circuit` | Breaker status/reset uses a non-REST daemon-control client over the websocket control/topic seam. | Closed for current command semantics. Provider circuit breakers are daemon-live in-memory routing health, so `status` reads the running daemon's actual breaker snapshot and `reset` invokes the daemon's central breaker reset control. Tests prove the command does not use Roboticus `/api/**` loopback and does not retain the temporary unavailable guard. |

## Release Gate

For v1.0.8, the release blocker is closed only when:

1. `cmd/models` benchmark paths remain free of Roboticus API loopback.
   Direct benchmark requests must also bypass live routing circuit-breaker
   state and must not mutate those breakers while measuring a named
   provider/model.
2. Remaining live-daemon controls are captured in this audit with a disposition
   and use no Roboticus `/api/**` loopback.
3. Any command that cannot truthfully operate without daemon-live state either
   has a non-REST daemon-control seam or fails loudly with an explicit blocker.
4. New regressions prevent reintroducing loopback into benchmark, config,
   update, wallet, and model scorecard paths.

Full elimination across all currently known CLI families is closed for the
inventoried surfaces. Future daemon-live commands must use the same explicit
non-REST daemon-control pattern instead of inventing local fake state.
