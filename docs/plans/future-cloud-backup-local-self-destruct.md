# Future Cloud Backup And Local Self-Destruct

## Status

Future roadmap intake. This is not a `v1.1.0` release gate unless explicitly
promoted.

## Purpose

Add two operator-owned lifecycle capabilities without weakening local-first
control:

- encrypted cloud backup with verified restore,
- local self-destruct for sensitive local state.

Both capabilities are high-risk. They must be built as central runtime and
mechanic services, not connector behavior, UI-only actions, or shell-script
shortcuts.

## Architecture Rules

- The runtime owns backup policy, manifest generation, restore verification,
  retention, and deletion semantics.
- `mechanic` owns operator-facing repair, backup, restore, and self-destruct
  workflows.
- Web UI, TUI, CLI, and connectors may request lifecycle actions only through
  the same centralized service boundary.
- Connectors must not decide what to back up, what to delete, how to encrypt,
  or when self-destruct is allowed.
- Destructive operations require explicit confirmation, warning, audit evidence,
  and a dry-run preview by default.
- Do not store what can be derived. Backups should exclude regenerable caches,
  indexes, temporary sidecars, benchmark output, and release scratch artifacts
  unless explicitly configured.

## Cloud Backup Shape

Minimum viable capability:

- Backup source selection: config, providers, skills, memory DB, scheduler
  state, agent definitions, product knowledge overrides, and audit records.
- Exclusion rules: caches, embeddings that can be regenerated, transient logs,
  temp files, stale sidecars, local build artifacts, and downloaded model
  binaries by default.
- Encryption: client-side encryption before upload, operator-owned key
  material, key rotation plan, and no provider-side plaintext dependency.
- Manifest: deterministic backup manifest containing schema version, source
  paths, checksums, exclusions, encryption metadata, and restore prerequisites.
- Verification: restore into isolated state, run integrity checks, and report
  proof before a backup is marked healthy.
- Retention: configurable retention policy with explicit handling for old,
  failed, partial, or unverified backups.
- Telemetry: backup duration, bytes, included domains, excluded domains,
  verification result, provider, and failure classification.

## Local Self-Destruct Shape

Minimum viable capability:

- Dry-run first: list exactly what would be deleted, preserved, archived, or
  skipped.
- Confirmation: require an explicit phrase and a second confirmation for
  irreversible deletion.
- Scope controls: profile-only, all local state, credentials only, memory only,
  scheduler only, generated artifacts only.
- Safety rails: refuse to delete outside known Roboticus roots unless the
  operator explicitly expands scope through a documented allowlist.
- Audit: record requested scope, actor, confirmation state, dry-run manifest,
  deletion result, and failures.
- Recovery posture: offer verified backup before destructive deletion when a
  configured backup target exists.

## Open Design Questions

- Which cloud storage providers should be first-class versus plugin-backed
  storage transports?
- Should cloud backup be available before a verified restore drill exists?
- What is the default encryption key location and recovery story?
- Should self-destruct support secure deletion semantics where the filesystem
  can no longer guarantee physical overwrite behavior?
- What UI surfaces should expose self-destruct, and which should only link to
  CLI/mechanic instructions?

## Acceptance Criteria Before Promotion

- Architecture doc and Architext nodes/flows updated.
- Mechanic-owned backup/restore/self-destruct service contracts exist.
- Dry-run and confirmation tests prove destructive actions cannot execute
  accidentally.
- Restore verification runs against isolated state and never production
  `~/.roboticus`.
- Documentation explains exclusions and the "do not store what can be derived"
  policy in user-facing terms.
