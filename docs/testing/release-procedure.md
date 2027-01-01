# Release Procedure

**This is the canonical executable runbook** (exact order of operations). For release objectives, multi-surface sync expectations, and control-plane narrative, see [docs/release-ceremony.md](../release-ceremony.md).

---

This is the canonical Roboticus release ceremony.

Review this document every time a release is prepared. Do not improvise the
sequence. Do not tag early. Do not create a GitHub release before `main` is
merged and verified.

## Preconditions

Before the ceremony starts, all of the following must already be true on the
release branch. Every precondition carries an explicit enforcement tag so prose
never masquerades as a mechanical gate (KOP-21):

- `[CI-enforced]` — enforced mechanically in `release.yml` or `scripts/local-ci.sh`.
- `[CI-enforced (artifact) + Human judgment]` — artifact presence/currency is enforced
  mechanically at tag time; verdict or closure quality is human judgment.
- `[Human judgment]` — explicitly a human judgment gate, not a CI check.

1. `[Human judgment]` **Architecture changes are complete.** Scope completeness is
   human judgment; supported by `architext validate .` (`scripts/release_gates.py`
   `architext` gate) and `release.yml` refusing open Release Truth blockers.
2. `[CI-enforced (artifact) + Human judgment]` **Documentation changes are complete.**
   Prose completeness is human judgment; config reference (`TestConfigDocIsNotStale`),
   embedded product-knowledge pack (`TestEmbeddedPackMatchesManifest`), release-pinned
   sources (`TestPack_ReleasePinnedSourcesAreCurrent`), and release-notes anchor
   (`--check-release-notes-anchor` in `release.yml`) are CI-enforced.
3. `[Human judgment]` **Code changes are complete.** Scope completeness is human
   judgment; backed by `release.yml` refusing open Release Truth blockers.
4. `[CI-enforced (artifact) + Human judgment]` **The release-required soak-suite audit
   exists, is current, and includes a decision-complete closure plan for every
   release-gate blind spot.** `release.yml` (`Validate release soak and premortem
   evidence`) enforces that `docs/testing/soak-suite-audit.md` carries a `## v{X.Y.Z}`
   heading for this release; closure-plan quality is human judgment.
5. `[Human judgment]` **Connector business-logic audit exists for any connector touched
   by the release, and any newly introduced connector-level business logic is removed.**
   Supported by `TestArchitecture` in `internal/api/`; connector domain-logic review is
   human judgment.
6. `[CI-enforced]` **Unit, integration, e2e, smoke, soak, and behavioral soak gates are
   green.** Unit (`-race`), smoke, architecture, lint, security, and fuzz gates are
   enforced by `scripts/local-ci.sh` and `release.yml` (`test` job); behavioral soak
   evidence is enforced at tag time via precondition 10 (`=== Release soak suite
   scorecard ===` and `--check-release-notes-anchor`).
7. `[Human judgment]` **Code audit is complete.** Supported mechanically by
   `TestSlopAudit`, `golangci-lint`, and `scripts/check-dead-code.sh`; final audit
   sign-off is human judgment.
8. `[Human judgment]` **Deployment / upgrade audit is complete.** Verified by the
   operator on a real install; no CI host exists for live upgrade verification.
9. `[CI-enforced]` **Release notes, architecture docs, regression matrix, site
   changelog, and the product-knowledge pack (`docs/product-knowledge/manifest.json` +
   its source-backed wiki/docs) are updated** — the pack's `release` marker and any new
   user-facing capability/behavior must reflect this release. Enforced by `release.yml`
   (`Validate product-knowledge pack release marker`, `CHANGELOG.md` `## [VERSION]`,
   and `--check-release-notes-anchor`) plus `TestEmbeddedPackMatchesManifest`,
   `TestPack_ReleasePinnedSourcesAreCurrent`, and `TestConfigDocIsNotStale`.
10. `[CI-enforced]` **The release notes include the final successful full
    behavioral-soak scorecard**, copied from the authoritative soak report rather than
    summarized from memory. Enforced by `release.yml` (`Validate release soak and
    premortem evidence` checking `=== Release soak suite scorecard ===` and
    `--check-release-notes-anchor`).
11. `[CI-enforced (artifact) + Human judgment]` **An ABORT premortem review (the
    `abort` skill) has been run on the ship decision on the frozen release HEAD, with
    independent adversary subagents, and returned GO** — or GO-WITH-CONDITIONS with
    every condition met and re-verified. A NO-GO (any unmitigated dealbreaker) blocks
    the release. Save the report as `docs/releases/v{X.Y.Z}-abort.md`. `release.yml`
    enforces that `docs/releases/v{X.Y.Z}-abort.md` exists; the GO verdict itself is
    explicitly a human judgment gate. See "ABORT premortem gate" below.

