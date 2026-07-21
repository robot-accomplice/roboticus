# Release And Maintenance

Roboticus releases are gated by tests, lint, architecture checks, smoke checks,
soaks, and release evidence. Hotfixes and feature releases follow SemVer:

- Patch releases fix the current minor line.
- Minor releases carry feature work.
- Release notes must match what was actually validated.

## Local State Isolation

Development tests must not use the same database that runs the operator's local
Roboticus installation. The live `~/.roboticus` directory is production state
even on a developer machine.

Use isolated profiles, temporary homes, or dedicated development state such as
`~/.roboticus-dev` for testing and benchmarking. Do not poison the local agent
that the operator may be using.

## Database Maintenance

Roboticus uses SQLite with WAL mode. Maintenance must include integrity checks
and verified backups. If corruption is detected, the runtime should distinguish
repairable derived structures from authoritative data damage.

Expected maintenance behavior:

- run quick integrity checks
- keep verified backups
- repair known derived structures through central database-owned seams
- stop and ask for manual action when authoritative data is unsafe to mutate

## Resource Contention

Soaks and benchmarks can be affected by local resource contention, especially
with local models. Before long measurements, quiesce unnecessary agents and
heavy applications. Release automation must make that choice explicit rather
than silently competing with the operator's runtime.

## Update Repair

If an upgrade reports a stale updater sidecar, first stop Roboticus and rerun
the upgrade. On Windows, a locked `.old` executable often means the daemon or
another process still holds the file.

If the rerun still cannot remove the sidecar, follow the elevated PowerShell
fallback printed by the CLI.

**Windows: stop Roboticus before upgrading for a full re-provision.** Windows cannot
replace a file that is currently open, so `roboticus upgrade all` cannot swap the bundled
embedder runtime (e.g. `libomp140.x86_64.dll`) while the daemon and its embedder sidecar
are running. As of v1.3.11 this no longer aborts the upgrade — the binary and content
packs still update and embeddings fall back to the built-in n-gram path — but to
re-provision the embedder itself, run `roboticus daemon stop` first, then
`roboticus upgrade all`. (Note: until the sidecar Job-Object hardening lands, a forceful
stop can leave the embedder `llama-server` running; if the DLL is still reported locked
after a stop, end that process or reboot before re-running the upgrade.)

## Release Evidence

Before a release is considered ready:

- code tests and lint must be green locally and in CI
- architecture rules must be audited against the release diff
- full behavioral soak gates must pass
- the final successful soak scorecard must be included with release notes
- site/wiki/changelog surfaces must be synchronized from repository evidence
