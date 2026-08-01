---
name: release-prep
description: Run the roboticus pre-release gate sequence locally and report pass/fail per gate. Use before cutting a release to mirror the CI gates in order so failures surface locally, not in CI.
disable-model-invocation: true
---

# release-prep

Run the mandatory release gates **in CI order** and report a per-gate pass/fail summary. This mirrors `.github/workflows/ci.yml` so a release is not cut on a red gate. Stop and surface the first hard failure with its real output — do not paper over it (project rule: fail loud, no band-aids).

## Gate sequence

Run each from the repo root. Capture output; a non-zero exit is a FAIL.

1. **Format check** — `gofmt -l $(git ls-files '*.go')`. Any path printed = unformatted file = FAIL (list them).
2. **Vet** — `go vet ./...`
3. **Lint version sync** — confirm the local `golangci-lint version` matches the `golangci/golangci-lint-action` version pinned in `.github/workflows/ci.yml`. A drift here is a release blocker per `docs/contributing.md` ("keep the local golangci-lint release-gate version and the pinned CI action version synchronized"). Report both versions explicitly.
4. **Lint** — `golangci-lint run ./...`
5. **Vulnerabilities** — `govulncheck ./...` (install with `go install golang.org/x/vuln/cmd/govulncheck@<pinned version>` if absent; use the version pinned in ci.yml, never `@latest`).
6. **Race tests + coverage** — `go test -race -coverprofile=coverage.out -covermode=atomic -timeout 30m ./...`
7. **Architecture tests** — `go test -v -run TestArchitecture ./internal/api/`
8. **Architext validity** — `architext validate`. Do not claim docs are current if this fails or is skipped.
9. **Live smoke test** — `go test -v -run '^TestSmoke_' -timeout 120s .` (boots the server and hits all endpoints).
10. **Embedder reachability (local-only)** — `roboticus models embedder-check`. A non-zero exit is a release blocker: it means no working semantic embedder is reachable, so behavioral-correction guards would ship degraded to the n-gram floor. This gate is **not** in CI (CI has no local Ollama); run it on a host with the embedder provisioned (`roboticus models provision-embedder`). If the embedder genuinely cannot be provisioned on this machine, mark it `SKIPPED` and say so — but do not cut a release with it unverified.
11. **Embedder behavioral soak (local-only)** — `bash scripts/run-embedder-soak.sh`. Goes beyond gate 10's reachability check: it runs the four embedder-dependent soaks (`TestGuardEmbedderSoak`, the guard-margin gates, the pending-action divergence calibration) against the real local embedder and **treats a SKIP as a FAILURE**, so a degraded or absent embedder cannot pass silently (a bare `go test -tags soak` would skip-to-green). A non-zero exit is a release blocker. Like gate 10 it is **not** in CI; run it on a provisioned host. If the embedder genuinely cannot be provisioned, mark `SKIPPED` and say so — do not cut a release with it unverified.

12. **Slop audit — mechanical (FINAL GATE)** — `go test . -run TestSlopAudit -count=1`. Runs last, deliberately: it is the check on the release's own workmanship rather than on the product, and it should be the last thing that goes green before a release is declared ready. It enforces two ratchets — no unfinished-work markers (TODO/FIXME/HACK/XXX/STUB, allowance 0) and no NEW test whose body cannot fail. A failure names the exact file, line, and test. Do not raise a ratchet to pass this gate; that converts a finding into a permanent exemption.

Gates 1–9 mirror the core CI jobs but are **not** full CI parity: `.github/workflows/ci.yml` also runs the fuzz harnesses (`FuzzInjectionDetector_*`, formatter/cron fuzzers) and the soak script (`scripts/run-soak-fuzz.sh`), plus a Windows non-race test pass. A green run here means the fast gates pass — say so honestly; do not present it as "CI will pass." Gates 10–11 are local-only release gates with no CI mirror (embedder reachability and the embedder behavioral soak).

## The gate list is NOT here

It is in `docs/release-runbook.md`, generated from `scripts/release_gates.py`, and every gate is runnable
atomically with `just gate <id>`. Run `just gate-phase fast`, then `ci`, then `local`.

This skill used to enumerate twelve gates as prose. That made it a fourth opinion beside
ci.yml, the justfile and release-ceremony.md, and they disagreed: the justfile ran
`go test ./...` where CI runs `go test -race`, so a data race sat green locally and red in
CI until it reached a release candidate. `just gate-parity` now fails if any gate drifts
from ci.yml, and it is asserted in the normal test suite.

## Output

Print a checklist:

```
GATE                       RESULT
1 gofmt                    PASS / FAIL (files…)
2 go vet                   PASS / FAIL
3 golangci version sync    PASS (local X == CI X) / FAIL (local X != CI Y)
4 golangci-lint run        PASS / FAIL
5 govulncheck              PASS / FAIL
6 race tests + coverage    PASS / FAIL
7 TestArchitecture         PASS / FAIL
8 architext validate       PASS / FAIL
9 live smoke test          PASS / FAIL
10 embedder reachability   PASS / FAIL / SKIPPED (local-only, not in CI)
11 embedder behavioral soak PASS / FAIL / SKIPPED (local-only, not in CI)
12 slop audit (mechanical) PASS / FAIL (final gate)
```

Then: **Verdict — CORE GATES GREEN** (gates 1–9 pass; remind the maintainer that fuzz/soak still run in CI, and that gates 10–11 are local-only embedder checks) or **NOT READY** (list failing gates with the failing command and a snippet of its real output). Do not summarize a failure as success. If a gate is genuinely not runnable on this machine, mark it `SKIPPED` and say why — never silently omit it.

## Not covered here: the slop audit

Gate 12 is the mechanical HALF of the slop audit. It cannot see a feature nothing calls, a test that cannot go red, or a comment claiming a guarantee the code does not provide — all of which this project has shipped through a fully green gate run. The global `/slop-ferret` skill is the separate, mandatory pre-release read that covers them (operator-invoked; an agent cannot run it), and it runs on the frozen branch BEFORE the soak. A green run here is not a substitute for it; say so in the verdict if the slop audit has not been run.

This skill verifies; it does not fix, commit, tag, or push. Releases follow the project's gitflow (cut after the audit passes), so leave the actual release ceremony to the maintainer.