If any of those are still open, stop. The ceremony has not started yet.

Beyond the numbered preconditions, `release_preflight` refuses to tag while the
version's Release Truth detail (`docs/architext/data/releases/`) lists any
blocker not in a closed state. A release-defining gate — e.g. a functional bar
the release is named for — is recorded there as a blocker, so it cannot be
shipped past by ceremony; closing it requires recorded evidence in the detail
file.

## ABORT premortem gate

**Front-load it BEFORE the soak** (standard practice as of 2026-07-07), on the frozen
implementation — so security, answer-fidelity, instrumentation (Rule 14), and correctness
blockers are caught and fixed BEFORE any soak cycle is spent proving a known-broken change.
The premortem is the cheap adversarial pre-gate; the soak then validates the ABORT-cleared
HEAD, and the verdict is re-affirmed on the final frozen release HEAD before the `develop` ->
`main` promotion (Required Order step 6). Invoke the `abort` skill on the ship decision; it
spawns genuinely independent adversary subagents (premortem autopsy, red-team fault lines,
failure-review board, binary go/no-go poll). The verdict gates the soak, then the release:

- **GO** -> proceed to the soak.
- **GO-WITH-CONDITIONS** -> implement and re-verify every condition, then proceed to the soak.
- **NO-GO** -> **do not soak**; the dealbreaker must be fixed first. Do not spend soak cycles
  on a change the premortem has already blocked (which may itself require reworking the change).

Save the report as `docs/releases/v{X.Y.Z}-abort.md`. This is a human/agent judgment gate,
not a CI check. Proven 2026-06-23: this premortem caught the silently-inert content-pack
update channel (a frozen version-equality gate that made `upgrade` report success while
delivering nothing) that a normal "is this ready?" review missed entirely — turning a
"ship it" into the v1.3.2 corrective fix. Front-loading proven 2026-07-07: running it
BEFORE the soak on the LittleLamb default-on tool-caller returned NO-GO with 6 convertibility
conditions — an exfil-guard bypass, a Rule-14 un-RCA-able over-fire, a fleet-wide
correct-answer-discard, and a UTF-8 truncation bug, all caught before a single soak cycle ran
(see `docs/releases/littlelamb-deterministic-tool-caller-abort.md`).

## Behavioral Soak Suite (release gate)

Preconditions 4, 6, and 10 above are satisfied by the **full** behavioral soak
suite, not a single runner. Every release runs the complete set below to green on
the dedicated dev/test instance (`~/.roboticus-dev`), **never** production
(`~/.roboticus`). These are local-only gates (CI has no Ollama), so the suite
itself cannot run in CI and must be run by hand before the ceremony. The
recorded EVIDENCE, however, is CI-enforced at tag time: `release_preflight`
refuses to release unless the notes embed the real scorecard (precondition 10),
this audit is refreshed for the version being released (4), and the ABORT
premortem artifact exists (11 — its GO verdict stays a human judgment gate).

**Run the whole suite with one command:** `just soak-suite` (or
`scripts/run-release-soak-suite.py`) serializes every runner below, routes the
behavior runners onto the DeepSeek release model, GATES ON RESOLUTION (any runner
failing fails the suite — a severity tier is never a license to ship), and writes
a unified scorecard plus per-runner logs under `tmp-soak-suite/`. `just
soak-suite-plan` prints the serialized plan without running. The individual
runners below remain the source of truth for what each gate covers.

Runners (all under `scripts/`):

1. `run-embedder-soak.sh` — embedder-dependent behavioral guards under a real
   semantic embedder; a SKIP is treated as a FAILURE so a lost embedder cannot
   pass silently. Also exercises the contradiction-detection / pending-action
   divergence margins (the WS5 cosine-threshold calibration).
2. `run-agent-behavior-soak.py` — the primary live behavior battery (real prompts
   to a running isolated server, validated against quality gates). Its final
   scorecard is the precondition-10 artifact copied into the release notes.
3. `run-adversarial-soak.py` — adversarial regression over the `tier:"live"`
   registry cases.
4. `run-memory-grounding-soak.py` — memory grounding / recall behavior.
5. `run-prompt-compression-soak.py` — prompt-compression behavior under load.
6. `run-soak-fuzz.sh` — deterministic soak loop + bounded native fuzzing on
   security-critical inputs (the one runner CI also exercises as `Soak/Fuzz`).

Model selection:

