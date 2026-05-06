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

This creates two release-critical facts:

- database state can directly affect agent recall, cron pickup, continuity, and
  behavioral soak evidence
- clone-mode release soaks are not trustworthy unless the source database is
  healthy before the clone is taken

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
WAL-mode sidecars, long-running daemon writes, and external clone/copy
operations that historically copied database files directly. Direct copying of
`state.db` without using SQLite backup semantics can produce inconsistent
snapshots; it can also hide live corruption until a later reader exercises the
affected page or derived index.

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

## Maintenance Contract

Built-in maintenance must provide:

| Obligation | Mechanism | Failure handling |
|------------|-----------|------------------|
| Integrity probe | Periodic `PRAGMA quick_check`; optional full `integrity_check` for diagnostics | Emit error telemetry; do not hide corruption behind successful maintenance |
| Verified backup | SQLite-native `VACUUM INTO` or backup API snapshot into `~/.roboticus/backups/database/` | Delete or quarantine failed snapshots; never mark unverified backup healthy |
| WAL safety | Snapshot through SQLite connection instead of raw file copy | Avoid inconsistent `state.db`/`-wal`/`-shm` triples |
| Derived repair | Rebuild only known derived structures after quick-check evidence maps damage to repairable objects | Stop at `needs_manual_action` for authoritative table/index corruption |
| Retention | Prune by age and count | Keep newest verified backups even when age pruning applies |
| Release evidence | Soak clone source must pass quick-check before clone | Block release evidence collection on unhealthy source DB |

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

- live `state.db` must pass `quick_check`
- a verified database snapshot must exist after the repaired database is
  installed
- clone-mode behavior soaks must refuse to clone an unhealthy source database
- maintenance must include periodic integrity checks and verified backups
- the release notes must mention the final successful soak scorecard and the
  database integrity state used for that run
