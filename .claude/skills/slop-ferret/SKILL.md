---
name: slop-ferret
description: Roboticus-local addendum to the global slop-ferret skill. Run the global skill for the method; this file carries only what is specific to this repo — the mechanical half in slop_audit_test.go, the release-gate timing, and the local instances behind each class. Use as a mandatory release gate on the frozen branch before the soak, alongside the ABORT premortem.
---

# slop-ferret — roboticus addendum

**The method lives in the global skill** (`~/.claude/skills/slop-ferret/SKILL.md`): Step 0, the eight
families, the verdict format, the discipline. Run that. This file is only what is true here and
nowhere else.

## When, in this repo

On the **frozen release branch, before the soak**, alongside the ABORT premortem. Slop found after a
soak has already cost a soak cycle; slop found after a tag has shipped. A NO-GO blocks the soak.

Also after any large single-session burst of work, release or not.

## The mechanical half is already ratcheted here

```sh
go test . -run TestSlopAudit -count=1
```

`slop_audit_test.go` covers two families mechanically: **unfinished-work markers** (ratchet: 0, scan
roots `internal/`, `cmd/`, `scripts/`) and **test functions with no assertion** (allowlist: empty).
Run it first; it is cheap.

**It does not substitute for the read.** It cannot see a dead feature, a false claim, or a guard that
cannot fire. A green run is not a clean audit, and saying so is part of reporting the result.

**Its scan roots are also a map of where the slop is.** `docs/` is outside them, and that is exactly
where 40 stale `TODO` rows accumulated in one file — every sampled one closed work. Sweep just outside
the roots.

## Local commands

```sh
git diff --stat <last-release-tag>..HEAD
git log <last-release-tag>..HEAD --format='%h %s'   # any commit claiming a capability is a claim to verify
just lint                                            # go vet + test-sleep guard + golangci-lint
staticcheck ./...                                    # NOT covered by just lint — surfaced 34 SA1019 on the wallet path
```

`just lint` and standalone `staticcheck` disagree, and the gap is real: deprecated-API usage on the
crypto signing path is invisible to the project's own gate.

Note the suppression dialect: `//nolint:staticcheck` works under `golangci-lint` and is **correctly
used** in `internal/db/store_nil_receiver_test.go` and `cmd/internal/cmdutil/store_execer_test.go`.
Standalone `staticcheck` honours `//lint:ignore`, not `//nolint`, so those fire there. Do not "fix"
working suppressions.

## The local instances behind each class

Every one shipped here. Cite them when explaining a class to a reviewer.

| class | local instance |
|---|---|
| Dead on arrival | browser salience ranker, zero production call sites (#331) · scratchpad distiller written "for the daemon's maintenance pass", referenced nowhere (#349) · 8 dead exported types (#364) |
| Tautological self-proof | `internal/pipeline/stage_deps.go` — 11 interfaces, 11 accessors, 11 self-assertions, zero consumers (#363) |
| Fabricated claim | architext data said `browser_evaluate` "is default-gated as RCE-equivalent whenever the browser runtime is enabled" — true only when `approvals.enabled=true` (#342) |
| Inert test | `TestBundledChatRoute_NotRegisteredWhenDisabledAndNothingListening` tested a parallel implementation used only by the benchmark runtime; the boot path it claimed to cover had none (#333) |
| Dead guard | turn-ceiling diagnostic nested inside `if guardRetried`, on a path that returns before setting it (#338) |
| Orphan computation | wiring-domain findings computed every heartbeat tick, dropped because the `switch` had no case (#349) |
| Sited guard | 24 sites truncating strings mid-rune while six files in this repo already fixed it (#378) |
| Duplicated implementation | `cosineSimilarity` seven times, comments citing the excuse `architecture_rules.md` §6.3 forbids (#365) |
| Mandate drift | §5.2 narrow stage deps: documented, scaffolded, **28 of 28 stages still take `*Pipeline`** (#363) |
| Stale reference | 280 comments explaining the architecture via the Rust codebase deleted at v1.0.0 (#367) |
| Invented metric | a 43% churn figure that was 15-22%; the query counted twelve `{}`-argument reads as duplicates |

## Repo-specific gotchas

- **`docs/architext/data/**` is read back to answer operator questions.** A false claim there is an
  answer a human will be given. Verify against code, never against another document.
- **`architecture_rules.md` is the mandate list.** Enumerate its MUST/SHOULD and find the enforcement
  for each — §5.2 and §6.3 both had documented rules the code did not follow.
- **Never committed here:** `docs/plans/*.md`, `tmp-*`. Currently clean; keep it that way.
- **Historical release notes are frozen.** `docs/releases/v1.0.0-footprint.md` legitimately records
  v1.0.0-era numbers. Do not "correct" a frozen record — but its 40 open `TODO` rows are a phantom
  backlog and are in scope (#375).

## Sweep history

Full findings, counts and clean-with-method results:
`~/Claude Vault/wiki/projects/robot-accomplice/roboticus/slop-sweep-2026-07.md`
