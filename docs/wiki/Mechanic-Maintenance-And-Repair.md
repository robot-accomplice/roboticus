# Mechanic, Maintenance, And Repair

The mechanic is the one place Roboticus inspects and repairs its own install. It
is framework-native deterministic code, not a subagent it delegates to: the
runner runs with system authority by construction and does not route through the
peer-trust authority gate.

The mechanic spans five domains. Each domain has a stable name, a risk tier, and
either auto-applies low-risk work or proposes and waits for your confirmation.
The contract below is enforced once, centrally, so no caller (CLI, agent tool,
or the maintenance heartbeat) can drift from it.

## The Five Domains

| Domain | CLI | What it covers |
|--------|-----|----------------|
| `database` | `roboticus mechanic check`, `roboticus mechanic repair` (alias `fix`) | SQLite maintenance, state hygiene, dead-letter summary, integrity recheck |
| `config` | `roboticus mechanic config-repair` | Heals invalid values in the persisted `roboticus.toml` |
| `workspace` | `roboticus mechanic workspace` | Quarantines unambiguous mechanical detritus in the agent workspace |
| `plugins-skills` | `roboticus mechanic plugins-skills` | Reconciles dead plugins and stale skills |
| `security` | `roboticus mechanic security` | Reports security posture findings and applies the safe ones on approval |

`roboticus mechanic check` validates config, database, and provider
connectivity. `roboticus mechanic repair` (and its `fix` alias, and the
top-level `--repair`/`--fix` flags) runs the database maintenance pass: VACUUM
and integrity check plus the consolidated hygiene work.

## Risk Tiers

Every domain declares a risk tier, and the tier decides whether the mechanic may
act without asking:

- `database` is the only auto-apply domain. Its work is low-risk and idempotent
  (maintenance, hygiene, dead-letter summary, integrity recheck against the
  store's own connection), so it applies with no confirmation. Its reversal is
  the nightly database snapshot under `backups/`.
- `config`, `workspace`, `plugins-skills`, and `security` are propose-only. They
  detect and describe in propose mode and write nothing until you both request
  apply and confirm it. This single choke point is what guarantees a sensitive
  domain is never auto-written.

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

The maintenance heartbeat runs the mechanic in propose mode (apply off) for the
sensitive domains. It detects available config repairs, workspace detritus,
plugin/skill reconciliations, and security findings, logs a nudge with a count,
and surfaces them in the maintenance task message. It never rewrites your config,
moves your files, retires skills, or changes posture on its own. The low-risk
database heal is the only work the heartbeat applies automatically.

When the heartbeat reports something is available, run the matching
`roboticus mechanic <domain>` command to review and confirm it.

## Troubleshooting

- If a propose-only domain reports findings but nothing changed, that is expected
  on the heartbeat. Run the domain command directly and confirm to apply.
- If a config or security repair is listed as manual, it needs your action: the
  mechanic will not auto-apply it.
- If a workspace file you expected to be tidied was not moved, the domain only
  acts on unambiguous mechanical detritus inside the workspace root; ambiguous
  files are left for you.
- A reversal is always available: database via the latest `backups/` snapshot,
  config/security via the backed-up `.bak`, workspace via the quarantine
  directory.