- The **release behavior battery** (`run-agent-behavior-soak.py`, the
  precondition-10 scorecard) runs on the **cloud strong model — DeepSeek**
  (`deepseek/deepseek-v4-pro`), via `--allow-nonlocal-model --model
  deepseek/deepseek-v4-pro` (env: `SOAK_ALLOW_NONLOCAL_MODEL=1` +
  `SOAK_LOCAL_MODEL=deepseek/...`). This is the canonical release evidence route.
  Do NOT force the battery onto a local model: a dense local model (e.g.
  `qwen2.5:32b`) loses to the 300s inference deadline under host contention and
  times out into honest fallbacks — a pure environment artifact, not a framework
  result. The memory-grounding, prompt-compression, and adversarial runners use
  the same DeepSeek route.
  - Historical note: the harness code and an earlier version of this section
    labeled cloud routes "diagnostic only" and enforced a local route. That was
    corrected 2026-06-16 — DeepSeek IS the release behavioral evidence.
- The **embedder** soak runs against the real semantic embedder (the bundled
  sidecar; `nomic-embed-text` reachable), and the **weak-model-floor** calibration
  is the one gate that intentionally runs the *weak local* model
  (`ollama/phi4-mini`) to confirm the floor lifts it without regressing a strong
  model.

Closure obligations:

- Every runner must pass; record the authoritative report path for each.
- Refresh `docs/testing/soak-suite-audit.md` for the release (precondition 4) —
  the stale prior-release audit does not satisfy "current".
- Copy the real `run-agent-behavior-soak.py` scorecard into the release notes
  (precondition 10) — never summarize from memory.

## Preflight Rules

Before pushing any release-branch change, release-blocker fix, or promotion-fix
branch that is intended to advance the release, run the relevant local preflight
first. "Relevant" does not mean "whatever seems close enough." It means the
exact gate class that failed or is about to be exercised:

- if CI failed in a specific package/job, rerun that exact local command first
- if a late-cycle code change touches a release-gated surface, rerun the
  narrowest exact gate for that surface and any directly affected package-level
  test/lint checks before pushing
- if a release workflow/tag gate failed, rerun the exact local validation that
  corresponds to that gate before pushing the fix
- if the failed gate is CI-only because hosted instrumentation is materially
  heavier than local execution (for example Linux `-race` plus atomic coverage),
  rerun the narrowest affected package with the same instrumentation and record
  why the CI budget changed

Minimum hygiene before pushing a release fix:

1. formatting passes on every changed source file
2. lint passes on every changed code surface
3. the exact failing gate command is rerun locally and passes
4. the directly affected package or subsystem tests are rerun locally and pass

If those are not done, do not push.

Release workflow gates must not be materially stricter or shorter-budgeted than
the corresponding CI gates for the same code surface unless the release
procedure explicitly documents why. In particular, the release `go test -race
./...` gate must use a timeout budget at least as large as the Linux CI
race+coverage gate, because route/API packages create many full temporary
SQLite stores and can exceed the macOS race-only budget under hosted Linux race
instrumentation without indicating a behavioral failure.

The release workflow may reuse full CI evidence only when a successful `CI`
workflow push run exists whose commit git-**tree** is byte-identical to the
resolved release tag commit's tree. Tree equality — not commit SHA — is the
reuse key: a `develop -> main` promotion merge commit (and a release-notes-only
delta that already rode `develop` CI) carries a new commit SHA but the same
tree, so the prior SHA-keyed policy re-ran the full race for no gain on
code-identical content. A real code change yields a different tree and runs the
full matrix, so no false skip is possible. The match is made by the single
`scripts/ci-reuse-match.sh` decision (shared with CI) so the release path and CI
path cannot drift. If no tree-matched successful `CI` proof exists, release
preflight must run the full vet, race, smoke, and architecture checks locally in
the release workflow.

For this reuse to land, every release artifact that ships in the tagged tree —
the `docs/releases/v{X.Y.Z}-release-notes.md`, the `CHANGELOG.md` entry, Release
Truth, and the regression matrix — must be committed in the **release-branch PR
into `develop`** (step 1 below), so they are part of the tree that `develop` CI
validates. Adding any of them after `develop` CI (for example at tag time on
`main`) changes the tree, so reuse correctly misses and the full race re-runs.

### Workflow gate pre-flight (run before step 1)

`release.yml` enforces content gates that otherwise surface only as mid-ceremony CI
failures. Run these on the release branch BEFORE opening the step-1 PR (`V` = version,
no leading `v`):

```sh
V=1.3.0
grep -Fq "## [$V]" CHANGELOG.md || echo "FAIL: no dated ## [$V] CHANGELOG section"
test -f "docs/releases/v$V-release-notes.md" || echo "FAIL: missing release notes"
gofmt -l . ; go vet ./... ; golangci-lint run ./... ; go test ./...
```

