# Health Checks

Roboticus has **no external health-monitor script** — health is a first-party surface of
the binary and daemon. (An earlier version of this doc described an `hourly_health_monitor.py`
with JSON result files; no such script or files exist in the repo.)

## Commands

- **`roboticus health [platform]`** — one-shot host + runtime health report (hardware
  assessment, bundled chat/embedder sidecars, provider reachability, disk/RAM). The
  optional `platform` argument scopes platform-specific checks.
- **`roboticus mechanic check`** — the mechanic's read-only diagnostic pass across its
  domains (database integrity, config, workspace, skills/plugins, security, plus GPU-binary
  and llama.cpp host-tuning assessment). Reports findings without changing anything.
- **`roboticus mechanic repair`** — applies the deterministic repairs the check surfaces
  (VACUUM + integrity check, config-repair, stale updater-sidecar cleanup, on-demand
  GPU-binary provisioning, …), with `.bak` reversal on the risky ones.

## Automated

The daemon runs periodic self-checks on its heartbeat
(`internal/daemon/daemon_heartbeats.go`); findings are recorded to the runtime
diagnostics (queryable via `roboticus traces` / the dashboard Metrics page), not to
external JSON files.

## See also

- [database-integrity-maintenance.md](database-integrity-maintenance.md) — DB integrity,
  verified backups, and corruption-recovery contract.
- [../wiki/Mechanic-Maintenance-And-Repair.md](../wiki/Mechanic-Maintenance-And-Repair.md)
  — the mechanic's full domain model and risk tiers.
