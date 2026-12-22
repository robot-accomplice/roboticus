# Release runbook

**Generated from `scripts/release_gates.py`. Do not edit by hand** — run
`just gen-release-runbook`. A hand-maintained copy of a machine-readable truth drifts,
and this project has the scars: the gates lived in four places with different subsets,
and the disagreements were invisible until a data race reached a release candidate.

Every gate below is individually runnable:

```bash
just gate <id>            # exactly one gate
just gate-phase <phase>   # a phase, in ceremony order
just gates                # list everything
```

## Phase `fast`

### `vet` — go vet
*mirrors CI*

```
go vet ./...
```

### `test-sleeps` — flaky guard (no new test sleeps)
*mirrors CI*

```
bash scripts/check-test-sleeps.sh
```

### `lint` — golangci-lint
*mirrors CI*

```
golangci-lint run ./...
```

ci.yml runs this through golangci-lint-action, not as a raw command, so parity asserts the ACTION and its pinned commit (KOP-163) rather than the command string. Keep the local golangci-lint binary on the version ci.yml pins or the two disagree about what a lint error is.

### `architext` — architext validate

```
architext validate .
```

No CI mirror. The architecture data is read back to answer operator questions, so a false claim there reaches a human.

### `soak-guards` — soak-harness grading guards
*mirrors CI*

```
bash scripts/run-soak-guards.sh
```

