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
- Commands that intentionally control a live daemon may retain API calls only
  as a documented temporary exception with a removal path.
- New CLI features must not add `cmdutil.API*` calls without an architecture
  note and regression coverage.

## Current Findings

| Area | API loopback currently present | v1.0.8 disposition |
| --- | --- | --- |
| `cmd/models` exercise/rescore/diagnostics/reset/list | Removed from the release-critical benchmark and local scorecard paths; Ollama `/api/tags` is provider runtime probing, not Roboticus API loopback. Local scorecard reads suppress framework logs so operator tables are not interleaved with DB/open telemetry. Direct exercise uses the benchmark connector label and materializes model override / no-escalate controls into every ReAct inference request, including reflection and continuation. | Closed for benchmark blocker. Keep tests that ban `/api/agent/message`, `/api/models/exercise/rescore`, `/api/models/routing-diagnostics`, and `/api/models/reset`, tests that protect benchmark channel labeling, and tests that ensure benchmark target identity is preserved across post-tool reflection. |
| `cmd/configcmd`, `cmd/updatecmd`, `cmd/wallet` | Tests already assert no Roboticus API loopback for critical config/update/wallet paths. | Closed for current release scope. |
| `cmd/admin` metrics/logs/roster/subagents | DB-backed stats, roster, and subagent inventory use local readers; logs and capacity remain API/live-daemon paths. | Partially closed. `admin stats` aggregates local costs/cache/efficiency state, while `admin roster` and `admin subagents` read the shared DB-backed agent registry projection. Capacity and log streaming remain daemon-live surfaces until explicit non-API control/read seams exist. |
| `cmd/agent status` | API loopback removed. | Closed for local snapshot. `roboticus status` reads config plus DB-backed session, skill, cron, cache, wallet, provider, and channel summaries from local state. Live uptime/breaker/process truth is reported as `unknown` instead of fetched through `/api/**`; a future explicit daemon-status/control command may own live probes. |
| `cmd/agent sessions` | Read-side, create, and delete use local session state/repositories. Nickname backfill still uses API. | Partially closed. Session list/show/export/create/delete are DB-backed operations and must not use `/api/sessions*`. Nickname backfill remains a temporary daemon-control exception because it can require live model-backed generation. |
| `cmd/agent memory` | Read/search/analytics loopback removed. Curation/reindex still use API. | Partially closed. Working/episodic/semantic reads, search, and stats now use the configured local store directly. Live curation/reindex remain temporary daemon-control exceptions until mechanic owns safe local repair and memory-curation execution has a non-API control seam. |
| `cmd/agent agents` | Start/stop uses API; list loopback removed. | Partially closed. `roboticus agents list` reads the shared DB-backed agent registry producer directly from the configured local store. Start/stop remain temporary daemon-control actions until a secure non-API live-control seam exists. |
| `cmd/skills` and `cmd/skills plugins` | Skill read-side loopback removed for loaded skills and local skill catalog views. Plugin read-side loopback removed for installed plugin list/detail views. Plugin live-control and skill install/reload/activate still use API. | Partially closed. `skills list`, `skills show`, `skills catalog`, `skills catalog-list`, and `skills export` read the configured local store through `internal/skillstate`. `skills plugins list/info` builds the same configured manifest registry used by the daemon through `internal/pluginstate`, so installed plugin inspection does not depend on `/api/plugins`. Skill reload/install/activate and plugin install/enable/disable/uninstall remain documented runtime-control exceptions until a secure non-API control seam exists. |
| `cmd/channels` and `cmd/channels mcp` | Channel status/health and dead-letter reads use local config/DB state. Test/replay and MCP control still use API. | Partially closed. `channels list`, `channels health`, and `channels dead-letter` read through `internal/channelstate` instead of `/api/channels/status` or `/api/channels/dead-letter`. `channels test`, dead-letter replay, and MCP lifecycle operations remain live-control exceptions until secure non-API control seams exist. |
| `cmd/schedule` | Cron list/history/create/delete use local scheduler state/repositories. Run/recover still use API. | Partially closed. Persisted scheduler read/write operations are DB-backed and must not use `/api/cron/jobs*`. `run now` and recovery remain temporary daemon-control exceptions because they execute live jobs. |
| `cmd/models circuit` | Breaker status/reset uses API. | Open. Breaker state is live daemon state today; needs a daemon-control producer or explicit live-only command semantics. |

## Release Gate

For v1.0.8, the release blocker is closed only when:

1. `cmd/models` benchmark paths remain free of Roboticus API loopback.
   Direct benchmark requests must also bypass live routing circuit-breaker
   state and must not mutate those breakers while measuring a named
   provider/model.
2. Remaining loopback users are captured in this audit with a disposition.
3. Any loopback retained for v1.0.8 is either live-daemon control by nature or
   has a documented removal path.
4. New regressions prevent reintroducing loopback into benchmark, config,
   update, wallet, and model scorecard paths.

Full elimination across all CLI families is larger than one release blocker
and should proceed by extracting shared producers one area at a time.
