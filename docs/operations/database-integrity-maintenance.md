# Database Integrity Maintenance

Status: `1.0.8-hotfix` architecture gate

Last updated: 2026-05-05

## Context

The May 5, 2026 hotfix investigation found live `~/.roboticus/state.db`
corruption while attempting clone-mode behavioral soaks. The live database
reported invalid pages, broken indexes, and a malformed `memory_fts` FTS5
table. A SQLite `.recover` pass preserved all cron jobs and session messages,
lost five unreadable `episodic_memory` rows, and still required rebuilding the
derived `memory_fts` index before `PRAGMA quick_check` returned `ok`.

This creates three release-critical facts:

- database state can directly affect agent recall, cron pickup, continuity, and
  behavioral soak evidence
- clone-mode release soaks are not trustworthy unless the source database is
  healthy before the clone is taken
- development/release tests must not exercise the same `state.db` that backs
  the operator's normal local Roboticus installation

## Current Failure Mode

The runtime already has a reactive repair seam for corruption confined to
derived tables such as `memory_fts`, traces, diagnostics, and exercise results.
That seam is useful but insufficient:

- it only runs after an operation surfaces `database disk image is malformed`
- it does not take periodic verified backups
- it does not make integrity status part of the maintenance heartbeat
- it backs up damaged files after damage is detected, not known-good snapshots
- it does not checkpoint or snapshot the WAL as a first-class maintenance act

The likely contributing pattern is not one single root cause yet. The strongest
evidence so far is a combination of high-frequency background memory curation,
WAL-mode sidecars, long-running daemon writes, and development/release harness
operations that historically treated the local install database as test state.
Direct copying of `state.db` without using SQLite backup semantics can produce
inconsistent snapshots; restoring a snapshot over a live WAL database can
corrupt the operator's installation outright.

## Architectural Decision

Database survivability is a maintenance responsibility owned by the daemon
maintenance heartbeat and storage layer, not by release scripts, soak scripts,
or ad hoc operator commands.

The storage layer owns:

- `quick_check` / `integrity_check` execution
- SQLite-native snapshot creation
- backup verification before a backup is retained as good evidence
- derived-structure repair when corruption is confined to rebuildable objects
- retention pruning of database snapshots

The daemon maintenance heartbeat owns:

- cadence
- routing of maintenance results into logs/telemetry
- honoring backup configuration
- keeping backup and integrity work out of connector paths

Release and soak tooling may require a healthy source database, but must not be
the only place that discovers corruption.

Development and release behavior soaks must use isolated disposable state.
`~/.roboticus` is production/local-install state even on a developer machine.
Tests may read production state only through the
[isolated test instance contract](isolated-test-instance.md): validate
production read-only, create a SQLite-safe archive outside production, and run
tests from a hydrated or fresh non-production home. Tests must not use,
seed, cache-clear, restore, or otherwise mutate `~/.roboticus/state.db`.

The same boundary applies to daemon/service control-plane state. Tests must not
write real LaunchAgent, systemd, Windows Service, pid-file, or operator log
artifacts for the local installation. Service lifecycle tests should render or
install only into temporary paths, and production install code must refuse Go
test binaries or explicit config paths that do not exist.

## Maintenance Contract

Built-in maintenance must provide:

| Obligation | Mechanism | Failure handling |
|------------|-----------|------------------|
| Integrity probe | Periodic `PRAGMA quick_check`; optional full `integrity_check` for diagnostics | Emit error telemetry; do not hide corruption behind successful maintenance |
| Verified backup | SQLite-native `VACUUM INTO` or backup API snapshot into `~/.roboticus/backups/database/` | Delete or quarantine failed snapshots; never mark unverified backup healthy |
| WAL safety | Snapshot through SQLite connection instead of raw file copy | Avoid inconsistent `state.db`/`-wal`/`-shm` triples |
| Derived repair | Rebuild only known derived structures after quick-check evidence maps damage to repairable objects; the maintenance heartbeat must use this same DB-owned seam after a failed quick-check | Stop at `needs_manual_action` for authoritative table/index corruption; do not keep failing heartbeat tasks when repairable derived damage can be rebuilt centrally |
| Retention | Prune by age and count | Keep newest verified backups even when age pruning applies |
| Release evidence | Soak managed modes use hydrated or fresh isolated homes created by the test-instance mechanic; external mode requires explicit disposable-server opt-in | Block release evidence collection when the harness would touch the local install DB |

## RCA Path

The corruption investigation should preserve the following evidence whenever it
recurs:

- `PRAGMA quick_check` output
- `PRAGMA integrity_check` output when feasible
- affected rootpage/object mapping from `sqlite_master`
- WAL/SHM file sizes
- last successful verified backup timestamp
- recent maintenance, memory curation, cron, and shutdown logs
- whether the failing reader used SQLite backup semantics or raw file copy

The current case cannot prove a single initiating event after the fact. The
defensible conclusion is that Roboticus lacked proactive database survivability
controls, so the system discovered corruption only when release soaks tried to
clone live state.

## `1.0.8` Hotfix Requirement

Before release evidence is accepted:

- live `state.db` must pass `quick_check` for operator health, but release
  behavior soaks must not run against it
- a verified database snapshot must exist after any repaired operator database
  is installed
- managed behavior soaks must use isolated disposable state and must refuse to
  restore or mutate the local install database
- maintenance must include periodic integrity checks and verified backups
- the release notes must mention the final successful soak scorecard and the
  database integrity state used for that run