Guards for the INSTRUMENT, not the product. They were invoked by nothing for weeks, which is how a KOP-189 (#437) grading defect was reported fixed while a sibling site kept it.

## Phase `ci`

### `test-db` — unit tests: internal/db, race detector + coverage
*mirrors CI*

```
go test -race -coverprofile=coverage.out -covermode=atomic -timeout 45m ./internal/db/...
```

-race is NOT optional. Running the plain form is what let a data race sit green locally while CI was red. The 45m ceiling is headroom for a cold build cache, not a budget to grow into.

### `test-rest` — unit tests: everything except internal/db, race detector + coverage
*mirrors CI*

```
go test -race -coverprofile=coverage.out -covermode=atomic -timeout 30m $(go list ./... | grep -v '^kopos/internal/db' | sort)
```

CI computes the package list into $packages (round-robin across two shards); locally one invocation covers the same set.

### `smoke` — smoke test
*mirrors CI*

```
go test -v -run '^TestSmoke_' -timeout 120s .
```

### `architecture` — architecture tests
*mirrors CI*

```
go test -v -run TestArchitecture ./internal/api/
```

### `fuzz` — fuzz crash gate (8 targets)

```
bash scripts/ci-fuzz.sh FuzzInjectionDetector_CheckInput ./internal/agent/ && bash scripts/ci-fuzz.sh FuzzInjectionDetector_Sanitize ./internal/agent/ && bash scripts/ci-fuzz.sh FuzzTelegramFormatter ./internal/channel/ && bash scripts/ci-fuzz.sh FuzzSignalFormatter ./internal/channel/ && bash scripts/ci-fuzz.sh FuzzWhatsAppFormatter ./internal/channel/ && bash scripts/ci-fuzz.sh FuzzValidateE164 ./internal/channel/ && bash scripts/ci-fuzz.sh FuzzIsValidCronExpression ./internal/schedule/ && bash scripts/ci-fuzz.sh FuzzMatchesCron ./internal/schedule/
```

Each ci-fuzz.sh invocation is mirrored individually in ci.yml; the chain here is this runner's composition, so parity is asserted per target, not on this string.

### `soak-fuzz` — soak + longer fuzz window
*mirrors CI*

```
bash scripts/run-soak-fuzz.sh
```

### `security` — govulncheck
*mirrors CI*

```
govulncheck ./...
```

### `build` — static linux/amd64 build

```
just build-ci
```

ci.yml builds via its own step; the justfile recipe is the local equivalent.

## Phase `local`

### `slop-mechanical` — slop audit, mechanical half (FINAL)

```
go test . -run TestSlopAudit -count=1
```

Runs LAST of the mechanical gates deliberately: it checks the release's own workmanship rather than the product. It cannot see a dead feature or a false claim; the slop sweep does that and does not substitute for it.

### `embedder-reachability` — embedder reachability
*needs a provisioned host*

```
go run . models embedder-check
```

Uses the configured embedder if it answers. With the bundled engine and nothing live, it uses a live sidecar if one turns up, else starts the provisioned one, validates real embeddings and stops it, so it passes with or without a daemon. Never downloads.

### `embedder-soak` — embedder behavioral soak
*needs a provisioned host*

```
bash scripts/run-embedder-soak.sh
```

Treats a SKIP as a FAILURE, so a degraded or absent embedder cannot pass silently. A bare `go test -tags soak` would skip to green. Runs the soaks under `kopos models embedder-check --hold`: the live sidecar if there is one (a daemon's), else one it starts and stops, so it shares the instance embedder-reachability used.

## Phase `pre-soak`

### `premortem` — ABORT premortem (frozen branch)

```
(no command: a human runs this)
```

NOT operator-only. It is an adversarial READ of the frozen tree: no host, no ports, no instance, no writes. It was marked OPERATOR-ONLY by copying that flag from slop-sweep, where it is real (`disable-model-invocation: true`), onto a gate where it is not -- so the runner refused a gate it had no reason to refuse.

Five stations poll GO/NO-GO and their verdicts are recorded VERBATIM, never averaged.

THE RUNBOOK IS NOT IN THIS REPOSITORY. The agent-workflow scaffolding that carried it was untracked on 2026-08-24, so a fresh clone has this gate's DEFINITION (the five stations, the verdict rule, the concurrency rule below) but not its automation. That is the accepted cost of keeping tool-specific scaffolding out of the repository. The gate is still runnable by hand from this description; what a clone loses is the ability to run it unattended. If that becomes a problem, the answer is to move the runbook into scripts/ under a tool-neutral name, not to re-commit the scaffolding directory.

IT NEEDS NO HOST, so if a soak is ALREADY RUNNING, run this CONCURRENTLY -- do not kill the soak to restore the ordering. The ordering is a cost optimisation, not an invariant, and killing a running soak spends exactly the cycle the rule exists to protect. Done once, 2026-08-01: the kill also orphaned the daemon and its two llama-server sidecars, which respawned until the supervisor chain itself was killed.

## Phase `soak`

### `soak` — release behavioral soak suite (11 stages, ~4h)
*needs a quiesced host · needs a provisioned host*

```
uv run python scripts/run-release-soak-suite.py --report-dir {report_dir}
```

Compiles from the WORKING TREE at each stage, so the tree must not be touched for the duration. baseline-primary is ~2.6h and one scenario is ~50% of it: do NOT extrapolate an ETA from elapsed/completed while it is in flight.

## Phase `tag`

### `changelog` — CHANGELOG section for the version
*needs `--version`*

```
grep -Fq '## [{version}]' CHANGELOG.md
```

### `release-notes` — release notes embed the soak scorecard
*needs `--version`*

```
grep -Fq '=== Release soak suite scorecard ===' docs/releases/v{version}-release-notes.md
```

Produced BY the soak, so it cannot be satisfied before one runs.

### `soak-audit-heading` — soak-suite audit refreshed to the version
*needs `--version`*

```
grep -Fq 'v{version}' docs/testing/soak-suite-audit.md
```

### `release-truth-blockers` — no open Release Truth blocker
*needs `--version`*

```
uv run python scripts/release_gates.py --check-blockers --version {version}
```

release.yml refuses to tag past an open blocker. That is the gate working; waiving one is an operator decision, not a paperwork fix.

### `release-notes-anchor` — release-notes gate status describes the tree being tagged
*needs `--version`*

```
uv run python scripts/release_gates.py --check-release-notes-anchor --version {version}
```

The notes are go:embed'd and served to operators as source-backed fact, so a stale gate claim is the agent lying about its own release. This block has now drifted twice; ccce9d68 fixed it as prose with no gate and it rotted again in five days. The gate asserts the anchor resolves, is an ancestor of HEAD, and that only documentation has changed since -- gate results may lag HEAD, never past a code change.

### `telemetry-report` — self-contained HTML telemetry report (KOP-211)
*needs `--version`*

```
python3 scripts/release_telemetry_report.py --version v{version} --db <state.db> --scorecard <soak-scorecard.json> --baseline-json <prev-summary.json> --out docs/releases/v{version}-telemetry.html --summary-out docs/releases/v{version}-telemetry-summary.json
```

Generates an offline, deterministic HTML report (inline CSS and SVG charts, zero external network calls) with percentile latency decomposition, residual reconciliation (exits non-zero if p95 residual exceeds threshold), framework-share outliers, soak scorecard, and signed deltas against the previous release.
