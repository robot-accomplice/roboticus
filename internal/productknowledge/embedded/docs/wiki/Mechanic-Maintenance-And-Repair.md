# Mechanic, Maintenance, And Repair

The mechanic is the one place Roboticus inspects and repairs its own install. It
is framework-native deterministic code, not a subagent it delegates to: the
runner runs with system authority by construction and does not route through the
peer-trust authority gate.

The mechanic is exactly two subcommands. Each maintenance domain has a stable
name, a risk tier, and either auto-applies low-risk work or proposes and waits
for your confirmation. The contract below is enforced once, centrally, so no
caller (CLI, agent tool, or the maintenance heartbeat) can drift from it.

## The Two Subcommands

The former per-domain subcommands (`config-repair`, `autonomic`, `workspace`,
`plugins-skills`, `security`) and the `fix` alias were removed and folded into
these two:

- `roboticus mechanic check` - read-only diagnostics. It validates config,
  database, and primary-provider connectivity, then reports what every
  propose-only maintenance domain WOULD propose. It never mutates anything; the
  auto-apply `database` domain is excluded from the read-only report.
- `roboticus mechanic repair` - runs the install and database repair AND folds
  in every propose-only maintenance domain. It proposes across all of them,
  shows each proposal, and on ONE explicit confirmation applies them (all
  reversible). The top-level `--repair`/`--fix` flags run the same path.
  `--json` skips the interactive apply, since there is no operator present to
  confirm the reversible writes.

## The Maintenance Domains

| Domain | Tier | What it covers |
|--------|------|----------------|
| `database` | auto-apply | The ONLY auto-applied domain: VACUUM, integrity check, state hygiene, dead-letter summary, and quarantine-prune. Applied by the heartbeat and by `repair`. |
| `config` | propose-only | Heals an invalid persisted config (`roboticus.toml`); backs up the original first. |
| `workspace` | propose-only | Quarantines unambiguous workspace detritus; reversible via the quarantine directory. |
| `plugins-skills` | propose-only | Quarantines dead plugins and retires stale skills (sets `enabled=0`); reversible. |
| `security` | propose-only | Reports posture findings and applies the safe ones on confirmation. |
| `autonomic` | propose-only | Memory-pressure self-heal: reduces `models.local_chat_host.ctx_size` by one 2048 step (floored at 4096) when recent turns show swap-thrash. |
| `tool-bloat` | propose-only | Reduces `tool_search.top_k` back to the lean base of 3 when recent turns exposed 10 or more tools. |
| `model-fit` | advisory-only | Never writes: recommends a smaller catalog model when the pinned local model's footprint exceeds measured available RAM. |

## Risk Tiers

Every domain declares a risk tier, and the tier decides whether the mechanic may
act without asking:

- `TierAutoApply` always applies. `database` is the only auto-apply domain. Its
  work is low-risk and idempotent (maintenance, hygiene, dead-letter summary,
  integrity recheck against the store's own connection), so it applies with no
  confirmation. Its reversal is the nightly database snapshot under `backups/`.
- `TierProposeOnly` applies only on Apply && Confirmed. `config`, `workspace`,
  `plugins-skills`, `security`, `autonomic`, and `tool-bloat` are propose-only,
  and `model-fit` is advisory-only (it never writes at all). They detect and
  describe in propose mode and write nothing until you both request apply and
  confirm it. This single choke point is what guarantees a sensitive domain is
  never auto-written.

Security is the one exception worth calling out: it is propose-only on the
heartbeat, but when you confirm a repairable finding on the CLI it actually
applies the fix. A security repair may only normalize or tighten posture, never
loosen it. Repairable findings are safe normalizations (removing blank entries
from the protected/allowed path lists) or tightenings (flipping a fail-open
sandbox to fail closed). Findings that need your judgment (a keystore that will
not open, non-absolute path entries, an overbroad `/` allowlist) are reported as
manual and are never auto-applied.

## The Contract

- Prompt-first on sensitive domains. The mechanic proposes config, workspace,
  plugins/skills, and security changes and waits for confirmation before writing.
- Quarantine-first and reversible. The workspace domain moves flagged files into
  a `mechanic-quarantine/` directory under the workspace root rather than
  deleting them, and it acts only on unambiguous mechanically generated detritus
  (never by name, age, or size alone). Config and security repairs back up the
  original file before rewriting, so the reversal is restoring the `.bak`.
- Containment. The workspace domain can never act outside the workspace root, and
  it skips structural directories and the quarantine directory itself.
- Dead provider/model references in config are report-only in both modes. A
  reference can become live once you add the missing provider or credential, so
  the mechanic surfaces it as a manual proposal and never auto-removes it.
- Every action carries a reversal note, and a domain error is captured and
  surfaced rather than hiding the other domains.

## The Heartbeat Only Reports

The maintenance heartbeat runs the propose-only domains in propose mode (apply
off). It detects available config repairs, workspace detritus, plugin/skill
reconciliations, security findings, autonomic ctx_size reductions, and
tool-bloat top_k reductions, logs a nudge with a count, and surfaces them in the
maintenance task message. Propose-only report sweeps are completion-gated on
`[heartbeat] mechanic_report_interval_minutes` (default `60` minutes) so fast
maintenance ticks do not contend on SQLite every minute. It never rewrites your
config, moves your files, retires skills, or changes posture on its own - it
never auto-applies a propose-only domain. The low-risk database heal is the only
work the heartbeat applies automatically. When a maintenance tick exceeds its
wall-clock budget the heartbeat emits an overrun alarm, so background
maintenance contending for resources is surfaced rather than silent.

In the `model-fit` domain, `hostresources` records resident `llama-server` RSS
(`local_model_rss_bytes`) alongside `ollama_rss_bytes` and credits already-loaded
model memory when swap is below `ContendedSwapPercent`, preventing false
oversized-model warnings on unified-memory hosts. The `wiring` domain also
checks `a2a.peers` against `peer_interaction_receipts`.

When the heartbeat reports something is available, run `roboticus mechanic
repair` to review each proposal and confirm the ones you want applied.

## Troubleshooting

- If a propose-only domain reports findings but nothing changed, that is expected
  on the heartbeat. Run `roboticus mechanic repair` and confirm to apply.
- If a config or security repair is listed as manual, it needs your action: the
  mechanic will not auto-apply it.
- If a workspace file you expected to be tidied was not moved, the domain only
  acts on unambiguous mechanical detritus inside the workspace root; ambiguous
  files are left for you.
- A reversal is always available: database via the latest `backups/` snapshot,
  config/security via the backed-up `.bak`, workspace via the quarantine
  directory.
