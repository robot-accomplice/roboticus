# Isolated Test Instance Contract

Status: `v1.1.0` release-gate contract

Last updated: 2026-05-16

## Purpose

Release, soak, media, UI, CLI, TUI, and manual validation must never run against
the operator's production Roboticus home. Production state may be read only to
produce a verified snapshot archive. All tests must run from a hydrated
non-production home or from a clean fresh home created through the same test
instance mechanic.

## Hard Boundary

`~/.roboticus` is production state, even on a developer machine.

Test tooling must not:

- start a daemon or server with production config
- write, migrate, reset, run `mechanic --repair`, cache-clear, or restore
  production files
- use production pid, log, service, LaunchAgent, systemd, Windows Service, or
  runtime control-plane paths
- overwrite production from test output

Production may be opened read-only for:

- configuration inventory
- filesystem inventory
- SQLite `quick_check` / health validation
- SQLite backup-API snapshot creation
- archive creation into a non-production path

## Single Mechanic

Use `scripts/manage-roboticus-test-instance.py` for all release/test instance
state:

| Mode | Purpose |
|------|---------|
| `health` | Validate the production or source home without modifying it. |
| `archive` | Create a reusable archive from a verified source home. |
| `hydrate` | Expand an archive into a non-production test home. |
| `refresh` | Wipe a non-production test home and rehydrate it from the archive. |
| `fresh` | Create a clean non-production home for fresh-install tests. |
| `verify-provider` | Verify provider access from a non-production home through Roboticus runtime key resolution. |

Behavior soaks, manual drills, and first-party UI validation must consume a home
created by `hydrate`, `refresh`, or `fresh`. Ad hoc config-only copies are not
valid release evidence.

Every CLI command that accepts `--config` must treat that path as the single
read/write authority for the command. A release validation command that writes
configuration while `--config` points at a hydrated or fresh test home must not
fall back to `~/.roboticus/roboticus.toml` through defaults, environment
resolution, Viper state, or any other secondary path. This is a release-gate
invariant because state isolation is meaningless if a subcommand can bypass the
selected test instance.

Runtime-derived paths are part of the same boundary. When a daemon, foreground
server, TUI, media drill, soak, or CLI command starts from an explicit
non-production config, default runtime artifacts such as PID files, fallback
skill directories, keystore files, machine identity files, logs, caches, and
generated control-plane files must resolve inside the selected instance home
derived from that config. They must not fall back to `~/.roboticus` merely
because `$HOME` still points at the operator account.

The keystore is part of the hydrated instance, not a user-global side channel.
Commands and runtime services that resolve provider keys, channel tokens, or
mail credentials must open the keystore at `<instance>/keystore.enc` using the
machine identity at `<instance>/machine-id` when an explicit non-production
config selects that instance. A test run that points `--config` at
`~/.roboticus-dev/roboticus.toml` but reads `~/.roboticus/keystore.enc` or
`~/.roboticus-dev/.roboticus/keystore.enc` is invalid release evidence.

Provider access must be proven through the same runtime path that inference
uses. Do not use shell scripts that scrape `roboticus keystore get`, because
that command is intentionally status-only and never returns a secret. The
repeatable provider proof is:

```sh
scripts/manage-roboticus-test-instance.py verify-provider \
  --target ~/.roboticus-dev \
  --repo-root /path/to/roboticus \
  --provider deepseek \
  --model deepseek/deepseek-v4-pro \
  --json
```

This delegates to `roboticus keystore verify-provider`, which opens the
selected instance config, resolves keys through the runtime provider lookup
cascade, sends a minimal provider request through the LLM client, and reports
only provider/model/status evidence. A provider diagnostic that bypasses this
path is attribution evidence at most, not release-gate proof.

## Archive Semantics

The archive is a file-for-file test snapshot with SQLite-safe database handling:

- regular files, directories, permissions, and symlinks are copied into a
  staging tree
- active SQLite database files are copied with the SQLite backup API, not raw
  file copy
- WAL/SHM sidecars for active databases are not archived as authoritative state
- copied databases must pass `PRAGMA quick_check`
- unreadable non-active historical artifacts are omitted and recorded in the
  archive manifest; unreadable active runtime state fails the archive
- TOML paths under the source root are rewritten to the hydrated target root
  during hydration

This preserves the operator's meaningful configuration and credentials while
avoiding inconsistent `db`/`-wal`/`-shm` triples.

## Refresh Rule

If a test home becomes poisoned, dirty, or corrupt, delete it and run
`refresh`. Do not manually repair the test home unless the repair itself is the
subject of the test. The reusable archive is the known-good baseline.

`refresh` owns removal of the non-production target. Because release tests may
create read-only build artifacts, downloaded module caches, or installer
fixtures inside the test home, the mechanic must repair permissions on
test-owned files as needed before deleting them. A permission error inside the
test home is not a reason to fall back to production state or manual ad hoc
cleanup.

## Fresh Rule

Fresh-instance validation is still required, but it uses the same mechanic:
`fresh` creates an empty non-production home and marks it as test-owned. Fresh
tests prove install/default behavior. Hydrated tests prove realistic behavior
against operator-like state.

## Release Evidence

Every release-gate run that uses local state must record:

- source commit
- mode: `hydrate`, `refresh`, or `fresh`
- archive path and archive hash when hydrated
- hydrated test home path
- provider verification result for any cloud provider used by diagnostic soaks
- source health summary
- database quick-check result
- confirmation that production paths were not used as runtime paths

## Agency/Autonomy Drill Evidence

Agency and autonomy validation uses the same isolated instance mechanic. The
repeatable harness is:

```sh
scripts/run-agency-autonomy-drill.py --target ~/.roboticus-dev --repo-root /path/to/roboticus
```

The default drill starts a foreground daemon against the selected non-production
home, normalizes preexisting agency settings to disabled before daemon start,
applies authority-bearing agency settings through the runtime WebSocket control
seam, and records the resulting durable `agency_evaluations` row. This proves
the live daemon runtime accepted the authority change, rebound the agency
service, started the cadence loop, and made agency state visible without
touching production.

When release proof requires actual autonomous work, run the same harness with a
seeded candidate and an intentionally configured model/provider:

```sh
scripts/run-agency-autonomy-drill.py \
  --target ~/.roboticus-dev \
  --repo-root /path/to/roboticus \
  --seed-memory-candidate \
  --expect-candidate \
  --cloud-token-daily-limit 1000
```

The harness must write an evidence bundle containing daemon logs, WebSocket
control events, pre/post agency status, config copies, database agency
evaluation rows, agency decision rows, source commit, selected target home, and
an explicit production-path isolation assertion. The WebSocket config response
path must match the selected target `roboticus.toml`; writing the default
`~/.roboticus` path fails the drill. A drill that relies on a manual dashboard
click, a production daemon, or a copied config outside the managed test instance
mechanic is not release evidence.

Agency discovery and agency execution are separate release facts. Discovery may
surface many `execute_allowed` candidates from hydrated state, but the runtime
must bound execution attempts per evaluation by the configured execution cap.
Zero-budget cloud runs prove budget enforcement and operator-visible typed
failure; they do not prove autonomous work completion. Completion evidence
requires a bounded non-production run where at least one approved candidate
reaches the canonical pipeline and either executes or returns a concrete typed
blocker.