- The `CHANGELOG.md` entry must be a **dated `## [X.Y.Z]` section** finalized out of
  `[Unreleased]` — `release.yml` does `grep -Fq "## [VERSION]"` and hard-fails on a bare
  `[Unreleased]` — and it must include the headline features (`### Added`), not just the
  cycle's fixes.
- The GitHub Release **body is generated from `git log`** (commits since the previous tag),
  not from `CHANGELOG.md` or the release notes. Human/marketing copy belongs on the social
  channels, not the Release object.
- **Cross-platform test traps** (the 3-OS `Test` job is required): a test that sets `HOME`
  must also set `USERPROFILE` (Windows `os.UserHomeDir()` ignores `$HOME`); a filesystem path
  written into TOML must be a single-quoted literal or use forward slashes (`C:\U...` parses
  as an invalid escape sequence).

## Required Order

Always use this order:

1. Create or update the release branch PR into `develop`.
2. Wait for PR CI to go green.
3. Merge the release branch into `develop`.
4. Audit `develop` after merge.
5. Wait for `develop` CI to go green.
6. Create the PR from `develop` into `main`.
7. Wait for that PR CI to go green.
8. Merge `develop` into `main`.
9. Only then create/push the release tag.
10. Only then create/publish the GitHub release object.
11. Monitor release execution:
    - release artifact builds
    - site synchronization
    - checksums / fingerprinting
    - installer / upgrade behavior

## Branch / PR Rules

- The release branch PR goes to `develop`, not `main`.
- The `develop -> main` PR is created only after `develop` is merged, audited,
  and green.
- Do not create duplicate PRs for the same release path.
- Do not retarget release PRs casually; if retargeting is required, verify the
  new base immediately.

## Tagging Rules

- Tagging is the very last source-control mutation in the flow.
- Never push the release tag before `main` contains the final merged release commit.
- Never create a GitHub release draft before the tag exists on the merged `main`
  commit.

## Monitoring Checklist

After tagging and release creation, actively verify:

1. release workflow started on the expected tag
2. every expected artifact was built
3. checksums were generated and attached correctly
4. site synchronization completed against the intended release metadata
5. the published binary reports the intended version, not `dev`
6. install / upgrade paths still work against the published release
7. if the initial tag push did not enqueue release execution, the canonical
   release workflow can be manually dispatched against the existing tag without
   changing release content or creating a new tag
8. rerun publication derives release name, tag, prerelease gating, asset upload,
   and site-sync behavior from the explicit requested tag, not implicit branch
   or ref-name context
9. active release notifications and publication steps use explicit first-party
   CLI/API calls where critical control flow is involved; do not depend on
   third-party action context for tag authority or dispatch semantics
   - source-to-site release dispatch uses `SITE_DISPATCH_PAT`, matching the
     Rust release workflow secret contract
   - non-prerelease releases preflight `SITE_DISPATCH_PAT` before tests,
     builds, checksum generation, release publication, or site-sync dispatch
     can run, so a missing cross-repo token cannot create a partially
     published release
   - SMTP and Discord notification secrets are optional; when absent, the
     workflow summary is the authoritative notification fallback
10. security/vulnerability tooling used in CI is pinned to an explicit version;
    do not float `latest` in release-critical workflow paths
11. the release workflow performs a post-publication self-evaluation against the
    live release object and emits a success/failure report instead of assuming a
    green publish step proves end-to-end release correctness

## Failure Rules

- If CI is red, stop and fix the underlying issue. Do not merge through it.
- If `develop` audit fails, stop and fix `develop` before opening `main` PR.
- If release artifacts, fingerprinting, or site sync are wrong, the release is
  not complete even if merges and tags succeeded.
- If release notifications fail solely because optional SMTP/Discord secrets are
  absent, that is a notification-configuration defect, not proof that release
  artifacts are incomplete. The workflow must still emit the summary report.
- If a late-cycle fix lands after a release branch or promotion PR has already
  been exercised, the release path resets to the appropriate earlier gate. Do
  not hand-wave that as "just one more small fix." Re-run the exact required
  branch/CI sequence from the branch where the fix truly belongs.
- If a tag-triggered or release-workflow failure exposes a missing release
  input (`CHANGELOG`, release notes, version metadata, workflow assumptions,
  etc.), treat that as a release-process defect. Delete the premature tag if
  necessary, land the fix on `develop` first, and promote forward again.
- Expensive PR churn is itself a release defect. The goal is to catch release
  blockers before push by replaying the exact local gate, not to discover them
  one PR at a time in GitHub Actions.
- If the self-evaluation report says the published release is incomplete or
  inconsistent, the release is not complete even if all upstream jobs were
  green.

## Operator Reminder

The point of this procedure is release truth:

- the right code must land in the right branches in the right order
- the published version must match the actual binaries
- the published artifacts must be installable
- the site and GitHub release metadata must describe the same release
